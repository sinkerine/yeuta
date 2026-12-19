package parity

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/tests/fixtures"
	"testing"
)

type useCase struct {
	app, route, tool                string
	id, query, args, httpBody, want string
}

var useCases = []useCase{
	{app: "Library.SearchPhotos", route: "POST /photos/search", tool: "search_photos", args: `{"filter":{"version":1},"sort":{"by":"rating","desc":true},"offset":1,"limit":1}`, want: `{"photo_ids":[1],"total":3}`},
	{app: "Library.GetFilterValues", route: "POST /photos/facets", tool: "get_filter_values", args: `{"filter":{"version":1,"tag":["Town"]},"field":"rating"}`, want: `{"values":[{"value":4,"count":1}]}`},
	{app: "Library.GetPhoto", route: "GET /photos/{id}", tool: "get_photo", id: "2", args: `{"photo_id":2}`, want: `{"id":2,"rating":4}`},
	{app: "Library.GetPhotoSummaries", route: "POST /photos/summaries", tool: "get_photo_summaries", args: `{"photo_ids":[3,999,2]}`, want: `{"photos":[{"photo_id":3,"rating":1,"revision":0,"flag":"none","color_label":"none","file_name":"third.arw"},{"photo_id":2,"rating":4,"revision":0,"flag":"none","color_label":"none","file_name":"second.arw"}]}`},
	{app: "Library.GetThumbnail", route: "GET /photos/{id}/thumbnail", tool: "get_thumbnail", id: "2", args: `{"photo_id":2}`},
	{app: "Library.UpdatePhotos", route: "POST /photos/update", tool: "update_photos", args: `{"target":{"photo_ids":[2]},"rating":5,"flag":"reject","color_label":"purple","add_tags":["Road"],"remove_tags":["Town"]}`, want: `{"operation_id":1,"applied":1,"skipped":0,"failed":0,"items":[{"photo_id":2,"status":"applied"}]}`},
	{app: "Library.SetLensProfile", route: "POST /photos/lens-profile", tool: "set_lens_profile", args: `{"target":{"photo_ids":[2]},"profile_id":null}`, want: `{"operation_id":2,"applied":1,"items":[{"photo_id":2,"status":"applied"}]}`},
	{app: "Library.ListTags", route: "GET /tags", tool: "list_tags", args: `{}`, want: `{"tags":[{"id":1,"name":"Other","count":0},{"id":3,"name":"Road","count":1},{"id":2,"name":"Town","count":0}]}`},
	{app: "Library.UpdateTag", route: "POST /tags/update", tool: "update_tag", args: `{"action":"rename","tag_id":3,"name":"Route"}`, want: `{"count":1}`},
	{app: "Library.ListCollections", route: "GET /collections", tool: "list_collections", args: `{}`, want: `{"collections":[{"id":1,"name":"Spare","kind":"manual","revision":0},{"id":2,"name":"Album","kind":"manual","revision":3}]}`},
	{app: "Library.UpdateCollection", route: "POST /collections/update", tool: "update_collection", args: `{"action":"add","collection_id":2,"base_revision":3,"target":{"photo_ids":[3]}}`, want: `{"operation_id":3,"applied":1,"items":[{"photo_id":3,"status":"applied"}]}`},
	{app: "Library.ListOperations", route: "GET /operations", tool: "list_operations", query: "?before_id=3&limit=1", args: `{"before_id":3,"limit":1}`, want: `{"operations":[{"id":2,"type":"set_lens_profile","client_name":"parity","state":"applied","count":1}]}`},
	{app: "Library.UndoOperation", route: "POST /operations/{id}/undo", tool: "undo_operation", id: "1", args: `{"id":1,"redo":false}`, httpBody: `{"redo":false}`, want: `{"operation_id":1,"applied":1,"items":[{"photo_id":2,"status":"applied"}]}`},
	{app: "Uploads.CreateUpload", route: "POST /uploads", tool: "create_upload", args: `{"file_name":"incoming.arw"}`},
	{app: "Library.ListLibraryFolders", route: "GET /folders", tool: "list_library_folders", query: "?root=photos&path=trip&recursive=true", args: `{"folder":{"root":"photos","path":"trip","recursive":true}}`, want: `{"folders":[{"root":"photos","path":"trip","photo_count":2},{"root":"photos","path":"trip/sub","photo_count":1}]}`},
	{app: "Library.UpdateLibraryFolder", route: "POST /folders/update", tool: "update_library_folder", args: `{"folder":{"root":"photos","path":"trip/sub"},"action":"rescan"}`, want: `{"folder":{"root":"photos","path":"trip/sub","photo_count":1,"watched":false},"job_id":4}`},
	{app: "Library.ListEquipment", route: "GET /equipment", tool: "list_equipment", args: `{}`, want: `{"profiles":[{"id":"example-camera","kind":"camera","version":1,"enabled":true,"color_calibration_available":false},{"id":"new-lens","kind":"lens","version":1,"enabled":true}]}`},
	{app: "Library.ReloadEquipment", route: "POST /equipment/reload", tool: "reload_equipment", args: `{}`, want: `{"profiles":[{"id":"example-camera","kind":"camera","version":2,"enabled":true,"color_calibration_available":true},{"id":"new-lens","kind":"lens","version":1,"enabled":true}]}`},
	{app: "Library.ListJobs", route: "GET /jobs", tool: "list_jobs", query: "?state=running", args: `{"state":"running"}`, want: `{"jobs":[{"id":2,"state":"running","progress":0.375}]}`},
	{app: "Library.GetJob", route: "GET /jobs/{id}", tool: "get_job", id: "3", query: "?offset=500", args: `{"job_id":3,"offset":500}`, want: `{"id":3,"state":"succeeded","result":[501,502,503]}`},
	{app: "Library.CancelJob", route: "POST /jobs/{id}/cancel", tool: "cancel_job", id: "2", args: `{"job_id":2}`, httpBody: `{}`, want: `{"id":2,"state":"running","cancel_requested":true}`},
}

var appHelpers = map[string]string{
	"NewLibrary":                       "constructs the use-case receiver",
	"NewUploads":                       "constructs the upload receiver",
	"Library.OperationStore":           "selects internal operation fields",
	"Library.RecordOperation":          "shared operation persistence, not a separate action",
	"Library.ResolveTarget":            "resolves a target within a use case transaction",
	"Library.PreviewTarget":            "shared implementation of tool dry runs",
	"Library.WorkTargetBatches":        "worker loop",
	"Library.SearchPhotoIDs":           "unpaged HTTP representation of SearchPhotos",
	"Uploads.PutUpload":                "PUT /uploads/{token}: client-only raw upload body",
	"TargetBatch.WireResult":           "selects the HTTP or MCP response value",
	"PhotoOperationFields.ReadFields":  "implements the internal undo field store",
	"PhotoOperationFields.WriteFields": "implements the internal undo field store",
}

func TestUseCaseInventory(t *testing.T) {
	mapped := map[string]bool{}
	for _, row := range useCases {
		if mapped[row.app] || row.route == "" || row.tool == "" || row.args == "" {
			t.Fatalf("invalid use case row: %+v", row)
		}
		mapped[row.app] = true
	}
	const appDir = "../../internal/app"
	files, err := os.ReadDir(appDir)
	must(t, err)
	fset := token.NewFileSet()
	for _, entry := range files {
		file := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(file, ".go") || strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(fset, filepath.Join(appDir, file), nil, parser.SkipObjectResolution)
		must(t, err)
		for _, declaration := range parsed.Decls {
			fn, ok := declaration.(*ast.FuncDecl)
			if !ok || !fn.Name.IsExported() {
				continue
			}
			name := fn.Name.Name
			if fn.Recv != nil {
				receiver := receiverName(fn.Recv.List[0].Type)
				if !ast.IsExported(receiver) {
					continue
				}
				name = receiver + "." + name
			}
			if !mapped[name] && appHelpers[name] == "" {
				t.Errorf("%s: unmapped use case: %s", file, name)
			}
			delete(mapped, name)
		}
	}
	for name := range mapped {
		t.Errorf("no app function for %s", name)
	}
}

func receiverName(expr ast.Expr) string {
	switch receiver := expr.(type) {
	case *ast.Ident:
		return receiver.Name
	case *ast.StarExpr:
		return receiverName(receiver.X)
	case *ast.IndexExpr:
		return receiverName(receiver.X)
	case *ast.IndexListExpr:
		return receiverName(receiver.X)
	default:
		return ""
	}
}

func TestHTTPAndMCPParity(t *testing.T) {
	httpSide, mcpSide := newFixture(t), newFixture(t)
	tools, err := mcpSide.session.ListTools(t.Context(), nil)
	must(t, err)
	if len(tools.Tools) != len(useCases) {
		t.Fatalf("got %d tools, want %d", len(tools.Tools), len(useCases))
	}
	for _, tc := range useCases {
		if !t.Run(tc.tool, func(t *testing.T) {
			if tc.tool == "reload_equipment" {
				writeCameraProfile(t, httpSide.profilesDir, 2)
				writeCameraProfile(t, mcpSide.profilesDir, 2)
			}
			method, route, _ := strings.Cut(tc.route, " ")
			path := strings.ReplaceAll(route, "{id}", tc.id) + tc.query
			arguments := object(t, tc.args)
			var body []byte
			if method == "POST" {
				httpArgs := object(t, tc.args)
				if tc.httpBody != "" {
					httpArgs = object(t, tc.httpBody)
				}
				httpArgs["client_name"], httpArgs["client_id"] = "parity", "browser"
				arguments["client_name"] = "parity"
				if !argumentWrite(tc.tool) {
					for _, args := range []map[string]any{httpArgs, arguments} {
						delete(args, "client_name")
						delete(args, "client_id")
					}
				}
				body, err = json.Marshal(httpArgs)
				must(t, err)
			}
			httpResult := httpSide.request(t, method, "/api/v1"+path, body, http.StatusOK)
			mcpResult := mcpSide.call(t, tc.tool, arguments)
			switch tc.tool {
			case "get_thumbnail":
				if len(mcpResult.Content) != 1 {
					t.Fatal(mcpResult)
				}
				image, ok := mcpResult.Content[0].(*mcp.ImageContent)
				if !ok || image.MIMEType != "image/jpeg" || !bytes.Equal(image.Data, httpResult) || len(image.Data) < 16 {
					t.Fatalf("image parity failed: %T", mcpResult.Content[0])
				}
			case "create_upload":
				for _, entry := range []struct {
					f        fixture
					raw      []byte
					absolute bool
				}{{httpSide, httpResult, false}, {mcpSide, encoded(t, mcpResult.StructuredContent), true}} {
					var ticket api.CreateUploadResult
					must(t, json.Unmarshal(entry.raw, &ticket))
					u, err := url.Parse(ticket.UploadURL)
					must(t, err)
					if entry.absolute {
						if u.Scheme != "https" || u.Host != entry.f.host {
							t.Fatalf("upload URL = %s", u)
						}
					} else if u.IsAbs() {
						t.Fatalf("HTTP upload ticket unexpectedly absolute: %s", u)
					}
					if !strings.HasPrefix(u.Path, "/api/v1/uploads/") {
						t.Fatal(u)
					}
					raw, err := fixtures.SyntheticARW(954, fixtures.ValidARW)
					must(t, err)
					got := entry.f.request(t, "PUT", ticket.UploadURL, raw, http.StatusOK)
					contains(t, decode(t, got), decode(t, []byte(`{"photo_id":4,"file_name":"incoming.arw","duplicate":false}`)))
				}
			default:
				httpValue, mcpValue := decode(t, httpResult), decode(t, encoded(t, mcpResult.StructuredContent))
				if tc.tool == "list_operations" {
					for _, entry := range []struct {
						value            any
						source, clientID string
					}{{httpValue, "web", "browser"}, {mcpValue, "mcp", ""}} {
						operations := entry.value.(map[string]any)["operations"].([]any)
						if len(operations) != 1 {
							t.Fatal(operations)
						}
						operation := operations[0].(map[string]any)
						if operation["source"] != entry.source || (entry.clientID != "" && operation["client_id"] != entry.clientID) || (entry.clientID == "" && operation["client_id"] != nil) {
							t.Fatalf("wrong operation ownership: %v", operation)
						}
						delete(operation, "source")
						delete(operation, "client_id")
						delete(operation, "created_at")
					}
				}
				equal(t, httpValue, mcpValue)
				if tc.want != "" {
					contains(t, mcpValue, decode(t, []byte(tc.want)))
				}
			}
			equal(t, httpSide.snapshot(t, "web", "browser"), mcpSide.snapshot(t, "mcp", ""))
		}) {
			t.FailNow()
		}
	}
}

func encoded(t *testing.T, v any) []byte { t.Helper(); b, e := json.Marshal(v); must(t, e); return b }
func decode(t *testing.T, b []byte) any {
	t.Helper()
	var v any
	must(t, json.Unmarshal(b, &v))
	return v
}
func object(t *testing.T, s string) map[string]any {
	t.Helper()
	return decode(t, []byte(s)).(map[string]any)
}
func equal(t *testing.T, a, b any) {
	t.Helper()
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("got %s, want %s", encoded(t, a), encoded(t, b))
	}
}
func contains(t *testing.T, actual, want any) {
	t.Helper()
	switch w := want.(type) {
	case map[string]any:
		a, ok := actual.(map[string]any)
		if !ok {
			t.Fatalf("wanted %s in %s", encoded(t, w), encoded(t, actual))
		}
		for key, value := range w {
			if got, ok := a[key]; ok {
				contains(t, got, value)
			} else {
				t.Fatalf("missing %s in %s", key, encoded(t, a))
			}
		}
	case []any:
		a, ok := actual.([]any)
		if !ok || len(a) != len(w) {
			t.Fatalf("got %s, want %s", encoded(t, actual), encoded(t, w))
		}
		for i := range w {
			contains(t, a[i], w[i])
		}
	default:
		equal(t, actual, want)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (f fixture) snapshot(t *testing.T, source, clientID string) []any {
	t.Helper()
	var state []any
	for _, query := range []string{
		`SELECT jsonb_agg(to_jsonb(p)-'imported_at'-'edited_at' ORDER BY id) FROM photos p`,
		`SELECT jsonb_agg(to_jsonb(f)-'mtime'-'last_seen_at' ORDER BY id) FROM photo_files f`,
		`SELECT jsonb_agg(to_jsonb(t) ORDER BY id) FROM tags t`,
		`SELECT jsonb_agg(to_jsonb(t) ORDER BY photo_id,tag_id) FROM photo_tags t`,
		`SELECT jsonb_agg(to_jsonb(c) ORDER BY id) FROM collections c`,
		`SELECT jsonb_agg(to_jsonb(c) ORDER BY collection_id,position) FROM collection_photos c`,
		`SELECT jsonb_agg(to_jsonb(o)-'created_at' ORDER BY id) FROM operations o`,
		`SELECT jsonb_agg(to_jsonb(o) ORDER BY operation_id,photo_id) FROM operation_items o`,
		`SELECT jsonb_agg(to_jsonb(w)-'last_scan_at' ORDER BY root_id,rel_path) FROM watched_folders w`,
		`SELECT jsonb_agg(to_jsonb(j)-'created_at'-'updated_at'-'finished_at'-'available_at' ORDER BY id) FROM jobs j`,
	} {
		var value []byte
		must(t, f.pool.QueryRow(t.Context(), query).Scan(&value))
		if value == nil {
			state = append(state, nil)
			continue
		}
		list := decode(t, value).([]any)
		if strings.Contains(query, "FROM operations o") {
			for _, entry := range list {
				op := entry.(map[string]any)
				if op["source"] != source || (op["client_id"] != clientID && (clientID != "" || op["client_id"] != nil)) {
					t.Fatalf("wrong stored ownership: %v", op)
				}
				delete(op, "source")
				delete(op, "client_id")
			}
		}
		state = append(state, list)
	}
	return state
}

var clientOnlyRoutes = []string{"GET /events", "PUT /uploads/{token}"}

func TestClientOnlyRoutes(t *testing.T) {
	for _, route := range clientOnlyRoutes {
		for _, tc := range useCases {
			if route == tc.route {
				t.Fatalf("client-only route in use-case table: %s", route)
			}
		}
	}
}

func TestMCPConflictReplayAndOwnership(t *testing.T) {
	f := newFixture(t)
	callError := func(tool, arguments, expected string) {
		t.Helper()
		got, err := f.session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: object(t, arguments)})
		must(t, err)
		if !got.IsError {
			t.Fatalf("%s unexpectedly succeeded: %+v", tool, got)
		}
		equal(t, decode(t, encoded(t, got.StructuredContent)), decode(t, []byte(expected)))
	}
	callError("update_collection", `{"client_name":"agent","action":"rename","collection_id":2,"base_revision":1,"name":"New"}`, `{"error":{"code":"conflict","message":"collection changed elsewhere","details":{"current":{"id":2,"name":"Album","kind":"manual","revision":3}}}}`)
	write := object(t, `{"client_name":"agent","change_id":"79d274b3-d612-4807-a6c3-14c14301f953","target":{"photo_ids":[2]},"rating":5}`)
	first := f.call(t, "update_photos", write)
	replay := f.call(t, "update_photos", write)
	equal(t, first.StructuredContent, replay.StructuredContent)
	contains(t, decode(t, encoded(t, first.StructuredContent)), decode(t, []byte(`{"operation_id":1,"applied":1,"items":[{"photo_id":2,"status":"applied"}]}`)))
	write["rating"] = 2
	callError("update_photos", string(encoded(t, write)), `{"error":{"code":"conflict","message":"change_id already belongs to a different request","details":null}}`)
	raw := f.request(t, "POST", "/api/v1/photos/update", []byte(`{"client_name":"Viewer","client_id":"browser","target":{"photo_ids":[3]},"rating":4}`), http.StatusOK)
	contains(t, decode(t, raw), decode(t, []byte(`{"operation_id":2,"applied":1}`)))
	undo, err := f.session.CallTool(t.Context(), &mcp.CallToolParams{Name: "undo_operation", Arguments: object(t, `{"client_name":"Viewer","id":2}`)})
	must(t, err)
	if !undo.IsError {
		t.Fatalf("MCP caller took UI operation ownership: %+v", undo)
	}
	contains(t, decode(t, encoded(t, undo.StructuredContent)), decode(t, []byte(`{"error":{"code":"conflict"}}`)))
	var firstSource, firstName, secondSource, secondID string
	var firstID *string
	var ops, revision, uiRating int
	must(t, f.pool.QueryRow(t.Context(), `SELECT o.source,o.client_name,o.client_id,p.revision,(SELECT count(*) FROM operations) FROM operations o,photos p WHERE o.id=1 AND p.id=2`).Scan(&firstSource, &firstName, &firstID, &revision, &ops))
	must(t, f.pool.QueryRow(t.Context(), `SELECT o.source,o.client_id,p.rating FROM operations o,photos p WHERE o.id=2 AND p.id=3`).Scan(&secondSource, &secondID, &uiRating))
	if firstSource != "mcp" || firstName != "agent" || (firstID != nil && *firstID != "") || revision != 1 || ops != 2 || secondSource != "web" || secondID != "browser" || uiRating != 4 {
		t.Fatalf("first operation = %s/%s/%v rev %d total %d; UI = %s/%s rating %d", firstSource, firstName, firstID, revision, ops, secondSource, secondID, uiRating)
	}
}
