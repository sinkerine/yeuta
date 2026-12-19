package parity

import (
	"bytes"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/client"
)

const parityChangeID = "9f21b9ac-90f6-41af-baa6-c47ed9ff16e5"

var argumentTables = []string{"photos", "photo_files", "tags", "photo_tags", "collections", "collection_photos", "operations", "operation_items", "watched_folders", "jobs", "applied_changes"}

// argumentCase groups alternative witnesses for one action (or create kind).
// A witness counts only if removing its field changes an observation.
type argumentCase struct {
	tool, variant, body string
	preview             bool
}

func actionCases() []argumentCase {
	var cases []argumentCase
	add := func(tool, variant, body string, canPreview bool) {
		cases = append(cases, argumentCase{tool: tool, variant: variant, body: body})
		if canPreview {
			cases = append(cases, argumentCase{tool: tool, variant: variant, body: body, preview: true})
		}
	}
	add("update_tag", "rename", `{"action":"rename","tag_id":2,"name":"Renamed"}`, true)
	add("update_tag", "merge", `{"action":"merge","tag_id":2,"destination_id":1}`, true)
	add("update_tag", "delete", `{"action":"delete","tag_id":2}`, true)
	add("update_collection", "create/manual", `{"action":"create","kind":"manual","name":"Another album"}`, false)
	add("update_collection", "rename/manual", `{"action":"rename","collection_id":2,"base_revision":3,"name":"Renamed"}`, true)
	add("update_collection", "delete/manual", `{"action":"delete","collection_id":2,"base_revision":3}`, true)
	add("update_collection", "rename/smart", `{"action":"rename","collection_id":3,"base_revision":0,"name":"Renamed smart"}`, true)
	add("update_collection", "delete/smart", `{"action":"delete","collection_id":3,"base_revision":0}`, true)
	add("update_collection", "add", `{"action":"add","collection_id":2,"base_revision":3,"target":{"photo_ids":[1]}}`, true)
	add("update_collection", "remove", `{"action":"remove","collection_id":2,"base_revision":3,"photo_ids":[2,3]}`, true)
	add("update_library_folder", "watch", `{"action":"watch","folder":{"root":"photos","path":"trip"}}`, false)
	add("update_library_folder", "unwatch", `{"action":"unwatch","folder":{"root":"photos","path":"trip"}}`, false)
	add("update_library_folder", "rescan", `{"action":"rescan","folder":{"root":"photos","path":"trip/sub"}}`, false)
	return cases
}

func TestActionArgumentParity(t *testing.T) {
	httpSide, mcpSide := newFixture(t), newFixture(t)
	for _, f := range []fixture{httpSide, mcpSide} {
		seedArgumentActions(t, f)
	}
	cases := append(actionCases(), argumentCase{tool: "update_collection", variant: "create/smart", body: `{"action":"create","kind":"smart","name":"Town picks","filter":{"version":1,"tag":["Town"]}}`})
	runArgumentCases(t, httpSide, mcpSide, cases, nil)
}

func seedArgumentActions(t *testing.T, f fixture) {
	t.Helper()
	_, err := f.pool.Exec(t.Context(), `INSERT INTO watched_folders(root_id,rel_path,enabled) VALUES (1,'trip',true);
 INSERT INTO collection_photos(collection_id,photo_id,position) VALUES (2,2,0); UPDATE collections SET next_position=1 WHERE id=2;
 INSERT INTO collections(name,kind,filter) VALUES ('By tag','smart','{"version":1,"tag":["Town"]}')`)
	must(t, err)
}

// checkpoint restores only data owned by the tested use cases. These servers
// have no watcher or job worker, so requests cannot race the restore.
func checkpoint(t *testing.T, f fixture) func(*testing.T) {
	t.Helper()
	conn, err := f.pool.Acquire(t.Context())
	must(t, err)
	t.Cleanup(conn.Release)
	for _, table := range argumentTables {
		_, err := conn.Exec(t.Context(), "CREATE TEMP TABLE saved_"+table+" AS TABLE "+table)
		must(t, err)
	}
	return func(t *testing.T) {
		t.Helper()
		tx, err := conn.Begin(t.Context())
		must(t, err)
		defer func() { _ = tx.Rollback(t.Context()) }()
		_, err = tx.Exec(t.Context(), "TRUNCATE "+strings.Join(argumentTables, ",")+" RESTART IDENTITY")
		must(t, err)
		for _, table := range argumentTables {
			_, err = tx.Exec(t.Context(), "INSERT INTO "+table+" SELECT * FROM saved_"+table)
			must(t, err)
			var seq *string
			must(t, tx.QueryRow(t.Context(), `SELECT CASE WHEN EXISTS(SELECT 1 FROM pg_attribute WHERE attrelid=$1::text::regclass AND attname='id') THEN pg_get_serial_sequence($1,'id') END`, table).Scan(&seq))
			if seq != nil {
				_, err = tx.Exec(t.Context(), "SELECT setval($1,COALESCE(max(id),1),count(*)>0) FROM "+table, *seq)
				must(t, err)
			}
		}
		must(t, tx.Commit(t.Context()))
	}
}

func argumentState(t *testing.T, f fixture, source, id string) []any {
	t.Helper()
	state := f.snapshot(t, source, id)
	var changes []string
	must(t, f.pool.QueryRow(t.Context(), `SELECT ARRAY(SELECT change_id::text FROM applied_changes ORDER BY change_id)`).Scan(&changes))
	return append(state, changes)
}

// A preview on the same database can compare complete rows, including clocks
// and replay records that are normalized for cross-database comparisons.
func completeArgumentState(t *testing.T, f fixture) string {
	t.Helper()
	queries := make([]string, 0, len(argumentTables))
	for _, table := range argumentTables {
		queries = append(queries, "(SELECT jsonb_agg(to_jsonb(t) ORDER BY to_jsonb(t)) FROM "+table+" t)")
	}
	var state string
	must(t, f.pool.QueryRow(t.Context(), "SELECT jsonb_build_array("+strings.Join(queries, ",")+")::text").Scan(&state))
	return state
}

func runArgumentCases(t *testing.T, httpSide, mcpSide fixture, cases []argumentCase, seen map[string]map[string]bool) {
	t.Helper()
	resetHTTP, resetMCP := checkpoint(t, httpSide), checkpoint(t, mcpSide)
	for _, tc := range cases {
		t.Run(tc.tool+"/"+tc.variant+fmt.Sprintf("/preview=%v", tc.preview), func(t *testing.T) {
			resetHTTP(t)
			resetMCP(t)
			args := object(t, tc.body)
			if tc.preview {
				args["dry_run"] = true
			}
			if argumentWrite(tc.tool) {
				args["client_name"] = "parity"
				args["change_id"] = parityChangeID
			}
			var httpBefore, mcpBefore string
			if tc.preview {
				httpBefore = completeArgumentState(t, httpSide)
				mcpBefore = completeArgumentState(t, mcpSide)
			}
			before := argumentState(t, mcpSide, "mcp", "")
			httpValue := callArgumentHTTP(t, httpSide, tc.tool, args)
			mcpValue := callArgumentMCP(t, mcpSide.session, tc.tool, args)
			equal(t, mcpValue, httpValue)
			if result, ok := mcpValue.(map[string]any); ok {
				if _, isError := result["error"]; isError {
					if target, ok := args["target"].(map[string]any); !ok || target["max_photos"] == nil {
						t.Fatalf("valid variant returned an error: %v", mcpValue)
					}
					contains(t, result, object(t, `{"error":{"code":"too_many"}}`))
				}
			}

			after := argumentState(t, mcpSide, "mcp", "")
			equal(t, after, argumentState(t, httpSide, "web", "browser"))
			if tc.preview {
				if completeArgumentState(t, httpSide) != httpBefore || completeArgumentState(t, mcpSide) != mcpBefore {
					t.Fatal("dry run wrote persistent state")
				}
			} else if argumentWrite(tc.tool) && reflect.DeepEqual(after, before) {
				t.Fatal("applying the request left no persistent result")
			}

			if tc.variant == "create/smart" {
				// Check the saved filter reaches the catalog search, not just its own echo.
				collection := mcpValue.(map[string]any)["collection"].(map[string]any)
				equal(t, collection["filter"], args["filter"])
				query := map[string]any{"filter": map[string]any{"version": 1, "source": map[string]any{"collection_id": collection["id"]}}, "limit": 500}
				got := callArgumentMCP(t, mcpSide.session, "search_photos", query)
				equal(t, got, callArgumentHTTP(t, httpSide, "search_photos", query))
				want := `{"photo_ids":[4,5,6],"total":3}`
				if args["filter"].(map[string]any)["text"] == nil {
					want = `{"photo_ids":[2],"total":1}`
				}
				equal(t, got, object(t, want))
			}
			if seen == nil {
				return
			}
			key := tc.tool + "/" + tc.variant
			witnesses := seen[key]
			if witnesses == nil {
				witnesses = map[string]bool{}
				seen[key] = witnesses
			}
			for _, field := range argumentFields(args, "") {
				if witnesses[field] {
					continue
				}
				resetMCP(t)
				changed := object(t, string(encoded(t, args)))
				omitArgument(changed, field)
				got := callArgumentMCP(t, mcpSide.session, tc.tool, changed)
				witnesses[field] = !reflect.DeepEqual(got, mcpValue) || !reflect.DeepEqual(argumentState(t, mcpSide, "mcp", ""), after)
			}
		})
	}
}

func argumentWrite(tool string) bool {
	switch tool {
	case "search_photos", "get_filter_values", "get_photo", "get_photo_summaries", "get_thumbnail", "list_tags", "list_collections", "list_operations", "list_library_folders", "list_equipment", "list_jobs", "get_job":
		return false
	default:
		return true
	}
}

func callArgumentMCP(t *testing.T, session *mcp.ClientSession, tool string, args map[string]any) any {
	t.Helper()
	out, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
	must(t, err)
	if tool == "get_thumbnail" && !out.IsError {
		image := out.Content[0].(*mcp.ImageContent)
		return image.Data
	}
	return normalizeArgumentResult(t, tool, decode(t, encoded(t, out.StructuredContent)))
}

func callArgumentHTTP(t *testing.T, f fixture, tool string, args map[string]any) any {
	t.Helper()
	body := maps.Clone(args)
	var method, path string
	for _, row := range useCases {
		if row.tool == tool {
			method, path, _ = strings.Cut(row.route, " ")
			break
		}
	}
	if path == "" {
		t.Fatalf("missing route for %s", tool)
	}
	q := url.Values{}
	moveQuery := func(key string) {
		if v, ok := body[key]; ok {
			q.Set(key, fmt.Sprint(v))
			delete(body, key)
		}
	}
	if strings.Contains(path, "{id}") {
		key := "id"
		switch tool {
		case "get_photo", "get_thumbnail":
			key = "photo_id"
		case "get_job", "cancel_job":
			key = "job_id"
		}
		path = strings.Replace(path, "{id}", fmt.Sprint(body[key]), 1)
		delete(body, key)
	}
	switch tool {
	case "list_library_folders":
		if folder, ok := body["folder"].(map[string]any); ok {
			for k, v := range folder {
				q.Set(k, fmt.Sprint(v))
			}
		}
	case "list_jobs":
		moveQuery("state")
	case "list_operations":
		moveQuery("before_id")
		moveQuery("limit")
	case "get_job", "update_photos", "set_lens_profile", "update_collection":
		moveQuery("offset")
	}
	var data []byte
	if method == "POST" {
		if argumentWrite(tool) {
			body["client_id"] = "browser"
		}
		data = encoded(t, body)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, f.server.URL+"/api/v1"+path+"?"+q.Encode(), bytes.NewReader(data))
	must(t, err)
	res, err := f.server.Client().Do(req)
	must(t, err)
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(res.Body)
	must(t, err)
	if res.StatusCode == 200 && tool == "get_thumbnail" {
		return raw
	}
	if res.Header.Get("Content-Type") == api.PhotoSearchStreamMediaType {
		var result api.SearchPhotosResult
		must(t, client.ReadPhotoSearch(bytes.NewReader(raw), func(part api.PhotoSearchPart) error {
			result.Total = part.Total
			result.PhotoIDs = append(result.PhotoIDs, part.PhotoIDs...)
			return nil
		}))
		raw = encoded(t, result)
	}
	return normalizeArgumentResult(t, tool, decode(t, raw))
}

func normalizeArgumentResult(t *testing.T, tool string, value any) any {
	t.Helper()
	if v, ok := value.(map[string]any); ok {
		if tool == "create_upload" && v["upload_url"] != nil {
			ticket, err := url.Parse(v["upload_url"].(string))
			must(t, err)
			if !strings.HasPrefix(ticket.Path, "/api/v1/uploads/") {
				t.Fatal(ticket)
			}
			v["upload_url"] = "ticket"
		}
		if tool == "list_operations" && v["operations"] != nil {
			for _, entry := range v["operations"].([]any) {
				o := entry.(map[string]any)
				for _, key := range []string{"source", "client_id", "created_at"} {
					delete(o, key)
				}
			}
		}
	}
	return value
}

func argumentFields(fields map[string]any, prefix string) []string {
	var paths []string
	for key, value := range fields {
		path := prefix + key
		paths = append(paths, path)
		if nested, ok := value.(map[string]any); ok {
			paths = append(paths, argumentFields(nested, path+".")...)
		}
	}
	slices.Sort(paths)
	return paths
}

func omitArgument(fields map[string]any, path string) {
	key, rest, more := strings.Cut(path, ".")
	if !more {
		delete(fields, key)
		return
	}
	omitArgument(fields[key].(map[string]any), rest)
}
