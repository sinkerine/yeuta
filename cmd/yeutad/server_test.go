package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/tests/fixtures"
	"github.com/sinkerine/yeuta/tests/originals"
	"github.com/sinkerine/yeuta/tests/testdb"
)

func TestServerIngestUploadRestartShutdown(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 25*time.Second)
	defer stop()
	dir := t.TempDir()
	dsn := testdb.Open(t)
	dbFile := filepath.Join(dir, "db-url")
	if err := os.WriteFile(dbFile, []byte(dsn+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	photos, incoming, equipmentDir := filepath.Join(dir, "photos"), filepath.Join(dir, "uploads"), filepath.Join(dir, "equipment")
	for _, v := range []string{photos, incoming, equipmentDir} {
		if err := os.Mkdir(v, 0700); err != nil {
			t.Fatal(err)
		}
	}
	photosRoot, err := os.OpenRoot(filepath.Join(dir, "photos"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = photosRoot.Close() })
	photosFS := photosRoot.FS()
	uploadsRoot, err := os.OpenRoot(filepath.Join(dir, "uploads"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = uploadsRoot.Close() })
	incomingFS := uploadsRoot.FS()

	photosGuard := originals.Guard(t, photosFS, "watched.arw", "after-restart.arw")
	uploadGuard := originals.Guard(t, incomingFS, "upload.arw", "uncataloged.arw")
	cfg := config{DatabaseURLFile: dbFile, EquipmentDir: equipmentDir, CacheDir: t.TempDir(), DataDir: t.TempDir(),
		Ingest: ingestConfig{SettleSeconds: 1, RescanMinutes: 1}, Roots: []rootConfig{{Name: "photos", Path: photos, ReadOnly: true}, {Name: "incoming", Path: incoming, UploadTarget: true}}}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	start := func() (string, func()) {
		t.Helper()
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		cfg.AllowedHosts = []string{ln.Addr().String()}
		runCtx, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func(cfg config) { done <- runServer(runCtx, cfg, ln) }(cfg)
		shutdown := sync.OnceFunc(func() {
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Error(err)
				}
			case <-time.After(8 * time.Second):
				t.Error("server did not finish shutdown")
			}
		})
		t.Cleanup(shutdown)
		return "http://" + ln.Addr().String(), shutdown
	}
	client := &http.Client{}
	defer client.CloseIdleConnections()
	do := func(method, url, contentType string, input io.Reader) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, url, input)
		if err != nil {
			t.Fatal(err)
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			t.Fatalf("%s response = %s", method, resp.Status)
		}
		return resp
	}
	generated := func(seed uint64) []byte {
		t.Helper()
		data, err := fixtures.SyntheticARW(seed, fixtures.ValidARW)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	waitCatalog := func(want int) {
		t.Helper()
		for {
			var hashed, photos, files int
			err := pool.QueryRow(ctx, `SELECT count(content_hash),count(*),(SELECT count(*) FROM photo_files WHERE available) FROM photos`).Scan(&hashed, &photos, &files)
			if err == nil && hashed == want && photos == want && files == want {
				return
			}
			if ctx.Err() != nil {
				t.Fatalf("catalog: hashed=%d photos=%d files=%d err=%v; want %d each", hashed, photos, files, err, want)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	func() {
		base, shutdown := start()
		defer shutdown()
		stream := do("GET", base+"/api/v1/events", "", nil)
		defer func() { _ = stream.Body.Close() }()
		watch := do("POST", base+"/api/v1/folders/update", "application/json", strings.NewReader(`{"folder":{"root":"photos","path":"."},"action":"watch","client_name":"integration"}`))
		_ = watch.Body.Close()
		rescan := do("POST", base+"/api/v1/folders/update", "application/json", strings.NewReader(`{"folder":{"root":"photos","path":"."},"action":"rescan","client_name":"integration"}`))
		var scan api.UpdateLibraryFolderResult
		scanErr := json.NewDecoder(rescan.Body).Decode(&scan)
		_ = rescan.Body.Close()
		if scanErr != nil || scan.JobID == nil {
			t.Fatalf("rescan: %+v %v", scan, scanErr)
		}

		for {
			var scanned bool
			err := pool.QueryRow(ctx, `SELECT w.last_scan_at IS NOT NULL FROM watched_folders w JOIN library_roots r ON r.id=w.root_id WHERE r.name='photos'`).Scan(&scanned)
			if err == nil && scanned {
				break
			}
			if ctx.Err() != nil {
				t.Fatal("watched directory was not scanned", err)
			}
			time.Sleep(25 * time.Millisecond)
		}
		if err := os.WriteFile(filepath.Join(photos, "watched.arw"), generated(101), 0600); err != nil {
			t.Fatal(err)
		}
		if err := photosGuard.RecordAdditions("watched.arw"); err != nil {
			t.Fatal(err)
		}
		reader := bufio.NewReader(stream.Body)
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if data, ok := strings.CutPrefix(line, "data: "); ok {
				var hint api.ChangeEvent
				if json.Unmarshal([]byte(data), &hint) == nil && hint.Kind == api.ChangePhoto {
					break
				}
			}
		}
		waitCatalog(1)
		ticket := do("POST", base+"/api/v1/uploads", "application/json", strings.NewReader(`{"file_name":"upload.arw","client_name":"integration"}`))
		var upload api.CreateUploadResult
		if err := json.NewDecoder(ticket.Body).Decode(&upload); err != nil {
			_ = ticket.Body.Close()
			t.Fatal(err)
		}
		_ = ticket.Body.Close()
		put := do("PUT", base+upload.UploadURL, "application/octet-stream", bytes.NewReader(generated(102)))
		var stored api.UploadResult
		if err := json.NewDecoder(put.Body).Decode(&stored); err != nil || stored.PhotoID == 0 || stored.Duplicate == nil || *stored.Duplicate {
			_ = put.Body.Close()
			t.Fatalf("upload = %+v, %v", stored, err)
		}
		_ = put.Body.Close()
		if err := uploadGuard.RecordAdditions(stored.FileName); err != nil {
			t.Fatal(err)
		}
		waitCatalog(2)
		_ = stream.Body.Close()
		checkAgentWorkflow(t, ctx, base, client, stored.PhotoID)
	}()
	// Simulate a published file whose catalog transaction did not take effect.
	if err := os.WriteFile(filepath.Join(incoming, "uncataloged.arw"), generated(103), 0600); err != nil {
		t.Fatal(err)
	}
	if err := uploadGuard.RecordAdditions("uncataloged.arw"); err != nil {
		t.Fatal(err)
	}
	base, shutdown := start()
	stream := do("GET", base+"/api/v1/events", "", nil)
	defer func() { _ = stream.Body.Close() }()
	waitCatalog(3)
	var dataDir string
	if err := pool.QueryRow(ctx, "SHOW data_directory").Scan(&dataDir); err != nil {
		t.Fatal(err)
	}
	pgctl := func(args ...string) {
		t.Helper()
		if out, err := exec.CommandContext(ctx, "pg_ctl", append([]string{"-D", dataDir, "-w"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("pg_ctl %v: %v\n%s", args, err, out)
		}
	}
	pgctl("stop", "-m", "fast")
	outage, err := client.Get(base + "/api/v1/folders")
	if err != nil {
		t.Fatal(err)
	}
	var unavailable api.ErrorResponse
	decodeErr := json.NewDecoder(outage.Body).Decode(&unavailable)
	_ = outage.Body.Close()
	if outage.StatusCode != http.StatusServiceUnavailable || decodeErr != nil || unavailable.Error.Code != api.Unavailable || strings.Contains(unavailable.Error.Message, dsn) {
		t.Fatalf("outage: %s %+v %v", outage.Status, unavailable, decodeErr)
	}
	pgctl("restart", "-l", filepath.Join(dir, "restarted-postgres.log"))
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if out, err := exec.CommandContext(cleanup, "pg_ctl", "-D", dataDir, "-w", "stop", "-m", "fast").CombinedOutput(); err != nil {
			t.Errorf("stop restarted postgres: %v (%s)", err, out)
		}
	}()
	if err := os.WriteFile(filepath.Join(photos, "after-restart.arw"), generated(104), 0600); err != nil {
		t.Fatal(err)
	}
	if err := photosGuard.RecordAdditions("after-restart.arw"); err != nil {
		t.Fatal(err)
	}
	waitCatalog(4)
	recovered := do("GET", base+"/api/v1/folders", "", nil)
	_ = recovered.Body.Close()
	var photoID int64
	if err := pool.QueryRow(ctx, `SELECT photo_id FROM photo_files WHERE file_name='after-restart.arw'`).Scan(&photoID); err != nil {
		t.Fatal(err)
	}
	photoURL := fmt.Sprintf("%s/api/v1/photos/%d", base, photoID)
	photo := do("GET", photoURL, "", nil)
	var summary api.Photo
	err = json.NewDecoder(photo.Body).Decode(&summary)
	_ = photo.Body.Close()
	if err != nil || summary.ID != photoID || len(summary.Files) != 1 {
		t.Fatalf("photo: %+v %v", summary, err)
	}
	thumbnail := do("GET", photoURL+"/thumbnail", "", nil)
	etag := thumbnail.Header.Get("ETag")
	_, err = io.Copy(io.Discard, thumbnail.Body)
	_ = thumbnail.Body.Close()
	if err != nil || etag == "" || thumbnail.Header.Get("Content-Type") != "image/jpeg" || thumbnail.Header.Get("Cache-Control") != "private, no-cache" {
		t.Fatalf("thumbnail headers: %v %v", thumbnail.Header, err)
	}
	conditional, err := http.NewRequestWithContext(ctx, "GET", photoURL+"/thumbnail", nil)
	if err != nil {
		t.Fatal(err)
	}
	conditional.Header.Set("If-None-Match", etag)
	notModified, err := client.Do(conditional)
	if err != nil {
		t.Fatal(err)
	}
	_ = notModified.Body.Close()
	if notModified.StatusCode != http.StatusNotModified {
		t.Fatalf("conditional preview: %s", notModified.Status)
	}
	reconnected := do("GET", base+"/api/v1/events", "", nil)
	_ = reconnected.Body.Close()

	shutdown()
	if _, err := io.Copy(io.Discard, stream.Body); err != nil {
		t.Fatalf("SSE did not terminate cleanly: %v", err)
	}
	stack := make([]byte, 1<<20)
	all := string(stack[:runtime.Stack(stack, true)])
	for _, frame := range []string{"(*ChangeListener).run(", "(*Watcher).Run(", "(*Queue).Work(", "runServer.func"} {
		if strings.Contains(all, frame) {
			t.Errorf("server goroutine survived shutdown: %s", frame)
		}
	}
}

func checkAgentWorkflow(t *testing.T, ctx context.Context, base string, httpClient *http.Client, photoID int64) {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "daemon-test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: base + "/mcp", HTTPClient: httpClient}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close() }()
	call := func(tool string, args, result any) {
		t.Helper()
		out, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil || out.IsError {
			t.Fatalf("%s: %+v, %v", tool, out, err)
		}
		raw, err := json.Marshal(out.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal(raw, result); err != nil {
			t.Fatal(err)
		}
	}
	var found api.SearchPhotosResult
	call("search_photos", api.SearchPhotosRequest{Filter: api.Filter{Version: api.FilterVersion, Text: &api.TextFilter{Query: "upload.arw", In: []api.TextField{api.TextFileName}}}}, &found)
	if found.Total != 1 || len(found.PhotoIDs) != 1 || found.PhotoIDs[0] != photoID {
		t.Fatalf("agent found %+v, want %d", found, photoID)
	}
	var updated api.BatchResult
	write := api.WriteRequest{ClientName: "daemon-test"}
	update := api.UpdatePhotosRequest{TargetWriteRequest: api.TargetWriteRequest{WriteRequest: write, Target: api.Target{PhotoIDs: found.PhotoIDs}}, AddTags: []string{"Agent tag"}}
	call("update_photos", update, &updated)
	if updated.OperationID <= 0 || updated.Applied != 1 || len(updated.Items) != 1 || updated.Items[0].PhotoID != photoID {
		t.Fatalf("update: %+v", updated)
	}
	var got api.Photo
	call("get_photo", api.GetPhotoRequest{PhotoID: photoID}, &got)
	if len(got.Tags) != 1 || got.Tags[0] != "Agent tag" {
		t.Fatalf("agent tags: %+v", got.Tags)
	}
	undo := api.UndoOperationRequest{WriteRequest: write, UndoOperationID: updated.OperationID}
	var undone api.BatchResult
	call("undo_operation", undo, &undone)
	call("get_photo", api.GetPhotoRequest{PhotoID: photoID}, &got)
	if undone.OperationID != updated.OperationID || undone.Applied != 1 || len(got.Tags) != 0 {
		t.Fatalf("undo: %+v, tags: %+v", undone, got.Tags)
	}

	req, err := http.NewRequestWithContext(ctx, "GET", base+"/api/v1/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := httpClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Body.Close() }()
	if stream.StatusCode != http.StatusOK {
		t.Fatal(stream.Status)
	}
	undo.Redo = true
	call("undo_operation", undo, &undone)
	reader := bufio.NewReader(stream.Body)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("waiting for agent photo change: %v", err)
		}
		if data, ok := strings.CutPrefix(line, "data: "); ok {
			var hint api.ChangeEvent
			if err := json.Unmarshal([]byte(data), &hint); err != nil {
				t.Fatal(err)
			}
			if hint.Kind != api.ChangePhoto {
				continue
			}
			if len(hint.IDs) != 1 || hint.IDs[0] != photoID || len(hint.Fields) != 1 || hint.Fields[0] != "tags" || hint.ClientID != "" {
				t.Fatalf("agent change hint: %+v", hint)
			}
			break
		}
	}
}

func TestDatabaseStartupErrorRedactsConnectionString(t *testing.T) {
	const password = "test-secret-redaction"
	const dsn = "postgres://test:" + password + "@127.0.0.1:1/test?sslmode=disable"
	dbFile := filepath.Join(t.TempDir(), "db-url")
	if err := os.WriteFile(dbFile, []byte(dsn), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := config{DatabaseURLFile: dbFile, CacheDir: t.TempDir(), DataDir: t.TempDir(), EquipmentDir: t.TempDir(), Roots: []rootConfig{{Name: "test", Path: t.TempDir(), UploadTarget: true}}, Ingest: ingestConfig{SettleSeconds: 1, RescanMinutes: 1}}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	err = runServer(t.Context(), cfg, ln)
	if err == nil || strings.Contains(err.Error(), password) || strings.Contains(err.Error(), dsn) || !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("expected a redacted connection cause; got %v", err)
	}
}
