package mcpserver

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
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/app"
	"github.com/sinkerine/yeuta/internal/catalog"
	"github.com/sinkerine/yeuta/internal/equipment"
	"github.com/sinkerine/yeuta/internal/jobs"
	"github.com/sinkerine/yeuta/tests/testdb"
)

type limitsFixture struct {
	pool    *pgxpool.Pool
	client  *mcp.ClientSession
	library *app.Library
	dir     string
}

func newLimitsFixture(t *testing.T) limitsFixture {
	t.Helper()
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, testdb.Open(t))
	requireNoError(t, err)
	t.Cleanup(pool.Close)
	requireNoError(t, catalog.Migrate(ctx, pool))
	dir := t.TempDir()
	files, err := catalog.NewServerFiles(ctx, pool)
	requireNoError(t, err)
	requireNoError(t, files.SyncRoots(ctx, []catalog.RootConfig{{Name: "photos", Path: dir}}))
	profiles, err := equipment.Reload(t.TempDir(), nil)
	requireNoError(t, err)
	library := app.NewLibrary(pool, map[string]string{"photos": dir}, dir, dir, equipment.NewActiveProfiles(profiles), nil, nil)
	mux := http.NewServeMux()
	Register(mux, library, nil, nil)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	session, err := mcp.NewClient(&mcp.Implementation{Name: "limits", Version: "1"}, nil).Connect(ctx, &mcp.StreamableClientTransport{Endpoint: server.URL + "/mcp"}, nil)
	requireNoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return limitsFixture{pool: pool, client: session, library: library, dir: dir}
}

func requireNoError(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (f limitsFixture) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	_, err := f.pool.Exec(t.Context(), sql, args...)
	requireNoError(t, err)
}

func (f limitsFixture) call(t *testing.T, tool string, args any, want any, isError bool) {
	t.Helper()
	result, err := f.client.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
	requireNoError(t, err)
	if result.IsError != isError {
		t.Fatalf("%s: IsError=%v: %s", tool, result.IsError, wireJSON(t, result.StructuredContent))
	}
	var got any
	requireNoError(t, json.Unmarshal([]byte(wireJSON(t, result.StructuredContent)), &got))
	if text, ok := want.(*api.Job); ok {
		requireNoError(t, json.Unmarshal([]byte(wireJSON(t, got)), text))
		return
	}
	var expected any
	requireNoError(t, json.Unmarshal([]byte(wireJSON(t, want)), &expected))
	if !reflect.DeepEqual(got, expected) {
		t.Fatalf("%s: got %s, want %s", tool, wireJSON(t, got), wireJSON(t, expected))
	}
}

func photoWriteArgs(target api.Target) map[string]any {
	return map[string]any{"client_name": "limits", "target": target}
}

func TestTargetFolderScopeAndPreview(t *testing.T) {
	for _, tool := range []string{"update_photos", "set_lens_profile", "update_collection"} {
		t.Run(tool, func(t *testing.T) {
			f := newLimitsFixture(t)
			f.exec(t, `INSERT INTO photos(quick_key,rating,lens_profile_override) SELECT decode(repeat('01',32),'hex'),g,'old' FROM generate_series(1,4) g;
 INSERT INTO photo_files(photo_id,root_id,rel_path,file_name,size,mtime) VALUES
 (1,1,'trip/one.arw','one.arw',1,now()),(2,1,'trip/sub/two.arw','two.arw',2,now()),
 (3,1,'trips/three.arw','three.arw',3,now()),(4,1,'other/four.arw','four.arw',4,now());
 INSERT INTO collections(name,kind) VALUES ('Target','manual')`)
			assertState := func(wantIDs []int64, wantOps int) {
				t.Helper()
				query := map[string]string{"update_photos": `SELECT id FROM photos WHERE rating=5 ORDER BY id`, "set_lens_profile": `SELECT id FROM photos WHERE lens_profile_override IS NULL ORDER BY id`, "update_collection": `SELECT photo_id FROM collection_photos WHERE collection_id=1 ORDER BY photo_id`}[tool]
				var ids []int64
				requireNoError(t, f.pool.QueryRow(t.Context(), `SELECT ARRAY(`+query+`)`).Scan(&ids))
				if !slices.Equal(ids, wantIDs) {
					t.Fatalf("%s changed %v, want %v", tool, ids, wantIDs)
				}
				var operations, jobs, changes int
				requireNoError(t, f.pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM operations),(SELECT count(*) FROM jobs),(SELECT count(*) FROM applied_changes)`).Scan(&operations, &jobs, &changes))
				if operations != wantOps || jobs != 0 || changes != 0 {
					t.Fatalf("operations=%d jobs=%d changes=%d", operations, jobs, changes)
				}
			}
			for _, recursive := range []bool{false, true} {
				req := photoWriteArgs(api.Target{Folder: &api.FolderRef{Root: "photos", Path: "trip", Recursive: recursive}})
				switch tool {
				case "update_photos":
					req["rating"] = 5
				case "set_lens_profile":
					req["profile_id"] = nil
				case "update_collection":
					req["action"], req["collection_id"], req["base_revision"] = "add", 1, 0
					if recursive {
						req["base_revision"] = 1
					}
				}
				start := []int64{}
				prior := 0
				wantIDs, wantNames := []int64{1}, []string{"one.arw"}
				result := api.BatchResult{OperationID: 1, Applied: 1, Items: []api.BatchItem{{PhotoID: 1, Status: "applied"}}}
				if recursive {
					prior = 1
					start = []int64{1}
					wantIDs, wantNames = []int64{1, 2}, []string{"one.arw", "two.arw"}
					result.OperationID = 2
					result.Skipped = 1
					result.Items = []api.BatchItem{{PhotoID: 1, Status: "skipped", Reason: "no change"}, {PhotoID: 2, Status: "applied"}}
				}
				req["dry_run"] = true
				f.call(t, tool, req, api.TargetPreview{Count: len(wantIDs), PhotoIDs: wantIDs, FileNames: wantNames}, false)
				assertState(start, prior)
				delete(req, "dry_run")
				f.call(t, tool, req, result, false)
				assertState(wantIDs, prior+1)
			}
		})
	}
}

func TestTargetLimitsAndJobPages(t *testing.T) {
	f := newLimitsFixture(t)
	f.exec(t, `INSERT INTO photos(quick_key,rating) SELECT decode(repeat('01',32),'hex'),CASE WHEN g=9 THEN 4 ELSE 0 END FROM generate_series(1,1001) g;
 INSERT INTO photo_files(photo_id,root_id,rel_path,file_name,size,mtime) SELECT id,1,'large/'||id||'.arw',id||'.arw',id,now() FROM photos`)
	ids := make([]int64, 1001)
	for i := range ids {
		ids[i] = int64(i + 1)
	}
	args := photoWriteArgs(api.Target{PhotoIDs: ids})
	args["rating"] = 4
	tooMany := api.ErrorResponse{Error: api.Error{Code: api.TooMany, Message: "target exceeds the limit of 1000 photos", Details: map[string]int{"count": 1001}}}
	f.call(t, "update_photos", args, tooMany, true)
	args["target"] = api.Target{Folder: &api.FolderRef{Root: "photos", Path: "large"}}
	f.call(t, "update_photos", args, tooMany, true)
	args["target"] = api.Target{Folder: &api.FolderRef{Root: "photos", Path: "large"}, MaxPhotos: new(17)}
	smaller := api.ErrorResponse{Error: api.Error{Code: api.TooMany, Message: "target exceeds the limit of 17 photos", Details: map[string]int{"count": 1001}}}
	f.call(t, "update_photos", args, smaller, true)
	for _, bound := range []struct {
		limit int
		rule  string
	}{{api.MinFolderTargetPhotos - 1, "minimum"}, {api.MaxFolderTargetPhotos + 1, "maximum"}} {
		args["target"] = api.Target{Folder: &api.FolderRef{Root: "photos", Path: "large"}, MaxPhotos: &bound.limit}
		f.call(t, "update_photos", args, api.ErrorResponse{Error: api.Error{Code: api.InvalidArgument, Message: "/properties/target/properties/max_photos: violates schema rule " + bound.rule}}, true)
	}
	var ops int
	requireNoError(t, f.pool.QueryRow(t.Context(), `SELECT count(*) FROM operations`).Scan(&ops))
	if ops != 0 {
		t.Fatal(ops)
	}
	args["target"] = api.Target{PhotoIDs: ids[:api.MaxExplicitTargetPhotos]}
	args["rating"] = 3
	batch := api.BatchResult{OperationID: 1, Applied: 1000}
	for _, id := range ids[:api.MaxExplicitTargetPhotos] {
		batch.Items = append(batch.Items, api.BatchItem{PhotoID: id, Status: "applied"})
	}
	f.call(t, "update_photos", args, batch, false)
	f.exec(t, `UPDATE photos SET rating=4 WHERE id=9`)
	args["rating"] = 4
	mixed := append(slices.Clone(ids[:999]), int64(2002))
	args["target"] = api.Target{PhotoIDs: mixed}
	want := api.BatchResult{OperationID: 2, Applied: 998, Skipped: 1, Failed: 1}
	for _, id := range mixed {
		item := api.BatchItem{PhotoID: id, Status: "applied"}
		if id == 9 {
			item.Status, item.Reason = "skipped", "no change"
		}
		if id == 2002 {
			item.Status, item.Reason = "failed", "photo not found"
		}
		want.Items = append(want.Items, item)
	}
	f.call(t, "update_photos", args, want, false)
	limit := 1001
	args["target"] = api.Target{Folder: &api.FolderRef{Root: "photos", Path: "large"}, MaxPhotos: &limit}
	args["rating"] = 5
	f.call(t, "update_photos", args, api.QueuedBatch{JobID: 1, OperationID: 3, Count: 1001}, false)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	done := make(chan error, 1)
	go func() { done <- f.library.WorkTargetBatches(ctx, jobs.NewQueue(f.pool), 3*time.Second) }()
	defer func() { cancel(); requireNoError(t, <-done) }()
	for {
		var state string
		requireNoError(t, f.pool.QueryRow(ctx, `SELECT state FROM jobs WHERE id=1`).Scan(&state))
		if state == "succeeded" {
			break
		}
		if state == "failed" {
			t.Fatal("target job failed")
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
	for _, offset := range []int{0, 500, 1000} {
		var job api.Job
		f.call(t, "get_job", api.GetJobRequest{JobID: 1, Offset: offset}, &job, false)
		var batch api.BatchResult
		requireNoError(t, json.Unmarshal(job.Result, &batch))
		expected := api.BatchResult{OperationID: 3, Applied: 1001}
		for _, id := range ids[offset:min(1001, offset+api.JobResultPageSize)] {
			expected.Items = append(expected.Items, api.BatchItem{PhotoID: id, Status: "applied"})
		}
		if job.State != api.JobSucceeded || !reflect.DeepEqual(batch, expected) {
			t.Fatalf("page %d: %+v", offset, batch)
		}
	}
	var rated int
	requireNoError(t, f.pool.QueryRow(ctx, `SELECT count(*) FROM photos WHERE rating=5`).Scan(&rated))
	if rated != 1001 {
		t.Fatal(rated)
	}
}

func TestTargetRejectsEscapingPaths(t *testing.T) {
	f := newLimitsFixture(t)
	outside := t.TempDir()
	requireNoError(t, os.Symlink(outside, filepath.Join(f.dir, "outside")))
	f.exec(t, `INSERT INTO photos(quick_key) VALUES (decode(repeat('01',32),'hex'));
 INSERT INTO photo_files(photo_id,root_id,rel_path,file_name,size,mtime) VALUES (1,1,'outside/file.arw','file.arw',1,now())`)
	for _, path := range []string{outside, "../outside", "trip/../outside", "outside"} {
		t.Run(fmt.Sprintf("path %d", len(path)), func(t *testing.T) {
			call, err := f.client.CallTool(t.Context(), &mcp.CallToolParams{Name: "update_photos", Arguments: map[string]any{"client_name": "limits", "target": api.Target{Folder: &api.FolderRef{Root: "photos", Path: path}}, "rating": 5}})
			requireNoError(t, err)
			if !call.IsError {
				t.Fatalf("accepted escaping target: %s", wireJSON(t, call.StructuredContent))
			}
		})
	}
	var rating, operations int
	requireNoError(t, f.pool.QueryRow(t.Context(), `SELECT rating,(SELECT count(*) FROM operations) FROM photos WHERE id=1`).Scan(&rating, &operations))
	if rating != 0 || operations != 0 {
		t.Fatalf("rating=%d operations=%d", rating, operations)
	}
}
