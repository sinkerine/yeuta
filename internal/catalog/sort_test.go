package catalog

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/sinkerine/yeuta/api"
)

func TestFilterSort(t *testing.T) {
	pool := filterFixture(t)
	cases := []struct {
		by        api.SortField
		asc, desc []int64
	}{
		{api.SortCaptured, []int64{6, 1, 2, 3, 4}, []int64{3, 2, 1, 6, 4}},
		{api.SortImported, []int64{4, 2, 3, 1, 6}, []int64{6, 1, 2, 3, 4}},
		{api.SortEdited, []int64{6, 1, 2, 3, 4}, []int64{1, 2, 6, 3, 4}},
		{api.SortRating, []int64{4, 1, 3, 6, 2}, []int64{2, 1, 3, 6, 4}},
		{api.SortFileName, []int64{1, 3, 4, 2, 6}, []int64{2, 3, 4, 1, 6}},
		{api.SortCustom, []int64{3, 1, 2, 4}, []int64{4, 1, 2, 3}},
	}
	ctx := t.Context()
	// Include capture-time ties without removing the directional distinction.
	if _, err := pool.Exec(ctx, `UPDATE photos SET captured_local=(SELECT captured_local FROM photos WHERE id=3) WHERE id=2`); err != nil {
		t.Fatal(err)
	}
	cases[0].desc = []int64{2, 3, 1, 6, 4}
	for _, tc := range cases {
		t.Run(string(tc.by), func(t *testing.T) {
			f := api.Filter{Version: 1}
			if tc.by == api.SortCustom {
				f.Source = &api.FilterSource{CollectionID: filterPtr(int64(1))}
			}
			for _, desc := range []bool{false, true} {
				sort := &api.Sort{By: tc.by, Desc: desc}
				want := tc.asc
				if desc {
					want = tc.desc
				}
				got, err := SearchPhotos(ctx, pool, api.SearchPhotosRequest{Filter: f, Sort: sort})
				if err != nil || !slices.Equal(got.PhotoIDs, want) || got.Total != len(want) {
					t.Fatalf("sort %+v: %+v, %v; want %v", sort, got, err, want)
				}
			}
		})
	}
	for _, source := range []*api.FilterSource{nil, {CollectionID: filterPtr(int64(2))}, {CollectionID: filterPtr(int64(4))}, {Folder: &api.FolderRef{Root: "photos"}}} {
		_, err := SearchPhotos(ctx, pool, api.SearchPhotosRequest{Filter: api.Filter{Version: 1, Source: source}, Sort: &api.Sort{By: api.SortCustom}})
		var apiErr api.Error
		if !errors.As(err, &apiErr) || apiErr.Code != api.InvalidArgument {
			t.Fatalf("custom sort with source %+v: %v", source, err)
		}
	}
}

func TestSearchPhotosPagingAndSnapshot(t *testing.T) {
	pool := filterFixture(t)
	ctx := t.Context()
	f := api.Filter{Version: 1}
	for _, tc := range []struct {
		offset int
		limit  *int
		want   []int64
	}{
		{0, nil, []int64{6, 1, 2, 3, 4}},
		{1, filterPtr(2), []int64{1, 2}},
		{3, filterPtr(4), []int64{3, 4}},
		{20, filterPtr(2), []int64{}},
	} {
		got, err := SearchPhotos(ctx, pool, api.SearchPhotosRequest{Filter: f, Offset: tc.offset, Limit: tc.limit})
		if err != nil || !slices.Equal(got.PhotoIDs, tc.want) || got.PhotoIDs == nil || got.Total != 5 {
			t.Fatalf("page at %d: %+v, %v; want %v out of 5", tc.offset, got, err, tc.want)
		}
	}
	for _, req := range []api.SearchPhotosRequest{{Filter: f, Offset: -1}, {Filter: f, Limit: filterPtr(0)}, {Filter: f, Limit: filterPtr(501)}, {Filter: f, Sort: &api.Sort{By: "invalid"}}} {
		_, err := SearchPhotos(ctx, pool, req)
		var apiErr api.Error
		if !errors.As(err, &apiErr) || apiErr.Code != api.InvalidArgument {
			t.Fatalf("request %+v: %v", req, err)
		}
	}
	f.Source = &api.FilterSource{CollectionID: filterPtr(int64(2))}
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.WithoutCancel(ctx)) })
	before, err := FilterPhotoIDs(ctx, tx, f, nil)
	if err != nil || !slices.Equal(before, []int64{1, 2}) {
		t.Fatalf("before: %v, %v", before, err)
	}
	if _, err = pool.Exec(ctx, `UPDATE collections SET filter='{"version":1,"flag":["reject"]}' WHERE id=2; UPDATE photos SET flag='none' WHERE id=2`); err != nil {
		t.Fatal(err)
	}
	after, err := FilterPhotoIDs(ctx, tx, f, nil)
	if err != nil || !slices.Equal(after, []int64{1, 2}) {
		t.Fatalf("same snapshot: %v, %v", after, err)
	}
	got, err := SearchPhotos(ctx, pool, api.SearchPhotosRequest{Filter: f})
	if err != nil || got.Total != 2 || !slices.Equal(got.PhotoIDs, []int64{6, 3}) {
		t.Fatalf("fresh snapshot: %+v, %v", got, err)
	}
}

func TestSearchPhotosPageSizeBounds(t *testing.T) {
	pool := filterPool(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO photos (id,quick_key) SELECT i,decode(repeat('00',32),'hex') FROM generate_series(1,505) AS g(i)`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		offset, length int
		limit          *int
	}{{0, 50, nil}, {3, 500, filterPtr(500)}, {505, 0, filterPtr(500)}} {
		got, err := SearchPhotos(ctx, pool, api.SearchPhotosRequest{Filter: api.Filter{Version: 1}, Offset: tc.offset, Limit: tc.limit})
		want := make([]int64, tc.length)
		for i := range want {
			want[i] = int64(tc.offset + i + 1)
		}
		if err != nil || got.Total != 505 || !slices.Equal(got.PhotoIDs, want) || got.PhotoIDs == nil {
			t.Fatalf("offset %d, length %d: got %+v, %v", tc.offset, tc.length, got, err)
		}
	}
}
