//go:build ingestbench

package bench

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/client"
	"github.com/sinkerine/yeuta/internal/catalog"
	"github.com/sinkerine/yeuta/tests/fixtures"
	"github.com/sinkerine/yeuta/tests/testdb"
)

func catalogBenchmark(t *testing.T, heavy bool) (string, *http.Client, EnvironmentInfo) {
	t.Helper()
	scratch, binary := os.Getenv("YEUTA_SCRATCH"), os.Getenv("YEUTA_BENCH_SERVER")
	if !filepath.IsAbs(scratch) || !filepath.IsAbs(binary) {
		t.Fatal("run nix develop -c just bench")
	}
	run := t.TempDir()
	if filepath.Dir(filepath.Dir(run)) != scratch {
		t.Fatal("benchmark must run in YEUTA_SCRATCH")
	}
	dir := func(name string) string {
		path := filepath.Join(run, name)
		benchMust(t, os.Mkdir(path, 0700))
		return path
	}
	dsn := testdb.Open(t)
	pool, err := pgxpool.New(t.Context(), dsn)
	benchMust(t, err)
	defer pool.Close()
	benchMust(t, catalog.Migrate(t.Context(), pool))
	benchMust(t, fixtures.LoadCatalog(t.Context(), pool, 83))
	// Generated originals are observations from a desktop; the real daemon must
	// not mark them unavailable while scanning its own empty upload root.
	_, err = pool.Exec(t.Context(), `WITH desktop AS (INSERT INTO computers(name,kind) VALUES('fixture-desktop','desktop') RETURNING id)
 UPDATE library_roots SET computer_id=(SELECT id FROM desktop) WHERE name='generated'`)
	benchMust(t, err)
	if heavy {
		_, err = pool.Exec(t.Context(), `UPDATE photo_files SET rel_path='archive/region/'||rel_path;
   INSERT INTO computers(name,kind) VALUES ('fixture-travel','desktop'),('fixture-backup','desktop');
   INSERT INTO library_roots(computer_id,name,path) SELECT id,name,'/generated' FROM computers WHERE name IN ('fixture-travel','fixture-backup');
   INSERT INTO photo_files(photo_id,root_id,rel_path,file_name,size,mtime,available)
    SELECT f.photo_id,r.id,'copies/'||f.rel_path,f.file_name,f.size,f.mtime,true FROM photo_files f CROSS JOIN library_roots r
    WHERE (r.name='fixture-travel' AND f.photo_id%3=0) OR (r.name='fixture-backup' AND f.photo_id%4=0);
   INSERT INTO tags(name) SELECT 'theme-'||i FROM generate_series(1,64) i;
   INSERT INTO photo_tags(photo_id,tag_id) SELECT p.id,5+(p.id+k)%64 FROM photos p CROSS JOIN generate_series(1,8) k;
   INSERT INTO collections(name,kind,filter) VALUES ('Saved picks','smart','{"version":1,"rating":{"op":"gte","value":2},"tag":["theme-1","coast"]}')`)
		benchMust(t, err)
	}
	_, err = pool.Exec(t.Context(), `ANALYZE`)
	benchMust(t, err)
	address, log := startBenchmarkServer(t, run, binary, dsn, dir("equipment"), dir("cache"), dir("data"), "incoming", dir("originals"))
	c := &http.Client{Timeout: 10 * time.Second}
	t.Cleanup(c.CloseIdleConnections)
	base := "http://" + address + "/api/v1"
	for ready := time.Now().Add(15 * time.Second); ; {
		response, err := c.Get(base + "/tags")
		if err == nil {
			_ = response.Body.Close()
			if response.StatusCode == 200 {
				break
			}
		}
		if time.Now().After(ready) {
			t.Fatalf("benchmark server not ready: %v (%s)", err, log)
		}
		time.Sleep(50 * time.Millisecond)
	}
	return base, c, Environment(run)
}

func benchMust(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func postBenchmark(ctx context.Context, c *http.Client, url string, body any) (*http.Response, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return c.Do(req)
}

type catalogQuery struct {
	name   string
	filter api.Filter
	sort   *api.Sort
	facet  string
}

func TestCatalogSC002(t *testing.T) {
	t.Run("ordinary", func(t *testing.T) { benchmarkCatalogSearch(t, false) })
	t.Run("heavy", func(t *testing.T) { benchmarkCatalogSearch(t, true) })
}

func benchmarkCatalogSearch(t *testing.T, heavy bool) {
	base, c, env := catalogBenchmark(t, heavy)
	text := func(q string) *api.TextFilter { return &api.TextFilter{Query: q} }
	filename := api.Sort{By: api.SortFileName}
	cases := []catalogQuery{
		{name: "all by filename", sort: &filename},
		{name: "broad text", filter: api.Filter{Text: text("frame example")}},
		{name: "short text", filter: api.Filter{Text: text("a")}},
		{name: "filename prefix", filter: api.Filter{Text: text("frame-00004")}},
		{name: "folder", filter: api.Filter{Source: &api.FilterSource{Folder: &api.FolderRef{Root: "generated", Path: "folder-07"}}}},
		{name: "tag", filter: api.Filter{Tag: []string{"coast"}}},
		{name: "flag and rating", filter: api.Filter{Flag: []api.Flag{api.FlagPick}, Rating: &api.RatingFilter{Op: api.RatingGTE, Value: 3}}},
		{name: "capture facet", facet: "captured"},
		{name: "location facet", facet: "location"},
		{name: "tag facet with rating", facet: "tag", filter: api.Filter{Rating: &api.RatingFilter{Op: api.RatingGTE, Value: 3}}},
	}
	label := "SC-002-ordinary"
	if heavy {
		label = "SC-002-heavy"
		smart := int64(1)
		cases = []catalogQuery{
			{name: "broad recursive text", filter: api.Filter{Text: text("frame example"), Source: &api.FilterSource{Folder: &api.FolderRef{Root: "generated", Path: "archive/region", Recursive: true}}}},
			{name: "smart and active filter", filter: api.Filter{Source: &api.FilterSource{CollectionID: &smart}, Flag: []api.Flag{api.FlagPick}}},
			{name: "filename sort with location exclusion", sort: &filename, filter: api.Filter{Location: &api.LocationFilter{NotOn: []string{"fixture-travel"}}}},
			{name: "heavy tag facet", facet: "tag", filter: api.Filter{Location: &api.LocationFilter{NotOn: []string{"fixture-travel"}}}},
			{name: "heavy location facet", facet: "location", filter: api.Filter{Tag: []string{"theme-1", "theme-2", "theme-3"}}},
		}
	}
	var first, complete, searchFirst, searchComplete []time.Duration
	type sample struct {
		Name       string  `json:"case"`
		FirstMS    float64 `json:"first_part_ms"`
		CompleteMS float64 `json:"complete_ms"`
	}
	var samples []sample
	random := rand.New(rand.NewPCG(188, 4))
	for range 12 {
		for _, i := range random.Perm(len(cases)) {
			q := cases[i]
			q.filter.Version = api.FilterVersion
			start := time.Now()
			var firstPart time.Duration
			if q.facet != "" {
				resp, err := postBenchmark(t.Context(), c, base+"/photos/facets", api.GetFilterValuesRequest{Filter: q.filter, Field: q.facet})
				benchMust(t, err)
				var result api.GetFilterValuesResult
				decodeBenchmark(t, resp, &result)
				if len(result.Values) == 0 {
					t.Fatalf("empty facet %s", q.facet)
				}
				firstPart = time.Since(start)
			} else {
				resp, err := postBenchmark(t.Context(), c, base+"/photos/search", api.SearchPhotosRequest{Filter: q.filter, Sort: q.sort})
				benchMust(t, err)
				if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != api.PhotoSearchStreamMediaType {
					_ = resp.Body.Close()
					t.Fatalf("search %s: %s", q.name, resp.Status)
				}
				seen := make(map[int64]bool)
				err = client.ReadPhotoSearch(resp.Body, func(part api.PhotoSearchPart) error {
					if part.Offset == 0 {
						firstPart = time.Since(start)
					}
					for _, id := range part.PhotoIDs {
						if id < 1 || id > fixtures.CatalogPhotoCount || seen[id] {
							return fmt.Errorf("invalid or repeated photo ID %d", id)
						}
						seen[id] = true
					}
					return nil
				})
				_ = resp.Body.Close()
				benchMust(t, err)
				if len(seen) == 0 || q.name == "all by filename" && len(seen) != fixtures.CatalogPhotoCount {
					t.Fatalf("search %s returned %d IDs", q.name, len(seen))
				}
			}
			full := time.Since(start)
			first = append(first, firstPart)
			complete = append(complete, full)
			samples = append(samples, sample{q.name, ms(firstPart), ms(full)})
			if q.facet == "" {
				searchFirst = append(searchFirst, firstPart)
				searchComplete = append(searchComplete, full)
			}
		}
	}
	reportSeries(t, label, env, 500*time.Millisecond, map[string][]time.Duration{"first_part_or_facet": first, "complete": complete, "search_first_part": searchFirst, "search_complete": searchComplete}, samples)
}

func TestCatalogSC013(t *testing.T) {
	base, c, env := catalogBenchmark(t, false)
	var collections api.UpdateCollectionResult
	w := api.WriteRequest{ClientID: "benchmark", ClientName: "Benchmark"}
	resp, err := postBenchmark(t.Context(), c, base+"/collections/update", api.UpdateCollectionRequest{WriteRequest: w, Action: "create", Name: "Drop target", Kind: "manual"})
	benchMust(t, err)
	decodeBenchmark(t, resp, &collections)
	if collections.Collection == nil {
		t.Fatal("collection create did not return collection")
	}
	// Seed these photos to a known rating before measuring, so every timed rating
	// action must actually change all 1,000 photos.
	var series = map[string][]time.Duration{}
	for i := 0; i < 30; i++ {
		ids := make([]int64, 1000)
		startID := i * 1000
		for j := range ids {
			ids[j] = int64(startID + j + 1)
		}
		target := api.Target{PhotoIDs: ids}
		rev := int64(i * 5)
		rating := 4
		// Seed every group before the timed run; each group is distinct for tagging
		// and collection adds, so no timed request is a no-op.
		if i >= 0 {
			zero := 0
			response, err := postBenchmark(t.Context(), c, base+"/photos/update", api.UpdatePhotosRequest{TargetWriteRequest: api.TargetWriteRequest{WriteRequest: w, Target: target}, Rating: &zero})
			benchMust(t, err)
			var seeded api.BatchResult
			decodeBenchmark(t, response, &seeded)
			if seeded.Failed != 0 || seeded.Applied+seeded.Skipped != len(ids) {
				t.Fatal("rating seed failed")
			}
		}
		actions := []struct {
			name, path string
			request    any
		}{
			{"rating", "/photos/update", api.UpdatePhotosRequest{TargetWriteRequest: api.TargetWriteRequest{WriteRequest: w, Target: target}, Rating: &rating}},
			{"tagging", "/photos/update", api.UpdatePhotosRequest{TargetWriteRequest: api.TargetWriteRequest{WriteRequest: w, Target: target}, AddTags: []string{"bench"}}},
			{"collection drop", "/collections/update", api.UpdateCollectionRequest{WriteRequest: w, Action: "add", CollectionID: &collections.Collection.ID, BaseRevision: &rev, Target: &target}},
		}
		for _, a := range actions {
			start := time.Now()
			response, err := postBenchmark(t.Context(), c, base+a.path, a.request)
			benchMust(t, err)
			var result api.BatchResult
			decodeBenchmark(t, response, &result)
			elapsed := time.Since(start)
			if result.OperationID <= 0 || result.Applied != len(ids) || result.Skipped != 0 || result.Failed != 0 || len(result.Items) != len(ids) {
				t.Fatalf("%s batch: applied=%d skipped=%d failed=%d result items=%d", a.name, result.Applied, result.Skipped, result.Failed, len(result.Items))
			}
			for j, item := range result.Items {
				if item != (api.BatchItem{PhotoID: ids[j], Status: "applied"}) {
					t.Fatalf("%s item %d: %+v", a.name, j, item)
				}
			}
			series[a.name] = append(series[a.name], elapsed)
		}
	}
	reportSeries(t, "SC-013", env, 2*time.Second, series, nil)
}

func decodeBenchmark(t *testing.T, resp *http.Response, out any) {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 200 {
		var failure api.ErrorResponse
		_ = json.NewDecoder(resp.Body).Decode(&failure)
		t.Fatalf("HTTP %s: %+v", resp.Status, failure.Error)
	}
	benchMust(t, json.NewDecoder(resp.Body).Decode(out))
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

func reportSeries(t *testing.T, criterion string, env EnvironmentInfo, target time.Duration, series map[string][]time.Duration, samples any) {
	t.Helper()
	type percentile struct {
		Count int     `json:"count"`
		P50   float64 `json:"p50_ms"`
		P95   float64 `json:"p95_ms"`
		P99   float64 `json:"p99_ms"`
		Pass  bool    `json:"pass"`
	}
	summary := map[string]percentile{}
	ok := true
	for name, times := range series {
		ordered := slices.Clone(times)
		slices.Sort(ordered)
		at := func(p int) time.Duration { return ordered[(p*len(ordered)+99)/100-1] }
		pass := at(95) < target
		summary[name] = percentile{len(ordered), ms(at(50)), ms(at(95)), ms(at(99)), pass}
		ok = ok && pass
	}
	raw, err := json.MarshalIndent(map[string]any{"criterion": criterion, "environment": env, "load_1_minute_after": load(), "target_ms": ms(target), "series": summary, "samples": samples}, "", "  ")
	benchMust(t, err)
	file, err := os.CreateTemp(os.Getenv("YEUTA_BENCH_REPORT_DIR"), criterion+"-*.json")
	benchMust(t, err)
	_, writeErr := file.Write(append(raw, '\n'))
	closeErr := file.Close()
	benchMust(t, writeErr)
	benchMust(t, closeErr)
	t.Logf("%s: %+v (%s)", criterion, summary, file.Name())
	if !ok {
		t.Fail()
	}
}
