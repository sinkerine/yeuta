package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/tests/fixtures"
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
		if _, err := pool.Exec(ctx, `INSERT INTO watched_folders(root_id,rel_path) SELECT id,'.' FROM library_roots WHERE name='photos'`); err != nil {
			t.Fatal(err)
		}
		// Wait for a startup scan with the photos watch before copying a file. A
		// second copy in the upload root is unnecessary; it is auto-registered.
		rescan := func() {
			_, err := pool.Exec(ctx, `INSERT INTO jobs(type,input) VALUES ('ingest_scan','{}')`)
			if err != nil {
				t.Fatal(err)
			}
		}
		rescan()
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
		waitCatalog(2)
	}()
	// Simulate a published file whose catalog transaction did not take effect.
	if err := os.WriteFile(filepath.Join(incoming, "uncataloged.arw"), generated(103), 0600); err != nil {
		t.Fatal(err)
	}
	base, shutdown := start()
	stream := do("GET", base+"/api/v1/events", "", nil)
	defer func() { _ = stream.Body.Close() }()
	waitCatalog(3)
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
