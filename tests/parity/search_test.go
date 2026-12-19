package parity

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/client"
)

func TestSearchAndFacetParity(t *testing.T) {
	f := newFixture(t)
	const first, last = 4, 508
	// The first 505 rows match. Each following row misses just one predicate,
	// so dropping a field does not produce the same result.
	_, err := f.pool.Exec(t.Context(), `INSERT INTO photos(quick_key,rating,flag,color_label,captured_local,imported_at,edited_at,camera_model,lens_name,iso,aperture,shutter_seconds,focal_mm,orientation)
 SELECT decode(repeat('02',32),'hex'),2+g%4,'pick','blue','2026-04-03'::timestamp+(g*5%521)*interval '1 minute',
 '2026-06-01'::timestamptz+(g*7%521)*interval '1 minute','2026-07-01'::timestamptz+(g*11%521)*interval '1 minute',
 'Aster','Prime',320,2.8,0.004,50,1 FROM generate_series(4,525) g;
 INSERT INTO computers(name,kind) VALUES ('portable','desktop'),('archive','desktop');
 INSERT INTO library_roots(computer_id,name,path) SELECT id,name,'.' FROM computers WHERE kind='desktop' ORDER BY name;
 INSERT INTO photo_files(photo_id,root_id,rel_path,file_name,size,mtime)
 SELECT p.id,r.id,(CASE WHEN p.id=509 AND r.name='photos' THEN 'wrong' ELSE 'target' END)||'/'||p.id||'.arw',
 (CASE WHEN p.id=510 THEN 'miss' ELSE 'match' END)||lpad((p.id*13%521)::text,3,'0')||'.arw',p.id,now()
 FROM photos p CROSS JOIN library_roots r WHERE p.id>=4 AND (r.name='photos' OR r.name='portable' AND p.id<>523 OR r.name='archive' AND p.id=524);
 INSERT INTO tags(name) VALUES ('Wanted'),('Unwanted');
 INSERT INTO photo_tags(photo_id,tag_id) SELECT id,CASE WHEN id=521 THEN 4 ELSE 3 END FROM photos WHERE id>=4;
 INSERT INTO collection_photos(collection_id,photo_id,position) SELECT 2,id,id*17%521 FROM photos WHERE id>=4 AND id<>509;
 UPDATE photos SET rating=1 WHERE id=511;
 UPDATE photos SET flag='reject' WHERE id=512;
 UPDATE photos SET color_label='red' WHERE id=513;
 UPDATE photos SET edited_at=NULL WHERE id=514;
 UPDATE photos SET captured_local='2026-04-04' WHERE id=515;
 UPDATE photos SET camera_model='Wrong' WHERE id=516;
 UPDATE photos SET lens_name='Wrong' WHERE id=517;
 UPDATE photos SET iso=100 WHERE id=518;
 UPDATE photos SET aperture=5.6 WHERE id=519;
 UPDATE photos SET shutter_seconds=0.2 WHERE id=520;
 UPDATE photos SET focal_mm=120 WHERE id=525;
 UPDATE photos SET orientation=2 WHERE id=522;`)
	must(t, err)
	filter := api.Filter{
		Version: api.FilterVersion,
		Source:  &api.FilterSource{Folder: &api.FolderRef{Root: "photos", Path: "target"}},
		Text:    &api.TextFilter{Query: "match", In: []api.TextField{api.TextFileName}}, Rating: &api.RatingFilter{Op: api.RatingGTE, Value: 2},
		Flag: []api.Flag{api.FlagPick}, ColorLabel: []api.ColorLabel{api.ColorBlue}, Edited: new(true),
		Captured: &api.CaptureDateRange{From: "2026-04-03", To: "2026-04-03"}, Camera: []string{"Aster"}, Lens: []string{"Prime"},
		ISO: &api.NumberRange[int]{Min: new(200), Max: new(400)}, Aperture: &api.NumberRange[float64]{Min: new(2.0), Max: new(4.0)},
		ShutterSeconds: &api.NumberRange[float64]{Min: new(0.001), Max: new(0.008)}, FocalMM: &api.NumberRange[float64]{Min: new(45.0), Max: new(70.0)},
		Orientation: []string{api.OrientationLandscape}, Tag: []string{"Wanted"}, Location: &api.LocationFilter{On: []string{"portable"}, NotOn: []string{"archive"}},
	}
	expected := make([]int64, last-first+1)
	for i := range expected {
		expected[i] = int64(first + i)
	}
	for _, order := range []struct {
		field api.SortField
		rank  func(int64) int64
	}{
		{api.SortCaptured, func(id int64) int64 { return id * 5 % 521 }}, {api.SortImported, func(id int64) int64 { return id * 7 % 521 }},
		{api.SortEdited, func(id int64) int64 { return id * 11 % 521 }}, {api.SortRating, func(id int64) int64 { return id % 4 }},
		{api.SortFileName, func(id int64) int64 { return id * 13 % 521 }}, {api.SortCustom, func(id int64) int64 { return id * 17 % 521 }},
	} {
		for _, desc := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/desc=%v", order.field, desc), func(t *testing.T) {
				req := api.SearchPhotosRequest{Filter: filter, Sort: &api.Sort{By: order.field, Desc: desc}}
				if order.field == api.SortCustom {
					req.Filter.Source = &api.FilterSource{CollectionID: new(int64(2))}
				}
				want := slices.Clone(expected)
				slices.SortFunc(want, func(a, b int64) int {
					rank := cmp.Compare(order.rank(a), order.rank(b))
					if desc {
						rank = -rank
					}
					if rank == 0 {
						return cmp.Compare(a, b)
					}
					return rank
				})
				var httpIDs []int64
				streamed := f.request(t, http.MethodPost, "/api/v1/photos/search", encoded(t, req), http.StatusOK)
				must(t, client.ReadPhotoSearch(bytes.NewReader(streamed), func(part api.PhotoSearchPart) error { httpIDs = append(httpIDs, part.PhotoIDs...); return nil }))
				equal(t, httpIDs, want)
				for _, limit := range []*int{nil, new(api.MaxSearchPageSize)} {
					if limit == nil && (order.field != api.DefaultSort().By || desc) {
						continue
					}
					page := api.DefaultSearchPageSize
					if limit != nil {
						page = *limit
					}
					for offset := 0; offset <= len(want)+page; offset += page {
						req.Limit, req.Offset = limit, offset
						if limit == nil && offset == 0 {
							req.Sort = nil
						} // Check the contract's default sort too.
						result := f.call(t, "search_photos", req)
						var got api.SearchPhotosResult
						must(t, json.Unmarshal(encoded(t, result.StructuredContent), &got))
						first, last := min(offset, len(want)), min(offset+page, len(want))
						if got.Total != len(want) || !slices.Equal(got.PhotoIDs, want[first:last]) {
							t.Fatalf("offset %d, size %d: %+v", offset, page, got)
						}
						if offset >= len(want) {
							break
						}
					}
				}
			})
		}
	}
	for _, field := range []string{api.FacetRating, api.FacetFlag, api.FacetColorLabel, api.FacetEdited, api.FacetCaptured, api.FacetCamera, api.FacetLens, api.FacetISO, api.FacetAperture, api.FacetShutterSeconds, api.FacetFocalMM, api.FacetOrientation, api.FacetTag, api.FacetLocation} {
		t.Run("facet/"+field, func(t *testing.T) {
			req := api.GetFilterValuesRequest{Filter: filter, Field: field}
			httpValue := decode(t, f.request(t, http.MethodPost, "/api/v1/photos/facets", encoded(t, req), http.StatusOK))
			mcpValue := decode(t, encoded(t, f.call(t, "get_filter_values", req).StructuredContent))
			equal(t, httpValue, mcpValue)
			if field == api.FacetFlag {
				equal(t, mcpValue, decode(t, []byte(`{"values":[{"value":"pick","count":505},{"value":"reject","count":1}]}`)))
			}
		})
	}
}
