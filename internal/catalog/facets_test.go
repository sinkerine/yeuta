package catalog

import (
	"reflect"
	"testing"

	"github.com/sinkerine/yeuta/api"
)

func TestGetFilterValues(t *testing.T) {
	pool := filterFixture(t)
	count := func(value any, n int) api.FilterValue { return api.FilterValue{Value: value, Count: n} }
	cases := []struct {
		field  string
		narrow func(*api.Filter)
		want   []api.FilterValue
	}{
		{"rating", func(f *api.Filter) { f.Rating = &api.RatingFilter{Op: api.RatingEQ, Value: 0} }, []api.FilterValue{count(3, 1), count(4, 1)}},
		{"flag", func(f *api.Filter) { f.Flag = []api.Flag{api.FlagReject}; f.Edited = filterPtr(true) }, []api.FilterValue{count("pick", 2), count("reject", 1)}},
		{"color_label", func(f *api.Filter) { f.ColorLabel = []api.ColorLabel{api.ColorBlue} }, []api.FilterValue{count("none", 1), count("red", 1)}},
		{"edited", func(f *api.Filter) { f.Edited = filterPtr(false) }, []api.FilterValue{count(true, 2)}},
		{"captured", func(f *api.Filter) { f.Captured = &api.CaptureDateRange{From: "2026-12-18"} }, []api.FilterValue{count("2026-12-01", 1), count("2026-12-18", 1)}},
		{"camera", func(f *api.Filter) { f.Camera = []string{"B"} }, []api.FilterValue{count("A", 1), count("B", 1)}},
		{"lens", func(f *api.Filter) { f.Lens = []string{"35mm"} }, []api.FilterValue{count("35mm", 1), count("50mm", 1)}},
		{"iso", func(f *api.Filter) { f.ISO = filterRange(100, 100) }, []api.FilterValue{count(100, 1), count(800, 1)}},
		{"aperture", func(f *api.Filter) { f.Aperture = filterRange(1.8, 1.8) }, []api.FilterValue{count(1.8, 1), count(4.0, 1)}},
		{"shutter_seconds", func(f *api.Filter) { f.ShutterSeconds = filterRange(.002, .002) }, []api.FilterValue{count(.002, 1), count(.004, 1)}},
		{"focal_mm", func(f *api.Filter) { f.FocalMM = filterRange(35.0, 35.0) }, []api.FilterValue{count(35.0, 1), count(50.0, 1)}},
		{"orientation", func(f *api.Filter) { f.Orientation = []string{"portrait"} }, []api.FilterValue{count("landscape", 1), count("portrait", 1)}},
		{"tag", func(f *api.Filter) { f.Tag = []string{"missing"} }, []api.FilterValue{count("Family", 1), count("Travel", 2)}},
		{"location", func(f *api.Filter) {
			f.Location = &api.LocationFilter{On: []string{"laptop"}, NotOn: []string{"server"}}
		}, []api.FilterValue{count("laptop", 1), count("server", 1)}},
	}
	for _, tc := range cases {
		t.Run(tc.field, func(t *testing.T) {
			f := api.Filter{Version: 1, Flag: []api.Flag{api.FlagPick}}
			tc.narrow(&f)
			got, err := GetFilterValues(t.Context(), pool, api.GetFilterValuesRequest{Filter: f, Field: tc.field})
			if err != nil || !reflect.DeepEqual(got.Values, tc.want) {
				t.Fatalf("got %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
	for _, field := range []string{"iso", "captured", "camera", "lens", "orientation", "aperture", "shutter_seconds", "focal_mm"} {
		got, err := GetFilterValues(t.Context(), pool, api.GetFilterValuesRequest{Filter: api.Filter{Version: 1, Rating: &api.RatingFilter{Op: api.RatingEQ, Value: 0}}, Field: field})
		if err != nil || got.Values == nil || len(got.Values) != 0 {
			t.Fatalf("null %s: %+v, %v", field, got, err)
		}
	}
	got, err := GetFilterValues(t.Context(), pool, api.GetFilterValuesRequest{Filter: api.Filter{Version: 1, Source: &api.FilterSource{CollectionID: filterPtr(int64(2))}, Flag: []api.Flag{api.FlagReject}}, Field: "flag"})
	if err != nil || !reflect.DeepEqual(got.Values, []api.FilterValue{count("pick", 2)}) {
		t.Fatalf("saved membership: %+v, %v", got, err)
	}
}
