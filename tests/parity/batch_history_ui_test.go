package parity

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/client"
	"github.com/sinkerine/yeuta/internal/app"
	"github.com/sinkerine/yeuta/internal/catalog"
	"github.com/sinkerine/yeuta/internal/equipment"
	"github.com/sinkerine/yeuta/internal/host"
	"github.com/sinkerine/yeuta/internal/httpapi"
	"github.com/sinkerine/yeuta/internal/mcpserver"
	"github.com/sinkerine/yeuta/internal/storage"
	"github.com/sinkerine/yeuta/tests/testdb"
	"github.com/sinkerine/yeuta/ui/uitest"
)

func TestBatchHistoryConflictAndFolderScopeWithRealServerAndUI(t *testing.T) {
	ctx := t.Context()
	dsn := testdb.Open(t)
	pool, err := pgxpool.New(ctx, dsn)
	must(t, err)
	t.Cleanup(pool.Close)
	must(t, catalog.Migrate(ctx, pool))

	dir := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(dir, "trip/sub"), 0700))
	root, err := os.OpenRoot(dir)
	must(t, err)
	t.Cleanup(func() { _ = root.Close() })
	uploadRoot, err := storage.OpenRoot(dir)
	must(t, err)
	t.Cleanup(func() { _ = uploadRoot.Close() })

	files, err := catalog.NewServerFiles(ctx, pool)
	must(t, err)
	must(t, files.SyncRoots(ctx, []catalog.RootConfig{{Name: "photos", Path: dir, UploadTarget: true}}))
	profilesDir := t.TempDir()
	profiles, err := equipment.Reload(profilesDir, nil)
	must(t, err)
	active := equipment.NewActiveProfiles(profiles)
	open := func(key host.FileKey) (*os.File, error) { return root.Open(key.RelPath) }
	library := app.NewLibrary(pool, map[string]string{"photos": dir}, profilesDir, t.TempDir(), active, open, nil)
	uploads := app.NewUploads("photos", uploadRoot, files, open, active, files.HasOtherAvailableOriginal, pool)
	changes, err := catalog.StartChangeListener(ctx, dsn)
	must(t, err)
	t.Cleanup(changes.Close)

	stamp := time.Date(2026, 1, 3, 9, 30, 0, 0, time.UTC)
	_, err = pool.Exec(ctx, `INSERT INTO photos(quick_key,rating,imported_at) VALUES
 (decode(repeat('01',32),'hex'),3,'2026-01-01'),
 (decode(repeat('02',32),'hex'),4,'2026-01-02'),
 (decode(repeat('03',32),'hex'),1,'2026-01-03')`)
	must(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO photo_files(photo_id,root_id,rel_path,file_name,size,mtime) VALUES
 (1,1,'first.arw','first.arw',1,$1),
 (2,1,'trip/second.arw','second.arw',2,$1),
 (3,1,'trip/sub/third.arw','third.arw',3,$1)`, stamp)
	must(t, err)

	server := httptest.NewUnstartedServer(nil)
	authority := server.Listener.Addr().String()
	origins := []string{"https://" + authority}
	server.Config.Handler = httpapi.NewServer("", []string{authority}, origins, func(mux *http.ServeMux) {
		httpapi.RegisterLibrary(mux, library)
		httpapi.RegisterOrganize(mux, library)
		httpapi.RegisterUploads(mux, uploads)
		httpapi.RegisterEvents(mux, changes)
		mcpserver.Register(mux, library, uploads, origins)
	})
	server.StartTLS()
	t.Cleanup(server.Close)

	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "parity-mcp", Version: "1"}, nil)
	session, err := mcpClient.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: server.URL + "/mcp", HTTPClient: server.Client()}, nil)
	must(t, err)
	t.Cleanup(func() { _ = session.Close() })

	photoRating := func(id int64) int {
		t.Helper()
		var rating int
		must(t, pool.QueryRow(ctx, `SELECT rating FROM photos WHERE id=$1`, id).Scan(&rating))
		return rating
	}
	photoFlag := func(id int64) string {
		t.Helper()
		var flag string
		must(t, pool.QueryRow(ctx, `SELECT flag FROM photos WHERE id=$1`, id).Scan(&flag))
		return flag
	}
	waitText := func(m *uitest.MountedClient, exact string) {
		t.Helper()
		if err := m.Wait(5*time.Second, func() bool { return m.HasExactText(exact) }); err != nil {
			t.Fatalf("timed out waiting for %q: %v; texts=%q", exact, err, m.Texts())
		}
	}
	click := func(m *uitest.MountedClient, label string) {
		t.Helper()
		if err := m.Click(label); err != nil {
			t.Fatalf("click %q: %v; texts=%q", label, err, m.Texts())
		}
		m.Drain()
	}

	const identity = "desktop-persist-identity-1"
	newUI := func() *uitest.MountedClient {
		t.Helper()
		c, err := client.NewWithIdentity(server.URL, "Desktop UI", "desktop", identity, server.Client())
		must(t, err)
		m := uitest.NewMountedClient(ctx, c)
		if err := m.Wait(5*time.Second, func() bool { return m.State().Loaded && len(m.State().OrderedIDs) == 3 }); err != nil {
			m.Close()
			t.Fatalf("UI did not load 3 photos: %v", err)
		}
		return m
	}

	// 1. Run a batch in process 1, close process 1, then undo it from a brand-new
	// client/UI process state using the same client identity.
	ui1 := newUI()
	ui1.SetSelection(map[int64]bool{1: true, 2: true}, 2)
	click(ui1, "Batch actions")
	click(ui1, "Set rating")
	waitText(ui1, "2 applied · 0 skipped · 0 failed")
	if photoRating(1) != 0 || photoRating(2) != 0 || photoRating(3) != 1 {
		t.Fatalf("after batch: ratings = [%d %d %d], want [0 0 1]", photoRating(1), photoRating(2), photoRating(3))
	}
	ui1.Close()

	ui2 := newUI()
	t.Cleanup(ui2.Close)
	click(ui2, "Undo")
	waitText(ui2, "2 applied · 0 skipped · 0 failed")
	if photoRating(1) != 3 || photoRating(2) != 4 || photoRating(3) != 1 {
		t.Fatalf("after cross-restart undo: ratings = [%d %d %d], want [3 4 1]", photoRating(1), photoRating(2), photoRating(3))
	}

	// 2. Run an MCP batch and undo it through Recent operations in the mounted UI.
	mcpOut, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "update_photos",
		Arguments: map[string]any{
			"client_name": "Agent MCP",
			"target":      map[string]any{"photo_ids": []int64{1, 2}},
			"rating":      5,
		},
	})
	must(t, err)
	if mcpOut.IsError {
		t.Fatalf("MCP update_photos failed: %v", mcpOut.StructuredContent)
	}
	var mcpOpID int64
	must(t, pool.QueryRow(ctx, `SELECT id FROM operations WHERE source='mcp' ORDER BY id DESC LIMIT 1`).Scan(&mcpOpID))
	if photoRating(1) != 5 || photoRating(2) != 5 || photoRating(3) != 1 {
		t.Fatalf("after MCP batch: ratings = [%d %d %d], want [5 5 1]", photoRating(1), photoRating(2), photoRating(3))
	}
	click(ui2, "Recent operations")
	undoMCPBtn := fmt.Sprintf("Undo operation %d", mcpOpID)
	waitText(ui2, undoMCPBtn)
	click(ui2, undoMCPBtn)
	waitText(ui2, "2 applied · 0 skipped · 0 failed")
	if photoRating(1) != 3 || photoRating(2) != 4 || photoRating(3) != 1 {
		t.Fatalf("after undoing MCP operation: ratings = [%d %d %d], want [3 4 1]", photoRating(1), photoRating(2), photoRating(3))
	}
	// Close Recent operations so the batch controls fit cleanly.
	click(ui2, "Hide recent operations")

	// 3. Conflict on one photo: apply a batch on {1, 2}, let another client
	// change photo 1 (first.arw), then undo from UI. Photo 1 must keep the
	// newer value and be listed by file name in the conflict output.
	ui2.SetSelection(map[int64]bool{1: true, 2: true}, 2)
	click(ui2, "Batch actions")
	click(ui2, "Set rating")
	waitText(ui2, "2 applied · 0 skipped · 0 failed")
	if photoRating(1) != 0 || photoRating(2) != 0 {
		t.Fatalf("before conflict: ratings = [%d %d], want [0 0]", photoRating(1), photoRating(2))
	}
	// External edit on photo 1 only.
	otherClient, err := client.New(server.URL, "Other Client", "desktop", server.Client())
	must(t, err)
	_, err = otherClient.UpdatePhotos(ctx, api.UpdatePhotosRequest{
		TargetWriteRequest: api.TargetWriteRequest{Target: api.Target{PhotoIDs: []int64{1}}},
		Rating:             new(2),
	}, 0)
	must(t, err)
	click(ui2, "Undo")
	waitText(ui2, "1 applied · 1 skipped · 0 failed")
	waitText(ui2, "first.arw: skipped — changed elsewhere: rating")
	if photoRating(1) != 2 || photoRating(2) != 4 {
		t.Fatalf("after conflict undo: ratings = [%d %d], want [2 4]", photoRating(1), photoRating(2))
	}

	// 4. Folder actions with and without subfolders: verify preview count
	// equals the exact set of photo IDs changed in Postgres.
	click(ui2, "photos/trip")
	if err := ui2.Wait(5*time.Second, func() bool {
		s := ui2.State()
		return s.Loaded && s.Filter.Source != nil && s.Filter.Source.Folder != nil && s.Filter.Source.Folder.Path == "trip"
	}); err != nil {
		t.Fatalf("folder photos/trip did not load: %v", err)
	}
	changedPhotoIDs := func(opID int64) []int64 {
		t.Helper()
		rows, err := pool.Query(ctx, `SELECT photo_id FROM operation_items WHERE operation_id=$1 ORDER BY photo_id`, opID)
		must(t, err)
		defer rows.Close()
		var ids []int64
		for rows.Next() {
			var id int64
			must(t, rows.Scan(&id))
			ids = append(ids, id)
		}
		must(t, rows.Err())
		return ids
	}
	latestOpID := func() int64 {
		t.Helper()
		var id int64
		must(t, pool.QueryRow(ctx, `SELECT id FROM operations ORDER BY id DESC LIMIT 1`).Scan(&id))
		return id
	}

	// 4a. Without subfolders: only photo 2 (trip/second.arw) should be affected.
	click(ui2, "Target folder")
	click(ui2, "Set rating")
	waitText(ui2, "Affect 1 photos?")
	click(ui2, "Apply batch")
	waitText(ui2, "1 applied · 0 skipped · 0 failed")
	opNoSub := latestOpID()
	gotNoSub := changedPhotoIDs(opNoSub)
	if !slices.Equal(gotNoSub, []int64{2}) {
		t.Fatalf("folder without subfolders changed %v (len %d), want [2]", gotNoSub, len(gotNoSub))
	}
	if photoRating(1) != 2 || photoRating(2) != 0 || photoRating(3) != 1 {
		t.Fatalf("after non-recursive folder action: ratings = [%d %d %d], want [2 0 1]", photoRating(1), photoRating(2), photoRating(3))
	}

	// 4b. With subfolders: photos 2 (trip/second.arw) and 3 (trip/sub/third.arw) should be affected.
	click(ui2, "Include subfolders")
	click(ui2, "Set flag")
	waitText(ui2, "Affect 2 photos?")
	click(ui2, "Apply batch")
	waitText(ui2, "2 applied · 0 skipped · 0 failed")
	opWithSub := latestOpID()
	gotWithSub := changedPhotoIDs(opWithSub)
	if !slices.Equal(gotWithSub, []int64{2, 3}) {
		t.Fatalf("folder with subfolders changed %v (len %d), want [2 3]", gotWithSub, len(gotWithSub))
	}
	if photoFlag(1) != "none" || photoFlag(2) != "pick" || photoFlag(3) != "pick" {
		t.Fatalf("after recursive folder action: flags = [%s %s %s], want [none pick pick]", photoFlag(1), photoFlag(2), photoFlag(3))
	}
}
