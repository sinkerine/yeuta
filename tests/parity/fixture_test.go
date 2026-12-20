package parity

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sinkerine/yeuta/internal/app"
	"github.com/sinkerine/yeuta/internal/catalog"
	"github.com/sinkerine/yeuta/internal/equipment"
	"github.com/sinkerine/yeuta/internal/host"
	"github.com/sinkerine/yeuta/internal/httpapi"
	"github.com/sinkerine/yeuta/internal/mcpserver"
	"github.com/sinkerine/yeuta/internal/storage"
	"github.com/sinkerine/yeuta/tests/fixtures"
	"github.com/sinkerine/yeuta/tests/testdb"
)

type fixture struct {
	pool              *pgxpool.Pool
	session           *mcp.ClientSession
	server            *httptest.Server
	profilesDir, host string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, testdb.Open(t))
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
	writeCameraProfile(t, profilesDir, 1)
	lensDir := filepath.Join(profilesDir, "lenses")
	must(t, os.Mkdir(lensDir, 0700))
	must(t, os.WriteFile(filepath.Join(lensDir, "new-lens.toml"), []byte(`id = "new-lens"
version = 1
enabled = true
[match]
lens_name = "Prime"
`), 0600))
	profiles, err := equipment.Reload(profilesDir, nil)
	must(t, err)
	active := equipment.NewActiveProfiles(profiles)
	open := func(key host.FileKey) (*os.File, error) { return root.Open(key.RelPath) }
	library := app.NewLibrary(pool, map[string]string{"photos": dir}, profilesDir, t.TempDir(), active, open, nil)
	uploads := app.NewUploads("photos", uploadRoot, files, open, active, files.HasOtherAvailableOriginal, pool)
	raw, err := fixtures.SyntheticARW(139, fixtures.ValidARW)
	must(t, err)
	file := filepath.Join(dir, "trip/second.arw")
	stamp := time.Date(2026, 1, 3, 9, 30, 0, 0, time.UTC)
	must(t, os.WriteFile(file, raw, 0600))
	must(t, os.Chtimes(file, stamp, stamp))
	_, err = pool.Exec(ctx, `INSERT INTO photos(quick_key,rating,lens_profile_override,imported_at) VALUES
 (decode(repeat('01',32),'hex'),3,NULL,'2026-01-01'),(decode(repeat('02',32),'hex'),4,'old-lens','2026-01-02'),(decode(repeat('03',32),'hex'),1,NULL,'2026-01-03');
 INSERT INTO tags(name) VALUES ('Other'),('Town'); INSERT INTO photo_tags(photo_id,tag_id) VALUES (2,2);
 INSERT INTO collections(name,kind,revision) VALUES ('Spare','manual',0),('Album','manual',3);
 INSERT INTO jobs(type,input,state,progress,created_at,result) VALUES
 ('queued-fixture','{}','queued',0,'2026-01-01',NULL),('running-fixture','{}','running',0.375,'2026-01-02',NULL),
 ('paged-fixture','{}','succeeded',1,'2026-01-03',(SELECT jsonb_agg(i ORDER BY i) FROM generate_series(1,503) i));`)
	must(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO photo_files(photo_id,root_id,rel_path,file_name,size,mtime) VALUES
 (1,1,'first.arw','first.arw',1,$1),(2,1,'trip/second.arw','second.arw',$2,$1),(3,1,'trip/sub/third.arw','third.arw',3,$1)`, stamp, len(raw))
	must(t, err)
	server := httptest.NewUnstartedServer(nil)
	authority := server.Listener.Addr().String()
	origins := []string{"https://" + authority}
	server.Config.Handler = httpapi.NewServer("", []string{authority}, origins, func(mux *http.ServeMux) {
		httpapi.RegisterLibrary(mux, library)
		httpapi.RegisterOrganize(mux, library)
		httpapi.RegisterUploads(mux, uploads)
		mcpserver.Register(mux, library, uploads, origins)
	})
	server.StartTLS()
	t.Cleanup(server.Close)
	client := mcp.NewClient(&mcp.Implementation{Name: "parity", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: server.URL + "/mcp", HTTPClient: server.Client()}, nil)
	must(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return fixture{pool: pool, session: session, server: server, profilesDir: profilesDir, host: authority}
}

func (f fixture) request(t *testing.T, method, path string, body []byte, status int) []byte {
	t.Helper()
	endpoint := path
	if strings.HasPrefix(path, "/") {
		endpoint = f.server.URL + path
	}
	req, err := http.NewRequestWithContext(t.Context(), method, endpoint, bytes.NewReader(body))
	must(t, err)
	if method == "PUT" {
		req.Header.Set("Content-Type", "application/octet-stream")
	} else if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := f.server.Client().Do(req)
	must(t, err)
	defer func() { _ = response.Body.Close() }()
	b, err := io.ReadAll(response.Body)
	must(t, err)
	if response.StatusCode != status {
		t.Fatalf("%s %s: HTTP %d, want %d: %s", method, path, response.StatusCode, status, b)
	}
	return b
}

func (f fixture) call(t *testing.T, tool string, args any) *mcp.CallToolResult {
	t.Helper()
	out, err := f.session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
	must(t, err)
	if out.IsError {
		t.Fatalf("%s: %s", tool, encoded(t, out.StructuredContent))
	}
	return out
}

func writeCameraProfile(t *testing.T, dir string, version int) {
	t.Helper()
	sub := filepath.Join(dir, "cameras")
	must(t, os.MkdirAll(sub, 0700))
	body := fmt.Sprintf(`id = "example-camera"
version = %d
enabled = true
raw_extensions = ["arw"]
[match]
make = "EXAMPLE"
model = "X1"
`, version)
	if version == 2 {
		must(t, os.WriteFile(filepath.Join(dir, "calibration.txt"), []byte("generated calibration asset"), 0600))
		body += "[assets]\ncolor_profile = \"calibration.txt\"\n"
	}
	must(t, os.WriteFile(filepath.Join(sub, "example.toml"), []byte(body), 0600))
}
