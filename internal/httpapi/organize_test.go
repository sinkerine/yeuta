package httpapi

import (
	"encoding/json"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/client"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestOrganizeValidationBeforeDispatch(t *testing.T) {
	// Install on the same protected mux as production.
	s := NewServer("", []string{"example.test"}, []string{"https://example.test"}, func(m *http.ServeMux) { RegisterOrganize(m, nil) })
	for _, tc := range []struct {
		host, origin, source, body string
		status                     int
	}{
		{"wrong.test", "", "web", "{}", 403}, {"example.test", "https://wrong.test", "web", "{}", 403},
		{"example.test", "", "mcp", "{}", 400}, {"example.test", "", "system", "{}", 400},
		{"example.test", "", "web", `{"unknown":1}`, 400},
	} {
		r := httptest.NewRequest("POST", "http://"+tc.host+"/api/v1/photos/update", strings.NewReader(tc.body))
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		r.Header.Set("X-Yeuta-Source", tc.source)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("%+v: %d %s", tc, w.Code, w.Body.String())
		}
	}
}

func TestOrganizeSuccessBodiesAndConflicts(t *testing.T) {
	f := newLibraryHTTPFixture(t)
	f.handler = NewServer("", []string{"library.test"}, []string{"https://library.test"}, func(m *http.ServeMux) { RegisterOrganize(m, f.app) })
	_, err := f.pool.Exec(t.Context(), `INSERT INTO photos(quick_key) SELECT decode(repeat('00',32),'hex') FROM generate_series(1,1001);
  INSERT INTO photo_files(photo_id,root_id,rel_path,file_name,size,mtime) SELECT p.id,r.id,'a/'||p.id||'.arw',p.id||'.arw',1,now() FROM photos p CROSS JOIN library_roots r WHERE r.name='photos'`)
	mustHTTP(t, err)
	assert := func(method, path, body string, status int, want any) {
		t.Helper()
		response := f.request(t, method, path, body)
		if response.Code != status {
			t.Fatalf("%s: HTTP %d: %s", path, response.Code, response.Body)
		}
		raw, err := json.Marshal(want)
		mustHTTP(t, err)
		var gotTree, wantTree any
		mustHTTP(t, json.Unmarshal(response.Body.Bytes(), &gotTree))
		mustHTTP(t, json.Unmarshal(raw, &wantTree))
		if !reflect.DeepEqual(gotTree, wantTree) {
			t.Fatalf("%s: got %s, want %s", path, response.Body, raw)
		}
	}
	applied := func(op int64, id int64) api.BatchResult {
		return api.BatchResult{OperationID: op, Applied: 1, Items: []api.BatchItem{{PhotoID: id, Status: "applied"}}}
	}
	assert("POST", "/photos/search", `{"filter":{"version":1},"offset":1000,"limit":1}`, 200, api.SearchPhotosResult{PhotoIDs: []int64{1001}, Total: 1001})
	stream := f.request(t, "POST", "/photos/search", `{"filter":{"version":1}}`)
	if stream.Code != 200 || stream.Header().Get("Content-Type") != api.PhotoSearchStreamMediaType || !stream.Flushed {
		t.Fatalf("stream headers %v / %d", stream.Header(), stream.Code)
	}
	count, parts := 0, 0
	mustHTTP(t, client.ReadPhotoSearch(stream.Body, func(part api.PhotoSearchPart) error {
		parts++
		if part.Total != 1001 || part.Offset != count {
			t.Fatal(part)
		}
		for _, id := range part.PhotoIDs {
			count++
			if id != int64(count) {
				t.Fatalf("ID %d at %d", id, count)
			}
		}
		return nil
	}))
	if parts != 3 || count != 1001 {
		t.Fatalf("stream had %d parts, %d IDs", parts, count)
	}
	assert("POST", "/photos/facets", `{"filter":{"version":1},"field":"rating"}`, 200, api.GetFilterValuesResult{Values: []api.FilterValue{{Value: 0, Count: 1001}}})
	write := `"client_id":"ui","client_name":"Viewer"`
	metadata := `{` + write + `,"change_id":"aaaa0000-0000-0000-0000-000000000001","target":{"photo_ids":[1]},"rating":3,"add_tags":["City"]}`
	assert("POST", "/photos/update", metadata, 200, applied(1, 1))
	assert("POST", "/photos/update", metadata, 200, applied(1, 1))
	assert("POST", "/photos/update", strings.Replace(metadata, `"rating":3`, `"rating":4`, 1), 409, api.ErrorResponse{Error: api.Error{Code: api.Conflict, Message: "change_id already belongs to a different request"}})
	assert("POST", "/photos/update", `{`+write+`,"target":{"folder":{"root":"photos","path":"a"}} ,"rating":1}`, 413, api.ErrorResponse{Error: api.Error{Code: api.TooMany, Message: "target exceeds the limit of 1000 photos", Details: map[string]int{"count": 1001}}})
	assert("POST", "/photos/update", `{`+write+`,"target":{"photo_ids":[1]},"dry_run":true}`, 200, api.TargetPreview{Count: 1, PhotoIDs: []int64{1}, FileNames: []string{"1.arw"}})
	assert("POST", "/photos/lens-profile", `{`+write+`,"target":{"photo_ids":[1]},"profile_id":null}`, 200, api.BatchResult{OperationID: 2, Skipped: 1, Items: []api.BatchItem{{PhotoID: 1, Status: "skipped", Reason: "no change"}}})
	assert("GET", "/tags", "", 200, api.ListTagsResult{Tags: []api.Tag{{ID: 1, Name: "City", Count: 1}}})
	assert("POST", "/tags/update", `{`+write+`,"action":"rename","tag_id":1,"name":"Town"}`, 200, api.UpdateTagResult{Count: 1})
	assert("GET", "/tags", "", 200, api.ListTagsResult{Tags: []api.Tag{{ID: 1, Name: "Town", Count: 1}}})
	c := api.Collection{ID: 1, Name: "Manual", Kind: "manual"}
	assert("POST", "/collections/update", `{`+write+`,"action":"create","name":"Manual","kind":"manual"}`, 200, api.UpdateCollectionResult{Collection: &c})
	assert("POST", "/collections/update", `{`+write+`,"action":"add","collection_id":1,"base_revision":0,"target":{"photo_ids":[1]}}`, 200, applied(3, 1))
	c.Revision = 1
	assert("GET", "/collections", "", 200, api.ListCollectionsResult{Collections: []api.Collection{c}})
	assert("POST", "/collections/update", `{`+write+`,"action":"delete","collection_id":1,"base_revision":0}`, 409, api.ErrorResponse{Error: api.Error{Code: api.Conflict, Message: "collection changed elsewhere", Details: map[string]any{"current": c}}})
	var last time.Time
	mustHTTP(t, f.pool.QueryRow(t.Context(), `SELECT created_at FROM operations WHERE id=3`).Scan(&last))
	assert("GET", "/operations?limit=1", "", 200, api.ListOperationsResult{Operations: []api.Operation{{ID: 3, Type: "update_collection", Source: "web", ClientID: "ui", ClientName: "Viewer", State: "applied", CreatedAt: last}}})
	assert("POST", "/operations/3/undo", `{`+write+`}`, 200, applied(3, 1))
	assert("POST", "/operations/3/undo", `{`+write+`,"redo":true}`, 200, applied(3, 1))
	assert("POST", "/operations/1/undo", `{`+write+`}`, 200, applied(1, 1))
	assert("GET", "/tags", "", 200, api.ListTagsResult{Tags: []api.Tag{{ID: 1, Name: "Town", Count: 0}}})
	req := httptest.NewRequest("POST", "http://library.test/api/v1/photos/update", strings.NewReader(`{`+write+`,"target":{"folder":{"root":"photos","path":"a"},"max_photos":1001},"rating":2}`))
	req.Header.Set(api.HTTPSourceHeader, "desktop")
	req.Header.Set("Origin", "https://library.test")
	queued := httptest.NewRecorder()
	f.handler.ServeHTTP(queued, req)
	if queued.Code != 200 || strings.TrimSpace(queued.Body.String()) != `{"job_id":1,"operation_id":4,"count":1001}` {
		t.Fatalf("queued: %d %s", queued.Code, queued.Body)
	}
	var source string
	mustHTTP(t, f.pool.QueryRow(t.Context(), `SELECT source FROM operations WHERE id=4`).Scan(&source))
	if source != "desktop" {
		t.Fatal(source)
	}
}
