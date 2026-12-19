package catalog

import (
	"errors"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/tests/fixtures"
	"github.com/sinkerine/yeuta/tests/testdb"
)

func filterPtr[T any](v T) *T { return &v }
func filterRange[T int | float64](min, max T) *api.NumberRange[T] {
	return &api.NumberRange[T]{Min: &min, Max: &max}
}

func filterPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool, err := pgxpool.New(t.Context(), testdb.Open(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	return pool
}

func filterFixture(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := filterPool(t)
	const setup = `
 ALTER TABLE photos DROP CONSTRAINT photos_state_check;
 INSERT INTO computers(name,kind) VALUES ('laptop','desktop');
 INSERT INTO library_roots(id,computer_id,name,path) SELECT 1,id,'photos','/generated' FROM computers WHERE name='server';
 INSERT INTO library_roots(id,computer_id,name,path) SELECT 2,id,'remote','/generated' FROM computers WHERE name='laptop';
 INSERT INTO photos(id,quick_key,state,rating,flag,color_label,captured_local,captured_at,imported_at,edited_at,camera_make,camera_model,lens_name,iso,aperture,shutter_seconds,focal_mm,orientation) VALUES
 (1,decode(repeat('00',32),'hex'),'active',3,'pick','red','2026-12-01','2026-11-30','2026-12-03','2026-12-06','Maker','A','35mm',100,1.8,0.002,35,1),
 (2,decode(repeat('00',32),'hex'),'active',4,'pick','none','2026-12-18 23:59:59.999999','2026-12-19','2026-12-02','2026-12-06','Maker','B','50mm',800,4,0.004,50,2),
 (3,decode(repeat('00',32),'hex'),'active',3,'reject','red','2026-12-19','2026-12-19','2026-12-02',NULL,'Other','A','85mm',801,4.1,0.005,85,3),
 (4,decode(repeat('00',32),'hex'),'active',0,'none','none',NULL,NULL,'2026-12-01',NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL,NULL),
 (5,decode(repeat('00',32),'hex'),'removed',3,'pick','red','2026-12-01','2026-12-01','2026-12-03','2026-12-06','Maker','A','35mm',100,1.8,0.002,35,1),
 (6,decode(repeat('00',32),'hex'),'active',3,'reject','blue','2026-11-30 23:59:59.999999','2026-12-01','2026-12-04','2026-12-05','Other','Z','24mm',99,1.7,0.001,24,3);
 INSERT INTO photo_files(photo_id,root_id,rel_path,file_name,size,mtime,available) VALUES
 (1,1,'trip/Harbor%_!.arw','Harbor%_!.arw',1,now(),true),
 (1,1,'trip/sub/Z-copy.arw','Z-copy.arw',1,now(),true),
 (1,1,'literal%_!/Z-copy.arw','Z-copy.arw',1,now(),true),
 (1,2,'remote/Z-copy.arw','Z-copy.arw',1,now(),true),
 (2,1,'trip/sub/HarborXY!.arw','HarborXY!.arw',1,now(),false),
 (3,1,'trip-next/Harbor.arw','Harbor.arw',1,now(),true),
 (3,1,'literalXYZ!/Z-copy.arw','Z-copy.arw',1,now(),true),
 (3,2,'remote/Remote.arw','Remote.arw',1,now(),false),
 (4,2,'remote/Harbor.arw','Harbor.arw',1,now(),true),
 (5,1,'trip/Removed.arw','Removed.arw',1,now(),true);
 INSERT INTO tags (id,name) VALUES (1,'Family'),(2,'Travel'),(3,'Other');
 INSERT INTO photo_tags VALUES (1,1),(1,2),(2,2),(3,3),(5,1);
 INSERT INTO collections(id,name,kind,filter) VALUES (1,'Manual','manual',NULL),
 (2,'Smart','smart','{"version":1,"source":{"folder":{"root":"photos","path":"trip","recursive":true}},"flag":["pick"]}'),
 (3,'Nested smart','smart','{"version":1,"source":{"collection_id":2}}'),
 (4,'Smart from manual','smart','{"version":1,"source":{"collection_id":1},"flag":["pick"]}');
 INSERT INTO collection_photos VALUES (1,1,5),(1,2,5),(1,3,1),(1,4,8),(1,5,0);`
	if _, err := pool.Exec(t.Context(), setup); err != nil {
		t.Fatal(err)
	}
	return pool
}

func TestFilterFields(t *testing.T) {
	pool := filterFixture(t)
	folder := func(path string, recursive bool) *api.FilterSource {
		return &api.FilterSource{Folder: &api.FolderRef{Root: "photos", Path: path, Recursive: recursive}}
	}
	collection := func(id int64) *api.FilterSource { return &api.FilterSource{CollectionID: &id} }
	text := func(query string, fields ...api.TextField) *api.TextFilter {
		return &api.TextFilter{Query: query, In: fields}
	}
	capture := &api.CaptureDateRange{From: "2026-12-01", To: "2026-12-18"}
	cases := []struct {
		name string
		f    api.Filter
		want []int64
	}{
		{"active", api.Filter{}, []int64{1, 2, 3, 4, 6}},
		{"folder", api.Filter{Source: folder("trip", false)}, []int64{1}},
		{"recursive", api.Filter{Source: folder("trip", true)}, []int64{1, 2}},
		{"literal folder", api.Filter{Source: folder("literal%_!", true)}, []int64{1}},
		{"root recursive", api.Filter{Source: folder("", true)}, []int64{1, 2, 3}},
		{"root nonrecursive", api.Filter{Source: folder("", false)}, nil},
		{"manual", api.Filter{Source: collection(1)}, []int64{1, 2, 3, 4}},
		{"smart", api.Filter{Source: collection(2), ColorLabel: []api.ColorLabel{api.ColorNone}}, []int64{2}},
		{"smart conflicting field", api.Filter{Source: collection(2), Flag: []api.Flag{api.FlagReject}}, nil},
		{"smart from manual", api.Filter{Source: collection(4)}, []int64{1, 2}},
		{"filename", api.Filter{Text: text("HARBOR", api.TextFileName)}, []int64{1, 2, 3, 4}},
		{"folder text", api.Filter{Text: text("trip/", api.TextFolder)}, []int64{1, 2}},
		{"tag text", api.Filter{Text: text("AMIL", api.TextTag)}, []int64{1}},
		{"camera text", api.Filter{Text: text("maker b", api.TextCamera)}, []int64{2}},
		{"lens text", api.Filter{Text: text("mm", api.TextLens)}, []int64{1, 2, 3, 6}},
		{"words", api.Filter{Text: text("  hArbor\ttravel  ", api.TextFileName, api.TextTag)}, []int64{1, 2}},
		{"all text fields", api.Filter{Text: text("harbor travel")}, []int64{1, 2}},
		{"wildcards", api.Filter{Text: text("%_!", api.TextFileName)}, []int64{1}},
		{"sql is data", api.Filter{Text: text("x%' OR 1=1 --", api.TextFileName)}, nil},
		{"rating gte", api.Filter{Rating: &api.RatingFilter{Op: api.RatingGTE, Value: 3}}, []int64{1, 2, 3, 6}},
		{"rating eq", api.Filter{Rating: &api.RatingFilter{Op: api.RatingEQ, Value: 3}}, []int64{1, 3, 6}},
		{"rating lte", api.Filter{Rating: &api.RatingFilter{Op: api.RatingLTE, Value: 3}}, []int64{1, 3, 4, 6}},
		{"flags", api.Filter{Flag: []api.Flag{api.FlagPick, api.FlagReject}}, []int64{1, 2, 3, 6}},
		{"labels", api.Filter{ColorLabel: []api.ColorLabel{api.ColorRed, api.ColorNone}}, []int64{1, 2, 3, 4}},
		{"edited", api.Filter{Edited: filterPtr(true)}, []int64{1, 2, 6}},
		{"unedited", api.Filter{Edited: filterPtr(false)}, []int64{3, 4}},
		{"dates", api.Filter{Captured: capture}, []int64{1, 2}},
		{"dates from", api.Filter{Captured: &api.CaptureDateRange{From: capture.From}}, []int64{1, 2, 3}},
		{"dates to", api.Filter{Captured: &api.CaptureDateRange{To: capture.To}}, []int64{1, 2, 6}},
		{"cameras", api.Filter{Camera: []string{"A", "B"}}, []int64{1, 2, 3}},
		{"lenses", api.Filter{Lens: []string{"35mm", "50mm"}}, []int64{1, 2}},
		{"iso", api.Filter{ISO: filterRange(100, 800)}, []int64{1, 2}},
		{"aperture", api.Filter{Aperture: filterRange(1.8, 4.0)}, []int64{1, 2}},
		{"shutter", api.Filter{ShutterSeconds: filterRange(.002, .004)}, []int64{1, 2}},
		{"focal", api.Filter{FocalMM: filterRange(35.0, 50.0)}, []int64{1, 2}},
		{"orientation", api.Filter{Orientation: []string{"landscape", "portrait"}}, []int64{1, 2}},
		{"tags", api.Filter{Tag: []string{"family", "travel"}}, []int64{1, 2}},
		{"location all", api.Filter{Location: &api.LocationFilter{On: []string{"server", "laptop"}}}, []int64{1}},
		{"location not on", api.Filter{Location: &api.LocationFilter{NotOn: []string{"server", "laptop"}}}, []int64{2, 6}},
		{"location both", api.Filter{Location: &api.LocationFilter{On: []string{"laptop"}, NotOn: []string{"server"}}}, []int64{4}},
		{"all fields", api.Filter{Source: folder("trip", true), Text: text("harbor travel"), Rating: &api.RatingFilter{Op: api.RatingGTE, Value: 3}, Flag: []api.Flag{api.FlagPick}, ColorLabel: []api.ColorLabel{api.ColorRed, api.ColorNone}, Edited: filterPtr(true), Captured: capture, Camera: []string{"A", "B"}, Lens: []string{"35mm", "50mm"}, ISO: filterRange(100, 800), Aperture: filterRange(1.8, 4.0), ShutterSeconds: filterRange(.002, .004), FocalMM: filterRange(35.0, 50.0), Orientation: []string{"landscape", "portrait"}, Tag: []string{"travel"}, Location: &api.LocationFilter{NotOn: []string{"laptop"}}}, []int64{2}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.f.Version = api.FilterVersion
			got, err := SearchPhotos(t.Context(), pool, api.SearchPhotosRequest{Filter: tc.f, Sort: &api.Sort{By: api.SortRating}})
			slices.Sort(got.PhotoIDs)
			if err != nil || !slices.Equal(got.PhotoIDs, tc.want) || got.Total != len(tc.want) || got.PhotoIDs == nil {
				t.Fatalf("got %+v, %v; want %v", got, err, tc.want)
			}
		})
	}
	for _, tc := range []struct {
		f    api.Filter
		code api.ErrorCode
	}{
		{api.Filter{Source: collection(3)}, api.InvalidArgument},
		{api.Filter{Source: collection(99)}, api.NotFound},
		{api.Filter{Source: folder("../outside", true)}, api.InvalidArgument},
		{api.Filter{Captured: &api.CaptureDateRange{To: "not a date"}}, api.InvalidArgument},
		{api.Filter{Rating: &api.RatingFilter{Op: "custom"}}, api.InvalidArgument},
		{api.Filter{Text: text("a", "unknown")}, api.InvalidArgument},
		{api.Filter{Orientation: []string{"unknown"}}, api.InvalidArgument},
	} {
		tc.f.Version = api.FilterVersion
		_, err := SearchPhotos(t.Context(), pool, api.SearchPhotosRequest{Filter: tc.f})
		var apiErr api.Error
		if !errors.As(err, &apiErr) || apiErr.Code != tc.code {
			t.Fatalf("filter %+v: got %v, want %s", tc.f, err, tc.code)
		}
	}
}

func TestFilterRandomizedReference(t *testing.T) {
	pool := filterFixture(t)
	type photo struct {
		id                     int64
		rating                 int
		camera                 string
		flag                   api.Flag
		iso                    int
		edited, server, laptop bool
	}
	photos := []photo{{1, 3, "A", api.FlagPick, 100, true, true, true}, {2, 4, "B", api.FlagPick, 800, true, false, false}, {3, 3, "A", api.FlagReject, 801, false, true, false}, {4, 0, "", api.FlagNone, 0, false, false, true}, {6, 3, "Z", api.FlagReject, 99, true, false, false}}
	rng := rand.New(rand.NewPCG(83, 47))
	for range 200 {
		f := api.Filter{Version: 1}
		if rng.IntN(2) == 0 {
			f.Rating = &api.RatingFilter{Op: api.RatingGTE, Value: rng.IntN(6)}
		}
		if rng.IntN(2) == 0 {
			f.Camera = []string{"A", []string{"B", "Z"}[rng.IntN(2)]}
		}
		if rng.IntN(2) == 0 {
			f.Flag = []api.Flag{[]api.Flag{api.FlagPick, api.FlagNone, api.FlagReject}[rng.IntN(3)]}
		}
		if rng.IntN(2) == 0 {
			f.ISO = filterRange([]int{99, 100, 800}[rng.IntN(3)], []int{800, 801}[rng.IntN(2)])
		}
		if rng.IntN(2) == 0 {
			f.Edited = filterPtr(rng.IntN(2) == 0)
		}
		if rng.IntN(2) == 0 {
			f.Location = &api.LocationFilter{On: []string{"server"}, NotOn: []string{"laptop"}}
		}
		var want []int64
		for _, p := range photos {
			if f.Rating != nil && p.rating < f.Rating.Value || len(f.Camera) > 0 && !slices.Contains(f.Camera, p.camera) || len(f.Flag) > 0 && !slices.Contains(f.Flag, p.flag) {
				continue
			}
			if f.ISO != nil && (p.iso == 0 || p.iso < *f.ISO.Min || p.iso > *f.ISO.Max) || f.Edited != nil && p.edited != *f.Edited || f.Location != nil && (!p.server || p.laptop) {
				continue
			}
			want = append(want, p.id)
		}
		got, err := SearchPhotos(t.Context(), pool, api.SearchPhotosRequest{Filter: f})
		slices.Sort(got.PhotoIDs)
		if err != nil || !slices.Equal(got.PhotoIDs, want) || got.Total != len(want) {
			t.Fatalf("filter %+v: got %+v, %v; want %v", f, got, err, want)
		}
	}
}

// TestFilterPlans is a development probe; T036 owns the SC-002 benchmark.
func TestFilterPlans(t *testing.T) {
	if os.Getenv("YEUTA_FILTER_PLANS") != "1" {
		t.Skip("set YEUTA_FILTER_PLANS=1 for the 100,000-photo plan probe")
	}
	pool := filterPool(t)
	ctx := t.Context()
	if err := fixtures.LoadCatalog(ctx, pool, 83); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "ANALYZE"); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name  string
		f     api.Filter
		sort  *api.Sort
		facet string
	}{
		{name: "all default"},
		{name: "all filename sort", sort: &api.Sort{By: api.SortFileName}},
		{name: "all captured descending", sort: &api.Sort{By: api.SortCaptured, Desc: true}},
		{name: "direct folder", f: api.Filter{Source: &api.FilterSource{Folder: &api.FolderRef{Root: "generated", Path: "folder-04"}}}},
		{name: "metadata combined", f: api.Filter{Camera: []string{"Example A"}, ISO: filterRange(100, 800), Rating: &api.RatingFilter{Op: api.RatingGTE, Value: 3}}},
		{name: "negative location", f: api.Filter{Location: &api.LocationFilter{NotOn: []string{"server"}}}},
		{name: "broad text", f: api.Filter{Text: &api.TextFilter{Query: "frame example"}}},
		{name: "short text", f: api.Filter{Text: &api.TextFilter{Query: "a"}}},
		{name: "selective text", f: api.Filter{Text: &api.TextFilter{Query: "frame-00004"}}},
		{name: "capture date facet", facet: "captured"},
		{name: "location facet", facet: "location"},
		{name: "tag facet with rating", facet: "tag", f: api.Filter{Rating: &api.RatingFilter{Op: api.RatingGTE, Value: 3}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.f.Version = api.FilterVersion
			err := filterSnapshot(ctx, pool, func(tx pgx.Tx) error {
				var query string
				var args []any
				var err error
				if tc.facet == "" {
					query, args, err = filteredPhotoIDsQuery(ctx, tx, tc.f, tc.sort)
				} else {
					query, args, err = filterValuesQuery(ctx, tx, api.GetFilterValuesRequest{Filter: tc.f, Field: tc.facet})
				}
				if err != nil {
					return err
				}
				rows, err := tx.Query(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
				if err != nil {
					return err
				}
				plan, err := pgx.CollectRows(rows, pgx.RowTo[string])
				if err != nil {
					return err
				}
				t.Logf("\n%s", strings.Join(plan, "\n"))
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSavedFilterMissingSource(t *testing.T) {
	ctx := t.Context()
	pool := filterFixture(t)

	assertErrorCode := func(err error, want api.ErrorCode) {
		t.Helper()
		var apiErr api.Error
		if !errors.As(err, &apiErr) || apiErr.Code != want {
			t.Fatalf("got error %v, want code %q", err, want)
		}
	}

	// Create a smart collection referencing manual collection 1, then delete manual collection 1.
	smartManualID := int64(10)
	if _, err := pool.Exec(ctx, `INSERT INTO collections(id,name,kind,filter) VALUES($1,'FromManual','smart','{"version":1,"source":{"collection_id":1}}')`, smartManualID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM collections WHERE id=1`); err != nil {
		t.Fatal(err)
	}

	// Saved filter whose manual collection is gone matches no photos in SearchPhotos and GetFilterValues.
	got, err := SearchPhotos(ctx, pool, api.SearchPhotosRequest{
		Filter: api.Filter{Version: api.FilterVersion, Source: &api.FilterSource{CollectionID: &smartManualID}},
	})
	if err != nil {
		t.Fatalf("SearchPhotos on smart collection with deleted manual source: %v", err)
	}
	if got.Total != 0 || len(got.PhotoIDs) != 0 {
		t.Fatalf("SearchPhotos = %+v, want 0 photos", got)
	}
	facets, err := GetFilterValues(ctx, pool, api.GetFilterValuesRequest{
		Filter: api.Filter{Version: api.FilterVersion, Source: &api.FilterSource{CollectionID: &smartManualID}},
		Field:  "flag",
	})
	if err != nil {
		t.Fatalf("GetFilterValues on smart collection with deleted manual source: %v", err)
	}
	if len(facets.Values) != 0 {
		t.Fatalf("GetFilterValues = %+v, want empty", facets.Values)
	}

	// Opening the deleted manual collection directly stays not_found.
	deletedID := int64(1)
	_, err = SearchPhotos(ctx, pool, api.SearchPhotosRequest{
		Filter: api.Filter{Version: api.FilterVersion, Source: &api.FilterSource{CollectionID: &deletedID}},
	})
	assertErrorCode(err, api.NotFound)
	_, err = GetFilterValues(ctx, pool, api.GetFilterValuesRequest{
		Filter: api.Filter{Version: api.FilterVersion, Source: &api.FilterSource{CollectionID: &deletedID}},
		Field:  "flag",
	})
	assertErrorCode(err, api.NotFound)

	// ValidateFilter (smart collection creation) with a missing collection_id stays not_found.
	err = filterSnapshot(ctx, pool, func(tx pgx.Tx) error {
		return ValidateFilter(ctx, tx, api.Filter{
			Version: api.FilterVersion,
			Source:  &api.FilterSource{CollectionID: &deletedID},
		})
	})
	assertErrorCode(err, api.NotFound)

	// Saved filter whose folder source root is gone also matches no photos.
	smartFolderID := int64(11)
	if _, err := pool.Exec(ctx, `INSERT INTO collections(id,name,kind,filter) VALUES($1,'FromGoneRoot','smart','{"version":1,"source":{"folder":{"root":"missing_root","path":".","recursive":true}}}')`, smartFolderID); err != nil {
		t.Fatal(err)
	}
	got, err = SearchPhotos(ctx, pool, api.SearchPhotosRequest{
		Filter: api.Filter{Version: api.FilterVersion, Source: &api.FilterSource{CollectionID: &smartFolderID}},
	})
	if err != nil {
		t.Fatalf("SearchPhotos on smart collection with missing folder root: %v", err)
	}
	if got.Total != 0 || len(got.PhotoIDs) != 0 {
		t.Fatalf("SearchPhotos (missing root) = %+v, want 0 photos", got)
	}
	facets, err = GetFilterValues(ctx, pool, api.GetFilterValuesRequest{
		Filter: api.Filter{Version: api.FilterVersion, Source: &api.FilterSource{CollectionID: &smartFolderID}},
		Field:  "camera",
	})
	if err != nil {
		t.Fatalf("GetFilterValues on smart collection with missing folder root: %v", err)
	}
	if len(facets.Values) != 0 {
		t.Fatalf("GetFilterValues (missing root) = %+v, want empty", facets.Values)
	}
}

func TestFilterRejectsUnknownEnumsAndNUL(t *testing.T) {
	ctx := t.Context()
	pool := filterFixture(t)

	cases := []struct {
		name       string
		filter     api.Filter
		facetField string // Also check facets with this field omitted.
	}{
		{
			name:       "unknown_flag",
			filter:     api.Filter{Version: api.FilterVersion, Flag: []api.Flag{"bogus"}},
			facetField: "flag",
		},
		{
			name:       "unknown_color_label",
			filter:     api.Filter{Version: api.FilterVersion, ColorLabel: []api.ColorLabel{"magenta"}},
			facetField: "color_label",
		},
		{
			name:       "nul_text_query",
			filter:     api.Filter{Version: api.FilterVersion, Text: &api.TextFilter{Query: "abc\x00def"}},
			facetField: "camera",
		},
		{
			name:       "nul_camera",
			filter:     api.Filter{Version: api.FilterVersion, Camera: []string{"Sony\x00A7"}},
			facetField: "camera",
		},
		{
			name:       "nul_lens",
			filter:     api.Filter{Version: api.FilterVersion, Lens: []string{"FE\x0035mm"}},
			facetField: "lens",
		},
		{
			name:       "nul_tag",
			filter:     api.Filter{Version: api.FilterVersion, Tag: []string{"land\x00scape"}},
			facetField: "tag",
		},
		{
			name:       "nul_location_on",
			filter:     api.Filter{Version: api.FilterVersion, Location: &api.LocationFilter{On: []string{"srv\x001"}}},
			facetField: "location",
		},
		{
			name:       "nul_location_not_on",
			filter:     api.Filter{Version: api.FilterVersion, Location: &api.LocationFilter{NotOn: []string{"srv\x002"}}},
			facetField: "location",
		},
		{
			name:       "nul_folder_root",
			filter:     api.Filter{Version: api.FilterVersion, Source: &api.FilterSource{Folder: &api.FolderRef{Root: "photos\x00", Path: "."}}},
			facetField: "camera",
		},
		{
			name:       "nul_folder_path",
			filter:     api.Filter{Version: api.FilterVersion, Source: &api.FilterSource{Folder: &api.FolderRef{Root: "photos", Path: "sub\x00dir"}}},
			facetField: "camera",
		},
	}

	assertInvalid := func(t *testing.T, label string, err error) {
		t.Helper()
		var apiErr api.Error
		if !errors.As(err, &apiErr) || apiErr.Code != api.InvalidArgument {
			t.Errorf("%s: got err=%v, want api.Error{Code: invalid_argument}", label, err)
		}
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := SearchPhotos(ctx, pool, api.SearchPhotosRequest{Filter: tc.filter})
			assertInvalid(t, "SearchPhotos", err)

			// Facets with the field itself omitted must still reject invalid values.
			_, err = GetFilterValues(ctx, pool, api.GetFilterValuesRequest{Filter: tc.filter, Field: tc.facetField})
			assertInvalid(t, "GetFilterValues(omit="+tc.facetField+")", err)

			// Facets on a different field must also reject invalid values.
			otherField := "rating"
			_, err = GetFilterValues(ctx, pool, api.GetFilterValuesRequest{Filter: tc.filter, Field: otherField})
			assertInvalid(t, "GetFilterValues(omit="+otherField+")", err)

			// Saved filter validation on smart collection creation.
			err = filterSnapshot(ctx, pool, func(tx pgx.Tx) error {
				return ValidateFilter(ctx, tx, tc.filter)
			})
			assertInvalid(t, "ValidateFilter", err)
		})
	}
}
