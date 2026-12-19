package parity

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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

// TestReloadEquipmentRefreshesOpenPhotoAndEquipmentDetailsInSecondClient proves
// cross-lane item 9: a real reload_equipment on the server emits an equipment
// SSE event that refreshes both open Photo details and open Equipment details
// in a second connected UI client.
func TestReloadEquipmentRefreshesOpenPhotoAndEquipmentDetailsInSecondClient(t *testing.T) {
	ctx := t.Context()
	dsn := testdb.Open(t)
	pool, err := pgxpool.New(ctx, dsn)
	must(t, err)
	t.Cleanup(pool.Close)
	must(t, catalog.Migrate(ctx, pool))

	dir := t.TempDir()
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
	camDir := filepath.Join(profilesDir, "cameras")
	lensDir := filepath.Join(profilesDir, "lenses")
	must(t, os.MkdirAll(camDir, 0700))
	must(t, os.MkdirAll(lensDir, 0700))
	must(t, os.WriteFile(filepath.Join(camDir, "cam-old.toml"), []byte(`id = "cam-old"
version = 1
enabled = true
raw_extensions = ["arw"]
[match]
make = "SONY"
model = "ILCE-7CM2"
`), 0600))
	must(t, os.WriteFile(filepath.Join(lensDir, "lens-old.toml"), []byte(`id = "lens-old"
version = 1
enabled = true
[match]
lens_name = "FE 35mm F1.4 GM"
`), 0600))

	profiles, err := equipment.Reload(profilesDir, nil)
	must(t, err)
	active := equipment.NewActiveProfiles(profiles)
	open := func(key host.FileKey) (*os.File, error) { return root.Open(key.RelPath) }
	library := app.NewLibrary(pool, map[string]string{"photos": dir}, profilesDir, t.TempDir(), active, open, nil)
	uploads := app.NewUploads("photos", uploadRoot, files, open, active, files.HasOtherAvailableOriginal, pool)
	changes, err := catalog.StartChangeListener(ctx, dsn)
	must(t, err)
	t.Cleanup(changes.Close)

	stamp := time.Date(2026, 2, 1, 10, 0, 0, 0, time.UTC)
	_, err = pool.Exec(ctx, `INSERT INTO photos(quick_key,camera_make,camera_model,lens_name,camera_profile_id,lens_profile_id,develop_status,imported_at)
		VALUES(decode(repeat('11',32),'hex'),'SONY','ILCE-7CM2','FE 35mm F1.4 GM','cam-old','lens-old','ready',$1)`, stamp)
	must(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO photo_files(photo_id,root_id,rel_path,file_name,size,mtime)
		VALUES(1,1,'shot.arw','shot.arw',128,$1)`, stamp)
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

	// Second client: mounted UI connected via SSE.
	clientB, err := client.NewWithIdentity(server.URL, "Client B", "desktop", "client-b", server.Client())
	must(t, err)
	uiB := uitest.NewMountedClient(ctx, clientB)
	t.Cleanup(uiB.Close)

	waitText := func(exact string) {
		t.Helper()
		if err := uiB.Wait(5*time.Second, func() bool { return uiB.HasExactText(exact) }); err != nil {
			t.Fatalf("timed out waiting for %q: %v; texts=%q", exact, err, uiB.Texts())
		}
	}
	waitContains := func(substr string) {
		t.Helper()
		if err := uiB.Wait(5*time.Second, func() bool {
			for _, text := range uiB.Texts() {
				if strings.Contains(text, substr) {
					return true
				}
			}
			return false
		}); err != nil {
			t.Fatalf("timed out waiting for text containing %q: %v; texts=%q", substr, err, uiB.Texts())
		}
	}

	if err := uiB.Wait(5*time.Second, func() bool { return uiB.State().Connection == client.Connected }); err != nil {
		t.Fatalf("SSE never connected: %v", err)
	}
	uiB.SetSelection(map[int64]bool{1: true}, 1)
	waitText("Camera profile: cam-old")
	waitText("Lens profile: lens-old")

	// Update profiles on disk and trigger a real reload_equipment from a first client.
	must(t, os.Remove(filepath.Join(camDir, "cam-old.toml")))
	must(t, os.Remove(filepath.Join(lensDir, "lens-old.toml")))
	must(t, os.WriteFile(filepath.Join(camDir, "cam-new.toml"), []byte(`id = "cam-new"
version = 2
enabled = true
raw_extensions = ["arw"]
[match]
make = "SONY"
model = "ILCE-7CM2"
`), 0600))
	must(t, os.WriteFile(filepath.Join(lensDir, "lens-new.toml"), []byte(`id = "lens-new"
version = 2
enabled = true
[match]
lens_name = "FE 35mm F1.4 GM"
`), 0600))

	clientA, err := client.NewWithIdentity(server.URL, "Client A", "desktop", "client-a", server.Client())
	must(t, err)
	reloaded, err := clientA.ReloadEquipment(ctx, api.ReloadEquipmentRequest{})
	must(t, err)
	if len(reloaded.Profiles) != 2 {
		t.Fatalf("ReloadEquipment profiles = %d, want 2", len(reloaded.Profiles))
	}

	// Open Photo details in second client must refresh automatically.
	waitText("Camera profile: cam-new")
	waitText("Lens profile: lens-new")

	// Switch second client to Equipment details and verify it refreshes on another real reload.
	if err := uiB.Click("Equipment"); err != nil {
		t.Fatalf("click Equipment: %v; texts=%q", err, uiB.Texts())
	}
	uiB.Drain()
	waitContains("cam-new · camera · v2 · Enabled")
	waitText("No equipment errors")

	// Add an unmatched profile and a broken TOML file so no photo is rematched
	// and only the equipment change event can trigger the Equipment view refresh.
	must(t, os.WriteFile(filepath.Join(camDir, "cam-extra.toml"), []byte(`id = "cam-extra"
version = 3
enabled = false
raw_extensions = ["arw"]
[match]
make = "OTHER"
model = "OTHER-CAM"
`), 0600))
	must(t, os.WriteFile(filepath.Join(camDir, "broken.toml"), []byte("not = [valid toml\n"), 0600))

	_, err = clientA.ReloadEquipment(ctx, api.ReloadEquipmentRequest{})
	must(t, err)

	waitContains("cam-extra · camera · v3 · Disabled")
	waitContains("cameras/broken.toml:")
}

// TestFilterInvalidEnumsAndNULParityHTTPAndMCP proves cross-lane items 6 and 13:
// unknown flag, unknown color_label, and NUL in every filter string return
// invalid_argument over both HTTP and MCP for search, facets, smart collection
// creation, and folder targets with a filter.
func TestFilterInvalidEnumsAndNULParityHTTPAndMCP(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()

	badFilters := []struct {
		name   string
		filter map[string]any
	}{
		{name: "unknown_flag", filter: map[string]any{"version": 1, "flag": []string{"starred"}}},
		{name: "unknown_color_label", filter: map[string]any{"version": 1, "color_label": []string{"magenta"}}},
		{name: "nul_text_query", filter: map[string]any{"version": 1, "text": map[string]any{"query": "sun\x00set"}}},
		{name: "nul_camera", filter: map[string]any{"version": 1, "camera": []string{"cam\x00a"}}},
		{name: "nul_lens", filter: map[string]any{"version": 1, "lens": []string{"lens\x00a"}}},
		{name: "nul_tag", filter: map[string]any{"version": 1, "tag": []string{"tag\x00a"}}},
		{name: "nul_location_on", filter: map[string]any{"version": 1, "location": map[string]any{"on": []string{"srv\x00a"}}}},
		{name: "nul_location_not_on", filter: map[string]any{"version": 1, "location": map[string]any{"not_on": []string{"srv\x00a"}}}},
		{name: "nul_folder_root", filter: map[string]any{"version": 1, "source": map[string]any{"folder": map[string]any{"root": "photos\x00a", "path": "."}}}},
		{name: "nul_folder_path", filter: map[string]any{"version": 1, "source": map[string]any{"folder": map[string]any{"root": "photos", "path": "trip\x00a"}}}},
	}

	assertHTTPInvalid := func(t *testing.T, path string, payload map[string]any) {
		t.Helper()
		raw, err := json.Marshal(payload)
		must(t, err)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.server.URL+path, bytes.NewReader(raw))
		must(t, err)
		req.Header.Set("Content-Type", "application/json")
		resp, err := f.server.Client().Do(req)
		must(t, err)
		defer func() { _ = resp.Body.Close() }()
		var apiErr api.ErrorResponse
		if err := json.NewDecoder(resp.Body).Decode(&apiErr); err != nil {
			t.Fatalf("HTTP %s decode error: %v", path, err)
		}
		if resp.StatusCode != http.StatusBadRequest || apiErr.Error.Code != api.InvalidArgument {
			t.Fatalf("HTTP %s: status=%d code=%q msg=%q, want 400 invalid_argument", path, resp.StatusCode, apiErr.Error.Code, apiErr.Error.Message)
		}
	}

	assertMCPInvalid := func(t *testing.T, tool string, args map[string]any) {
		t.Helper()
		res, err := f.session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			t.Fatalf("MCP %s transport error: %v", tool, err)
		}
		if !res.IsError {
			t.Fatalf("MCP %s unexpectedly succeeded: %+v", tool, res.StructuredContent)
		}
		raw, err := json.Marshal(res.StructuredContent)
		must(t, err)
		var apiErr api.ErrorResponse
		if err := json.Unmarshal(raw, &apiErr); err != nil || apiErr.Error.Code != api.InvalidArgument {
			t.Fatalf("MCP %s: structured=%s err=%v, want invalid_argument", tool, raw, err)
		}
	}

	for _, tc := range badFilters {
		t.Run(tc.name, func(t *testing.T) {
			// 1. search_photos
			assertHTTPInvalid(t, "/api/v1/photos/search", map[string]any{"filter": tc.filter})
			assertMCPInvalid(t, "search_photos", map[string]any{"filter": tc.filter})

			// 2. get_filter_values (both when field differs and when field matches enum/string field)
			for _, field := range []string{"camera", "tag", "flag", "color_label"} {
				assertHTTPInvalid(t, "/api/v1/photos/facets", map[string]any{"field": field, "filter": tc.filter})
				assertMCPInvalid(t, "get_filter_values", map[string]any{"field": field, "filter": tc.filter})
			}

			// 3. smart collection creation (update_collection action=create)
			assertHTTPInvalid(t, "/api/v1/collections/update", map[string]any{
				"client_name": "Parity HTTP",
				"client_id":   "parity-http",
				"action":      "create",
				"name":        "Bad Smart " + tc.name,
				"kind":        "smart",
				"filter":      tc.filter,
			})
			assertMCPInvalid(t, "update_collection", map[string]any{
				"client_name": "Parity MCP",
				"action":      "create",
				"name":        "Bad Smart " + tc.name,
				"kind":        "smart",
				"filter":      tc.filter,
			})

			// 4. folder target with filter (update_photos)
			target := map[string]any{
				"folder": map[string]any{"root": "photos", "path": ".", "recursive": true},
				"filter": tc.filter,
			}
			assertHTTPInvalid(t, "/api/v1/photos/update", map[string]any{
				"client_name": "Parity HTTP",
				"client_id":   "parity-http",
				"target":      target,
				"rating":      5,
			})
			assertMCPInvalid(t, "update_photos", map[string]any{
				"client_name": "Parity MCP",
				"target":      target,
				"rating":      5,
			})
		})
	}
}
