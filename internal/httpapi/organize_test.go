package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/client"
	"github.com/sinkerine/yeuta/internal/jobs"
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
	assert("GET", "/operations?limit=1", "", 200, api.ListOperationsResult{Operations: []api.Operation{{ID: 3, Type: "update_collection", Source: "web", ClientID: "ui", ClientName: "Viewer", State: "applied", CreatedAt: last, Count: 1}}})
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

func organizeFixture(t *testing.T) libraryHTTPFixture {
	f := newLibraryHTTPFixture(t)
	f.handler = NewServer("", []string{"library.test"}, nil, func(m *http.ServeMux) { RegisterOrganize(m, f.app); RegisterLibrary(m, f.app) })
	return f
}

func TestOrganizeFullFilter(t *testing.T) {
	f := organizeFixture(t)
	// Every distractor violates exactly one filter clause. ID 4 violates only
	// rating, making it the extra row in the rating facet's counts.
	_, err := f.pool.Exec(t.Context(), `INSERT INTO photos(id,quick_key,rating,flag,color_label,edited_at,captured_local,camera_model,lens_name,iso,aperture,shutter_seconds,focal_mm,orientation,imported_at)
 SELECT i,decode(repeat('00',32),'hex'),CASE WHEN i=4 THEN 1 ELSE 3 END,
 CASE WHEN i=5 THEN 'none' ELSE 'pick' END,CASE WHEN i=6 THEN 'none' ELSE 'red' END,
 CASE WHEN i<>7 THEN '2026-01-02 12:00:00+00'::timestamptz END,
 CASE WHEN i=8 THEN '2025-01-02'::timestamp ELSE '2026-01-02'::timestamp END,
 CASE WHEN i=9 THEN 'other' ELSE 'camera' END,CASE WHEN i=10 THEN 'other' ELSE 'lens' END,
 CASE WHEN i=11 THEN 800 ELSE 200 END,CASE WHEN i=12 THEN 12 ELSE 4 END,
 CASE WHEN i=13 THEN 1 ELSE 0.01 END,CASE WHEN i=14 THEN 100 ELSE 35 END,
 CASE WHEN i=15 THEN 2 ELSE 1 END,'2026-01-03'::timestamptz FROM generate_series(1,17) i;
 INSERT INTO tags(id,name) VALUES(1,'trip'); INSERT INTO photo_tags SELECT id,1 FROM photos WHERE id<>16;
 INSERT INTO photo_files(photo_id,root_id,rel_path,file_name,size,mtime,available)
 SELECT p.id,r.id,(CASE WHEN p.id=2 THEN 'other/' ELSE 'trip/' END)||p.id||'.arw',
 CASE WHEN p.id=3 THEN 'other.arw' ELSE 'frame.arw' END,1,now(),p.id<>17 FROM photos p CROSS JOIN library_roots r WHERE r.name='photos';`)
	mustHTTP(t, err)
	filter := `{"version":1,"source":{"folder":{"root":"photos","path":"trip"}},"text":{"query":"frame","in":["file_name"]},"rating":{"op":"eq","value":3},"flag":["pick"],"color_label":["red"],"edited":true,"captured":{"from":"2026-01-02","to":"2026-01-02"},"camera":["camera"],"lens":["lens"],"iso":{"min":100,"max":400},"aperture":{"max":8},"shutter_seconds":{"max":0.02},"focal_mm":{"max":50},"orientation":["landscape"],"tag":["trip"],"location":{"on":["server"]}}`
	for _, paged := range []bool{false, true} {
		t.Run(fmt.Sprintf("paged=%t", paged), func(t *testing.T) {
			body := `{"filter":` + filter + `}`
			if paged {
				var got api.SearchPhotosResult
				f.json(t, "POST", "/photos/search", `{"limit":1,"filter":`+filter+`}`, 200, &got)
				if got.Total != 1 || !slices.Equal(got.PhotoIDs, []int64{1}) {
					t.Fatal(got)
				}
				return
			}
			response := f.request(t, "POST", "/photos/search", body)
			if response.Code != 200 {
				t.Fatal(response.Body)
			}
			var parts []api.PhotoSearchPart
			mustHTTP(t, client.ReadPhotoSearch(response.Body, func(part api.PhotoSearchPart) error { parts = append(parts, part); return nil }))
			want := []api.PhotoSearchPart{{PhotoIDs: []int64{1}, Total: 1}}
			if !reflect.DeepEqual(parts, want) {
				t.Fatal(parts)
			}
		})
	}
	var facets api.GetFilterValuesResult
	f.json(t, "POST", "/photos/facets", `{"field":"rating","filter":`+filter+`}`, 200, &facets)
	if !reflect.DeepEqual(facets.Values, []api.FilterValue{{Value: float64(1), Count: 1}, {Value: float64(3), Count: 1}}) {
		t.Fatal(facets)
	}
	// Demonstrate the fixture distinguishes removing each whole filter field.
	var fields map[string]json.RawMessage
	mustHTTP(t, json.Unmarshal([]byte(filter), &fields))
	for key := range fields {
		if key == "version" {
			continue
		}
		t.Run("drop_"+key, func(t *testing.T) {
			value := fields[key]
			delete(fields, key)
			defer func() { fields[key] = value }()
			raw, err := json.Marshal(fields)
			mustHTTP(t, err)
			var got api.SearchPhotosResult
			f.json(t, "POST", "/photos/search", `{"limit":20,"filter":`+string(raw)+`}`, 200, &got)
			if got.Total != 2 || !slices.Contains(got.PhotoIDs, int64(1)) {
				t.Fatal(got)
			}
		})
	}
}

func TestOrganizeSearchSort(t *testing.T) {
	f := organizeFixture(t)
	// Each column has a different ordering and one tied pair. Descending still
	// breaks the tie by ascending photo ID, rather than reversing the whole list.
	_, err := f.pool.Exec(t.Context(), `WITH fixture(id, captured, imported, edited, rating) AS (
  VALUES (1,1,1,1,0), (2,1,2,2,2), (3,3,1,3,0), (4,2,3,1,1)
 ) INSERT INTO photos(id,quick_key,captured_local,imported_at,edited_at,rating)
 SELECT id,decode(repeat('00',32),'hex'),make_date(2026,1,captured),
  make_date(2026,1,imported),make_date(2026,1,edited),rating FROM fixture;
 INSERT INTO photo_files(photo_id,root_id,rel_path,file_name,size,mtime)
 SELECT f.id,r.id,f.id||'/'||f.name,f.name,1,now()
 FROM (VALUES (1,'a.arw'),(2,'c.arw'),(3,'b.arw'),(4,'a.arw')) f(id,name)
 CROSS JOIN library_roots r WHERE r.name='photos';
 INSERT INTO collections(id,name,kind,next_position) VALUES (1,'Sort','manual',3);
 INSERT INTO collection_photos(collection_id,photo_id,position) VALUES (1,1,1),(1,2,0),(1,3,1),(1,4,2);`)
	mustHTTP(t, err)

	cases := []struct {
		field     api.SortField
		asc, desc [4]int64
	}{
		{api.SortCaptured, [4]int64{1, 2, 4, 3}, [4]int64{3, 4, 1, 2}},
		{api.SortImported, [4]int64{1, 3, 2, 4}, [4]int64{4, 2, 1, 3}},
		{api.SortEdited, [4]int64{1, 4, 2, 3}, [4]int64{3, 2, 1, 4}},
		{api.SortRating, [4]int64{1, 3, 4, 2}, [4]int64{2, 4, 1, 3}},
		{api.SortFileName, [4]int64{1, 4, 3, 2}, [4]int64{2, 3, 1, 4}},
		{api.SortCustom, [4]int64{2, 1, 3, 4}, [4]int64{4, 1, 3, 2}},
	}
	seen := make(map[[4]int64]string)
	for _, tc := range cases {
		for _, order := range []struct {
			desc bool
			ids  [4]int64
		}{{false, tc.asc}, {true, tc.desc}} {
			name := fmt.Sprintf("%s_desc=%t", tc.field, order.desc)
			if prior, exists := seen[order.ids]; exists {
				t.Fatalf("sort fixture cannot distinguish %s from %s: both expect %v", prior, name, order.ids)
			}
			seen[order.ids] = name
		}
	}

	const filter = `"filter":{"version":1,"source":{"collection_id":1}}`
	assertOrder := func(t *testing.T, sortJSON string, want [4]int64) {
		t.Helper()
		t.Run("paged", func(t *testing.T) {
			var got api.SearchPhotosResult
			f.json(t, "POST", "/photos/search", `{`+filter+sortJSON+`,"limit":4}`, 200, &got)
			if got.Total != len(want) || !slices.Equal(got.PhotoIDs, want[:]) {
				t.Fatalf("paged sort: got %v (total %d), want %v", got.PhotoIDs, got.Total, want)
			}
		})
		t.Run("streamed", func(t *testing.T) {
			response := f.request(t, "POST", "/photos/search", `{`+filter+sortJSON+`}`)
			if response.Code != 200 || response.Header().Get("Content-Type") != api.PhotoSearchStreamMediaType || !response.Flushed {
				t.Fatalf("expected streamed search, got HTTP %d, headers %v: %s", response.Code, response.Header(), response.Body)
			}
			var parts []api.PhotoSearchPart
			mustHTTP(t, client.ReadPhotoSearch(response.Body, func(part api.PhotoSearchPart) error { parts = append(parts, part); return nil }))
			expected := []api.PhotoSearchPart{{Offset: 0, Total: len(want), PhotoIDs: want[:]}}
			if !reflect.DeepEqual(parts, expected) {
				t.Fatalf("streamed sort: got %+v, want %+v", parts, expected)
			}
		})
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("%s_desc=false", tc.field), func(t *testing.T) { assertOrder(t, fmt.Sprintf(`,"sort":{"by":%q,"desc":false}`, tc.field), tc.asc) })
		t.Run(fmt.Sprintf("%s_desc=true", tc.field), func(t *testing.T) { assertOrder(t, fmt.Sprintf(`,"sort":{"by":%q,"desc":true}`, tc.field), tc.desc) })
	}
	t.Run("default", func(t *testing.T) { assertOrder(t, "", [4]int64{1, 2, 4, 3}) })
}

func TestOrganizeRouteValidationOnCatalog(t *testing.T) {
	f := organizeFixture(t)
	for _, tc := range []struct {
		method, path, body, source string
		status                     int
		code                       api.ErrorCode
	}{
		{"POST", "/photos/search", `{"filter":{"version":1},"sort":{"by":"custom"}}`, "web", 400, api.InvalidArgument},
		{"POST", "/photos/facets", `{"filter":{"version":1},"field":"unknown"}`, "web", 400, api.InvalidArgument},
		{"POST", "/photos/update", `{"client_id":"ui","rating":3}`, "web", 400, api.InvalidArgument},
		{"POST", "/photos/lens-profile", `{"client_id":"ui","client_name":"test","target":{"photo_ids":[1]},"profile_id":"missing"}`, "web", 404, api.NotFound},
		{"GET", "/tags", "", "system", 400, api.InvalidArgument},
		{"POST", "/tags/update", `{"client_id":"ui","tag_id":1,"action":"merge"}`, "web", 400, api.InvalidArgument},
		{"GET", "/collections", "", "mcp", 400, api.InvalidArgument},
		{"POST", "/collections/update", `{"client_id":"ui","collection_id":1,"action":"delete"}`, "web", 400, api.InvalidArgument},
		{"GET", "/operations?limit=501", "", "web", 400, api.InvalidArgument},
		{"POST", "/operations/1/undo", `{"client_id":"ui","id":2}`, "web", 400, api.InvalidArgument},
	} {
		t.Run(tc.path, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, "http://library.test/api/v1"+tc.path, strings.NewReader(tc.body))
			r.Header.Set(api.HTTPSourceHeader, tc.source)
			response := httptest.NewRecorder()
			f.handler.ServeHTTP(response, r)
			var got api.ErrorResponse
			mustHTTP(t, json.Unmarshal(response.Body.Bytes(), &got))
			if response.Code != tc.status || got.Error.Code != tc.code || got.Error.Message == "" {
				t.Fatal(response.Code, got)
			}
		})
	}
}

func TestOrganizePhotoTargetsAndQueuedUndo(t *testing.T) {
	f := organizeFixture(t)
	_, err := f.pool.Exec(t.Context(), `INSERT INTO photos(quick_key) SELECT decode(repeat('00',32),'hex') FROM generate_series(1,1003);
 INSERT INTO photo_files(photo_id,root_id,rel_path,file_name,size,mtime)
 SELECT p.id,r.id,(CASE WHEN p.id=1003 THEN 'Trips/' WHEN p.id=1002 THEN 'Trip/sub/' ELSE 'Trip/' END)||p.id||'.arw',p.id||'.arw',1,now() FROM photos p CROSS JOIN library_roots r;
 UPDATE photos SET flag='pick' WHERE id IN (1,1002,1003);
 INSERT INTO tags(name) VALUES ('old'); INSERT INTO photo_tags VALUES (1,1)`)
	mustHTTP(t, err)
	prefix := `{"client_id":"ui","client_name":"test",`
	for _, tc := range []struct {
		folder, extra string
		count         int
		ids           []int64
		offset        int
	}{
		{`{"root":"photos","path":"Trip"}`, `,"max_photos":1003`, 1001, []int64{1001}, 1000},
		{`{"root":"photos","path":"Trip","recursive":true}`, `,"max_photos":1003`, 1002, []int64{1001, 1002}, 1000},
		{`{"root":"photos","path":"Trip","recursive":true}`, `,"filter":{"version":1,"flag":["pick"]}`, 2, []int64{1, 1002}, 0},
	} {
		t.Run(fmt.Sprintf("preview-%d-%d", tc.count, tc.offset), func(t *testing.T) {
			var got api.TargetPreview
			f.json(t, "POST", fmt.Sprintf("/photos/update?offset=%d", tc.offset), prefix+`"target":{"folder":`+tc.folder+tc.extra+`},"dry_run":true,"rating":2,"add_tags":["preview"]}`, 200, &got)
			wantNames := []string{"1.arw", "1002.arw"}
			if tc.offset != 0 {
				wantNames = make([]string, 20)
				for i := range wantNames {
					wantNames[i] = fmt.Sprintf("%d.arw", i+1)
				}
			}
			if got.Count != tc.count || !slices.Equal(got.PhotoIDs, tc.ids) || !slices.Equal(got.FileNames, wantNames) {
				t.Fatal(got)
			}
		})
	}
	var unchanged bool
	mustHTTP(t, f.pool.QueryRow(t.Context(), `SELECT NOT EXISTS(SELECT 1 FROM photos WHERE revision<>0 OR rating<>0) AND NOT EXISTS(SELECT 1 FROM tags WHERE name='preview') AND NOT EXISTS(SELECT 1 FROM operations) AND NOT EXISTS(SELECT 1 FROM jobs)`).Scan(&unchanged))
	if !unchanged {
		t.Fatal("preview wrote catalog rows")
	}
	var mixed api.BatchResult
	f.json(t, "POST", "/photos/update", prefix+`"target":{"photo_ids":[9999,1]},"flag":"reject","color_label":"blue","add_tags":["new"],"remove_tags":["old"]}`, 200, &mixed)
	if mixed.Applied != 1 || mixed.Failed != 1 || mixed.Skipped != 0 || !slices.Equal(mixed.Items, []api.BatchItem{{PhotoID: 1, Status: "applied"}, {PhotoID: 9999, Status: "failed", Reason: "photo not found"}}) {
		t.Fatal(mixed)
	}
	var photo api.Photo
	f.json(t, "GET", "/photos/1", "", 200, &photo)
	if photo.Flag != api.FlagReject || photo.ColorLabel != api.ColorBlue || !slices.Equal(photo.Tags, []string{"new"}) || photo.Revision != 1 {
		t.Fatal(photo)
	}
	var ids []int64
	for id := int64(1); id <= 1001; id++ {
		ids = append(ids, id)
	}
	rating := 2
	for _, n := range []int{1000, 1001} {
		t.Run(fmt.Sprintf("limit-%d", n), func(t *testing.T) {
			req := api.UpdatePhotosRequest{TargetWriteRequest: api.TargetWriteRequest{WriteRequest: api.WriteRequest{ClientID: "ui", ClientName: "test"}, Target: api.Target{PhotoIDs: ids[:n]}}, Rating: &rating}
			raw, err := json.Marshal(req)
			mustHTTP(t, err)
			if n == 1001 {
				var got api.ErrorResponse
				f.json(t, "POST", "/photos/update", string(raw), 413, &got)
				if got.Error.Code != api.TooMany || !reflect.DeepEqual(got.Error.Details, map[string]any{"count": float64(n)}) {
					t.Fatal(got)
				}
				return
			}
			var got api.BatchResult
			f.json(t, "POST", "/photos/update", string(raw), 200, &got)
			if got.Applied != n || len(got.Items) != n || got.Failed != 0 || got.Skipped != 0 {
				t.Fatalf("counts: %d %d %d %d", got.Applied, got.Failed, got.Skipped, len(got.Items))
			}
			for i, v := range got.Items {
				if v != (api.BatchItem{PhotoID: ids[i], Status: "applied"}) {
					t.Fatal(v)
				}
			}
		})
	}
	var queued api.QueuedBatch
	f.json(t, "POST", "/photos/update", prefix+`"target":{"folder":{"root":"photos","path":"Trip","recursive":true},"max_photos":1002},"rating":5}`, 200, &queued)
	if queued.Count != 1002 || queued.OperationID <= 0 || queued.JobID <= 0 {
		t.Fatal(queued)
	}
	ctx, stop := context.WithTimeout(t.Context(), 8*time.Second)
	worker := make(chan error, 1)
	go func() { worker <- f.app.WorkTargetBatches(ctx, jobs.NewQueue(f.pool), time.Second) }()
	defer func() { stop(); mustHTTP(t, <-worker) }()
	jobPath := fmt.Sprintf("/jobs/%d", queued.JobID)
	for {
		var got api.Job
		f.json(t, "GET", jobPath, "", 200, &got)
		if got.State == api.JobSucceeded {
			break
		}
		if got.State == api.JobFailed || ctx.Err() != nil {
			t.Fatalf("job did not finish: %s %v", got.State, got.Error)
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, offset := range []int{0, 500, 1000} {
		var got api.Job
		f.json(t, "GET", fmt.Sprintf("%s?offset=%d", jobPath, offset), "", 200, &got)
		var batch api.BatchResult
		mustHTTP(t, json.Unmarshal(got.Result, &batch))
		if got.Progress != 1 || got.State != api.JobSucceeded || batch.OperationID != queued.OperationID || batch.Applied != 1002 || batch.Failed != 0 || batch.Skipped != 0 || len(batch.Items) != min(500, 1002-offset) {
			t.Fatalf("page %d job %s counts %d/%d/%d items %d", offset, got.State, batch.Applied, batch.Skipped, batch.Failed, len(batch.Items))
		}
		for i, v := range batch.Items {
			if v != (api.BatchItem{PhotoID: int64(offset + i + 1), Status: "applied"}) {
				t.Fatal(v)
			}
		}
	}
	var undo api.BatchResult
	f.json(t, "POST", fmt.Sprintf("/operations/%d/undo", queued.OperationID), prefix+`"redo":false}`, 200, &undo)
	if undo.Applied != 1002 || undo.OperationID != queued.OperationID || len(undo.Items) != 1002 {
		t.Fatalf("undo: %d %d", undo.Applied, len(undo.Items))
	}
	var count int
	mustHTTP(t, f.pool.QueryRow(t.Context(), `SELECT count(*) FROM photos WHERE (id<=1000 AND rating=2) OR (id>1000 AND rating=0)`).Scan(&count))
	if count != 1003 {
		t.Fatal(count)
	}
}

func TestOrganizeLensSmartAndTagDryRuns(t *testing.T) {
	f := organizeFixture(t)
	mustHTTP(t, os.Mkdir(filepath.Join(f.equipmentDir, "lenses"), 0700))
	for id, name := range map[string]string{"auto": "Example 35mm", "manual": "Example 50mm"} {
		mustHTTP(t, os.WriteFile(filepath.Join(f.equipmentDir, "lenses", id+".toml"), []byte(fmt.Sprintf("id=%q\nversion=1\nenabled=true\n[match]\nlens_name=%q\n", id, name)), 0600))
	}
	_, err := f.app.ReloadEquipment(t.Context(), api.ReloadEquipmentRequest{ClientName: "test"})
	mustHTTP(t, err)
	_, err = f.pool.Exec(t.Context(), `INSERT INTO photos(quick_key,lens_name,lens_profile_id) VALUES (decode(repeat('00',32),'hex'),'Example 35mm','auto'); INSERT INTO tags(name) VALUES('a'),('b'); INSERT INTO photo_tags VALUES(1,1)`)
	mustHTTP(t, err)
	for i, tc := range []struct{ body, override, effective string }{{`"manual"`, "manual", "manual"}, {`null`, "", "auto"}} {
		t.Run(tc.effective, func(t *testing.T) {
			var batch api.BatchResult
			f.json(t, "POST", "/photos/lens-profile", `{"client_id":"ui","client_name":"test","target":{"photo_ids":[1]},"profile_id":`+tc.body+`}`, 200, &batch)
			if batch.Applied != 1 || !slices.Equal(batch.Items, []api.BatchItem{{PhotoID: 1, Status: "applied"}}) {
				t.Fatal(batch)
			}
			var got api.Photo
			f.json(t, "GET", "/photos/1", "", 200, &got)
			if got.LensProfileID != tc.effective || got.LensProfileOverride != tc.override || got.Revision != int64(i+1) {
				t.Fatal(got)
			}
		})
	}
	var saved api.UpdateCollectionResult
	f.json(t, "POST", "/collections/update", `{"client_id":"ui","client_name":"test","action":"create","name":"Live","kind":"smart","filter":{"version":1,"rating":{"op":"gte","value":3}}}`, 200, &saved)
	if saved.Collection == nil || saved.Collection.Filter == nil || saved.Collection.Filter.Rating.Value != 3 {
		t.Fatal(saved)
	}
	for _, rating := range []int{0, 4} {
		var batch api.BatchResult
		f.json(t, "POST", "/photos/update", fmt.Sprintf(`{"client_id":"ui","client_name":"test","target":{"photo_ids":[1]},"rating":%d}`, rating), 200, &batch)
		if batch.Applied != min(rating, 1) {
			t.Fatal(batch)
		}
		var got api.SearchPhotosResult
		f.json(t, "POST", "/photos/search", fmt.Sprintf(`{"filter":{"version":1,"source":{"collection_id":%d}},"limit":10}`, saved.Collection.ID), 200, &got)
		var want []int64
		if rating == 4 {
			want = []int64{1}
		}
		if got.Total != len(want) || !slices.Equal(got.PhotoIDs, want) {
			t.Fatal(got)
		}
	}
	for _, action := range []string{`"action":"rename","name":"changed"`, `"action":"merge","destination_id":2`, `"action":"delete"`} {
		var got api.UpdateTagResult
		f.json(t, "POST", "/tags/update", `{"client_id":"ui","client_name":"test","tag_id":1,"dry_run":true,`+action+`}`, 200, &got)
		if got.Count != 1 {
			t.Fatal(got)
		}
		var tags api.ListTagsResult
		f.json(t, "GET", "/tags", "", 200, &tags)
		if !slices.Equal(tags.Tags, []api.Tag{{ID: 1, Name: "a", Count: 1}, {ID: 2, Name: "b"}}) {
			t.Fatal(tags)
		}
	}
}

func TestOrganizeConcurrentReplayContinuationAndOverlap(t *testing.T) {
	f := organizeFixture(t)
	_, err := f.pool.Exec(t.Context(), `INSERT INTO photos(quick_key) SELECT decode(repeat('00',32),'hex') FROM generate_series(1,2)`)
	mustHTTP(t, err)
	body := `{"client_id":"one","client_name":"one","change_id":"cafe0000-0000-0000-0000-000000000001","target":{"photo_ids":[1]},"rating":3}`
	start := make(chan struct{})
	var wg sync.WaitGroup
	var responses [2]*httptest.ResponseRecorder
	for i := range responses {
		wg.Go(func() { <-start; responses[i] = f.request(t, "POST", "/photos/update", body) })
	}
	close(start)
	wg.Wait()
	var original api.BatchResult
	for _, r := range responses {
		if r.Code != 200 || r.Body.String() != responses[0].Body.String() {
			t.Fatal(r.Code, r.Body)
		}
		mustHTTP(t, json.Unmarshal(r.Body.Bytes(), &original))
	}
	if original.Applied != 1 || !slices.Equal(original.Items, []api.BatchItem{{PhotoID: 1, Status: "applied"}}) {
		t.Fatal(original)
	}
	var next api.BatchResult
	f.json(t, "POST", "/photos/update", fmt.Sprintf(`{"client_id":"one","client_name":"one","operation_id":%d,"target":{"photo_ids":[2]},"rating":3}`, original.OperationID), 200, &next)
	if next.OperationID != original.OperationID || next.Applied != 1 || !slices.Equal(next.Items, []api.BatchItem{{PhotoID: 2, Status: "applied"}}) {
		t.Fatal(next)
	}
	var other api.BatchResult
	f.json(t, "POST", "/photos/update", `{"client_id":"two","client_name":"two","target":{"photo_ids":[1]},"rating":4}`, 200, &other)
	if other.Applied != 1 || other.OperationID == original.OperationID {
		t.Fatal(other)
	}
	var undone api.BatchResult
	f.json(t, "POST", fmt.Sprintf("/operations/%d/undo", original.OperationID), `{"client_id":"one","client_name":"one"}`, 200, &undone)
	want := []api.BatchItem{{PhotoID: 1, Status: "skipped", Reason: "changed elsewhere: rating"}, {PhotoID: 2, Status: "applied"}}
	if undone.OperationID != original.OperationID || undone.Applied != 1 || undone.Skipped != 1 || undone.Failed != 0 || !slices.Equal(undone.Items, want) {
		t.Fatal(undone)
	}
	for i, rating := range []int{4, 0} {
		var p api.Photo
		f.json(t, "GET", fmt.Sprintf("/photos/%d", i+1), "", 200, &p)
		if p.Rating != rating || p.Revision != 2 {
			t.Fatal(p)
		}
	}
}

func TestClientRetryAfterCommittedLostReply(t *testing.T) {
	f := newLibraryHTTPFixture(t)
	_, err := f.pool.Exec(t.Context(), `INSERT INTO photos(quick_key) VALUES(decode(repeat('00',32),'hex'));
  INSERT INTO photo_files(photo_id,root_id,rel_path,file_name,size,mtime)
  SELECT p.id,r.id,'retry.arw','retry.arw',1,now() FROM photos p CROSS JOIN library_roots r WHERE r.name='photos'`)
	mustHTTP(t, err)
	var handler *Server
	var attempts atomic.Int32
	var committedCode atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/photos/update" {
			if attempts.Add(1) == 1 {
				// Commit the write against the real server and database, then drop only the first reply.
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, r)
				committedCode.Store(int32(rec.Code))
				panic(http.ErrAbortHandler)
			}
		}
		handler.ServeHTTP(w, r)
	}))
	defer ts.Close()
	handler = NewServer("", []string{ts.Listener.Addr().String()}, nil, func(m *http.ServeMux) {
		RegisterLibrary(m, f.app)
		RegisterOrganize(m, f.app)
	})

	c, err := client.New(ts.URL, "Retry test", "desktop", nil)
	mustHTTP(t, err)
	before, err := c.GetPhoto(t.Context(), api.GetPhotoRequest{PhotoID: 1})
	mustHTTP(t, err)
	res, err := c.UpdatePhotos(t.Context(), api.UpdatePhotosRequest{
		TargetWriteRequest: api.TargetWriteRequest{Target: api.Target{PhotoIDs: []int64{1}}},
		Rating:             new(4),
		Flag:               new(api.FlagPick),
		ColorLabel:         new(api.ColorGreen),
	}, 0)
	mustHTTP(t, err)
	if attempts.Load() != 2 {
		t.Fatalf("attempts = %d, want 2", attempts.Load())
	}
	if committedCode.Load() != http.StatusOK {
		t.Fatalf("first committed status = %d, want 200", committedCode.Load())
	}
	if res.Batch == nil || res.Batch.Applied != 1 || res.Batch.Skipped != 0 || res.Batch.Failed != 0 || res.Batch.OperationID <= 0 {
		t.Fatalf("batch result = %+v", res.Batch)
	}
	photo, err := c.GetPhoto(t.Context(), api.GetPhotoRequest{PhotoID: 1})
	mustHTTP(t, err)
	if photo.Rating != 4 || photo.Flag != api.FlagPick || photo.ColorLabel != api.ColorGreen || photo.Revision != before.Revision+1 {
		t.Fatalf("photo = %+v (before revision %d), want rating=4 flag=pick color_label=green revision=%d", photo, before.Revision, before.Revision+1)
	}
	ops, err := c.ListOperations(t.Context(), 0, 20)
	mustHTTP(t, err)
	if len(ops.Operations) != 1 || ops.Operations[0].ID != res.Batch.OperationID {
		t.Fatalf("operations = %+v, want single operation %d", ops.Operations, res.Batch.OperationID)
	}
	var opCount int
	mustHTTP(t, f.pool.QueryRow(t.Context(), `SELECT count(*) FROM operations`).Scan(&opCount))
	if opCount != 1 {
		t.Fatalf("database operation count = %d, want 1", opCount)
	}
}
