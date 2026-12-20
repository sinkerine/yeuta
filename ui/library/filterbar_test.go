package library

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/client"
)

func TestFilterBarCountAndClear(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	model := NewModel(ctx, fakeClient{}, func(func()) {})
	source := &api.FilterSource{Folder: &api.FolderRef{Root: "generated", Path: "trip", Recursive: true}}
	before := api.Filter{Version: api.FilterVersion, Source: source, Flag: []api.Flag{api.FlagPick}, Camera: []string{"Example"}}
	s := model.Snapshot()
	s.Filter, s.Total, s.Loaded = before, 37, true
	model.state.Set(s)
	view := ui.NewTester(func() { FilterBar(model) }, 320, 550)
	defer view.Close()
	if !view.HasExactText("37 photos") {
		t.Fatalf("count: %q", view.Texts())
	}
	if err := view.Click("Filters"); err != nil {
		t.Fatal(err)
	}
	if err := view.Click("Clear filters"); err != nil {
		t.Fatal(err)
	}
	want := api.Filter{Version: api.FilterVersion, Source: source}
	if got := model.Snapshot().Filter; !reflect.DeepEqual(got, want) {
		t.Fatalf("clear: %#v; want %#v", got, want)
	}
}

type filterbarTestAPI struct {
	fakeClient
	facets      func(context.Context, api.GetFilterValuesRequest) (api.GetFilterValuesResult, error)
	collections []api.Collection
	saved       *api.UpdateCollectionRequest
}

func (f filterbarTestAPI) GetFilterValues(ctx context.Context, req api.GetFilterValuesRequest) (api.GetFilterValuesResult, error) {
	return f.facets(ctx, req)
}
func (f filterbarTestAPI) ListCollections(context.Context) (api.ListCollectionsResult, error) {
	return api.ListCollectionsResult{Collections: f.collections}, nil
}
func (f filterbarTestAPI) UpdateCollection(_ context.Context, req api.UpdateCollectionRequest, offset int) (client.ActionResult, error) {
	if offset != 0 {
		return client.ActionResult{}, fmt.Errorf("unexpected offset %d", offset)
	}
	*f.saved = req
	return client.ActionResult{Collection: &api.UpdateCollectionResult{Collection: &api.Collection{ID: 583, Name: req.Name, Kind: req.Kind}}}, nil
}

// Mutation: replacing rather than combining predicates, forgetting paused values,
// using a previous sidebar source, or running one search per typed character.
func TestFilterBarDebouncesAndRetainsCombinedPredicates(t *testing.T) {
	queue := make(chan func(), 32)
	model := NewModel(t.Context(), filterbarTestAPI{}, func(f func()) { queue <- f })
	initial := model.Snapshot().Filter
	initial.Rating = &api.RatingFilter{Op: api.RatingLTE, Value: 2}
	initial.Camera = []string{"A", "B"}
	model.SetQuery(initial, &api.Sort{By: api.SortImported, Desc: true})
	view := ui.NewTester(func() { FilterBar(model) }, 390, 640)
	defer view.Close()
	for _, label := range []string{"Filters", "Search photos"} {
		if err := view.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	view.Type("north")
	view.Type(" pier")
	if model.Snapshot().Filter.Text != nil {
		t.Fatal("typed changes were sent without debouncing")
	}
	source := &api.FilterSource{CollectionID: new(int64(61))}
	initial.Source = source
	model.SetQuery(initial, model.Snapshot().Sort)
	deadline := time.After(3 * time.Second)
	for model.Snapshot().Filter.Text == nil {
		select {
		case apply := <-queue:
			apply()
			view.Frame()
		case <-deadline:
			t.Fatal("debounce did not dispatch")
		}
	}
	want := initial
	want.Text = &api.TextFilter{Query: "north pier", In: []api.TextField{api.TextFileName, api.TextFolder, api.TextTag, api.TextCamera, api.TextLens}}
	assert := func(expect api.Filter) {
		t.Helper()
		if got := model.Snapshot().Filter; !reflect.DeepEqual(got, expect) {
			t.Fatalf("filter = %#v, want %#v", got, expect)
		}
	}
	assert(want)
	if err := view.Click("Disable Text"); err != nil {
		t.Fatal(err)
	}
	assert(initial)
	if err := view.Click("Enable Text"); err != nil {
		t.Fatal(err)
	}
	assert(want)
	if err := view.Click("Pause filters"); err != nil {
		t.Fatal(err)
	}
	assert(api.Filter{Version: api.FilterVersion, Source: source})
	if err := view.Click("Resume filters"); err != nil {
		t.Fatal(err)
	}
	assert(want)
	if sort := model.Snapshot().Sort; sort == nil || *sort != (api.Sort{By: api.SortImported, Desc: true}) {
		t.Fatalf("sort changed: %+v", sort)
	}
}

// Mutation: omit the current filter or requested field; drop the displayed
// counts; accept an obsolete facet response after a catalog invalidation.
func TestFilterBarFacetInvalidationDropsLateReply(t *testing.T) {
	type read struct {
		ctx   context.Context
		req   api.GetFilterValuesRequest
		reply chan api.GetFilterValuesResult
	}
	reads := make(chan read, 4)
	queue := make(chan func(), 16)
	service := filterbarTestAPI{facets: func(ctx context.Context, req api.GetFilterValuesRequest) (api.GetFilterValuesResult, error) {
		handle := read{ctx, req, make(chan api.GetFilterValuesResult, 1)}
		reads <- handle
		select {
		case result := <-handle.reply:
			return result, nil
		case <-t.Context().Done():
			return api.GetFilterValuesResult{}, t.Context().Err()
		}
	}}
	model := NewModel(t.Context(), service, func(f func()) { queue <- f })
	filter := api.Filter{Version: api.FilterVersion, Rating: &api.RatingFilter{Op: api.RatingEQ, Value: 4}, Flag: []api.Flag{api.FlagReject}, Source: &api.FilterSource{Folder: &api.FolderRef{Root: "public", Path: "north", Recursive: true}}}
	model.SetQuery(filter, nil)
	values := ui.NewSignalFunc([]api.FilterValue(nil), filterbarEqual)
	view := ui.NewTester(func() {
		filterbarFacets(model, api.FacetCamera, values)
		filterbarFacetButtons(values, func(s string) string { return s }, func(string) {})
	}, 320, 200)
	defer view.Close()
	next := func() read {
		t.Helper()
		select {
		case call := <-reads:
			return call
		case <-time.After(3 * time.Second):
			t.Fatal("facet read missing")
		}
		return read{}
	}
	finish := func() {
		t.Helper()
		select {
		case f := <-queue:
			f()
			view.Frame()
		case <-time.After(3 * time.Second):
			t.Fatal("facet reply missing")
		}
	}
	old := next()
	model.HandleEvents(client.EventUpdate{State: client.Connecting, Kinds: map[api.ChangeKind]bool{api.ChangeTag: true}})
	view.Frame()
	current := next()
	for _, request := range []api.GetFilterValuesRequest{old.req, current.req} {
		if !reflect.DeepEqual(request, api.GetFilterValuesRequest{Field: api.FacetCamera, Filter: filter}) {
			t.Fatalf("facet request: %#v", request)
		}
	}
	if old.ctx.Err() != context.Canceled {
		t.Fatal("old facet context was not canceled")
	}
	current.reply <- api.GetFilterValuesResult{Values: []api.FilterValue{{Value: "Camera D", Count: 13}, {Value: "Camera M", Count: 28}}}
	finish()
	old.reply <- api.GetFilterValuesResult{Values: []api.FilterValue{{Value: "Old camera", Count: 97}}}
	finish()
	if !view.HasExactText("Camera D (13)") || !view.HasExactText("Camera M (28)") || view.HasText("Old camera") {
		t.Fatal(view.Texts())
	}
}

// Mutation: strip a valid source, pass a smart collection as its own source,
// or send a manual collection action instead of a smart filter definition.
func TestFilterBarSaveSmartCollectionSource(t *testing.T) {
	filter := api.Filter{Version: api.FilterVersion, Lens: []string{"20 mm", "85 mm"}, Edited: new(false)}
	var request api.UpdateCollectionRequest
	service := filterbarTestAPI{saved: &request, collections: []api.Collection{{ID: 17, Kind: api.CollectionKindManual}, {ID: 19, Kind: api.CollectionKindSmart}}}
	for _, source := range []*api.FilterSource{nil, {Folder: &api.FolderRef{Root: "generated", Path: "two", Recursive: true}}, {CollectionID: new(int64(17))}} {
		filter.Source = source
		result, err := filterbarSave(t.Context(), service, filter, "Field study")
		if err != nil || result.ID != 583 || result.Name != "Field study" {
			t.Fatalf("save result %+v, %v", result, err)
		}
		want := api.UpdateCollectionRequest{Action: api.CollectionActionCreate, Name: "Field study", Kind: api.CollectionKindSmart, Filter: &filter}
		if !reflect.DeepEqual(request, want) {
			t.Fatalf("request %+v, want %+v", request, want)
		}
	}
	request = api.UpdateCollectionRequest{}
	filter.Source = &api.FilterSource{CollectionID: new(int64(19))}
	if _, err := filterbarSave(t.Context(), service, filter, "Invalid source"); err == nil || !strings.Contains(err.Error(), "manual collection") || request.Filter != nil {
		t.Fatalf("nested smart source not refused: request %+v, error %v", request, err)
	}
}

// Mutation: map a control to the wrong predicate, swap a bound, discard a
// numeric zero or boolean false, or replace (rather than append) a facet.
func TestFilterBarPhaseOneFieldControls(t *testing.T) {
	baseline := api.Filter{Version: api.FilterVersion, Source: &api.FilterSource{Folder: &api.FolderRef{Root: "test", Path: "trip"}}}
	for _, tc := range []struct {
		field  string
		facets []api.FilterValue
		clicks []string
		inputs [][2]string
		want   func(*api.Filter)
	}{
		{field: api.FacetRating, facets: []api.FilterValue{{Value: 0, Count: 7}}, clicks: []string{"0 (7)"}, want: func(f *api.Filter) { f.Rating = &api.RatingFilter{Op: api.RatingGTE, Value: 0} }},
		{field: api.FacetFlag, facets: []api.FilterValue{{Value: "pick", Count: 4}, {Value: "reject", Count: 8}}, clicks: []string{"pick (4)", "reject (8)"}, want: func(f *api.Filter) { f.Flag = []api.Flag{api.FlagPick, api.FlagReject} }},
		{field: api.FacetColorLabel, facets: []api.FilterValue{{Value: "purple", Count: 6}, {Value: "none", Count: 9}}, clicks: []string{"purple (6)", "none (9)"}, want: func(f *api.Filter) { f.ColorLabel = []api.ColorLabel{api.ColorPurple, api.ColorNone} }},
		{field: api.FacetEdited, facets: []api.FilterValue{{Value: false, Count: 15}, {Value: true, Count: 2}}, clicks: []string{"Unedited (15)"}, want: func(f *api.Filter) { f.Edited = new(false) }},
		{field: api.FacetCaptured, inputs: [][2]string{{"From (YYYY-MM-DD)", "2026-12-03"}, {"To (YYYY-MM-DD)", "2026-12-19"}}, want: func(f *api.Filter) { f.Captured = &api.CaptureDateRange{From: "2026-12-03", To: "2026-12-19"} }},
		{field: api.FacetCamera, facets: []api.FilterValue{{Value: "Camera 52", Count: 14}}, clicks: []string{"Camera 52 (14)"}, want: func(f *api.Filter) { f.Camera = []string{"Camera 52"} }},
		{field: api.FacetLens, facets: []api.FilterValue{{Value: "Lens 11", Count: 19}}, clicks: []string{"Lens 11 (19)"}, want: func(f *api.Filter) { f.Lens = []string{"Lens 11"} }},
		{field: api.FacetISO, inputs: [][2]string{{"ISO min", "125"}, {"ISO max", "640"}}, want: func(f *api.Filter) { f.ISO = &api.NumberRange[int]{Min: new(125), Max: new(640)} }},
		{field: api.FacetAperture, inputs: [][2]string{{"Aperture min", "2.8"}, {"Aperture max", "8.5"}}, want: func(f *api.Filter) { f.Aperture = &api.NumberRange[float64]{Min: new(2.8), Max: new(8.5)} }},
		{field: api.FacetShutterSeconds, inputs: [][2]string{{"Shutter (seconds) max", "0.004"}}, want: func(f *api.Filter) { f.ShutterSeconds = &api.NumberRange[float64]{Max: new(0.004)} }},
		{field: api.FacetFocalMM, inputs: [][2]string{{"Focal length (mm) min", "23.5"}, {"Focal length (mm) max", "67.3"}}, want: func(f *api.Filter) { f.FocalMM = &api.NumberRange[float64]{Min: new(23.5), Max: new(67.3)} }},
		{field: api.FacetOrientation, facets: []api.FilterValue{{Value: "portrait", Count: 23}}, clicks: []string{"portrait (23)"}, want: func(f *api.Filter) { f.Orientation = []string{"portrait"} }},
		{field: api.FacetTag, facets: []api.FilterValue{{Value: "field-work", Count: 31}}, clicks: []string{"field-work (31)"}, want: func(f *api.Filter) { f.Tag = []string{"field-work"} }},
		{field: api.FacetLocation, facets: []api.FilterValue{{Value: "server", Count: 21}, {Value: "laptop", Count: 13}}, want: func(f *api.Filter) {
			f.Location = &api.LocationFilter{On: []string{"laptop"}, NotOn: []string{"server"}}
		}},
	} {
		t.Run(tc.field, func(t *testing.T) {
			queue := make(chan func(), 8)
			model := NewModel(t.Context(), fakeClient{}, func(f func()) { queue <- f })
			model.SetQuery(baseline, nil)
			editor := &filterbarEditor{model: model, draft: ui.NewSignalFunc(baseline, filterbarEqual), paused: ui.NewSignal(false), disabled: map[string]*ui.Signal[bool]{}, problem: ui.NewSignal("")}
			fields := filterbarFields()
			index := slices.IndexFunc(fields, func(field filterbarField) bool { return field.key == tc.field })
			for _, field := range fields {
				editor.disabled[field.key] = ui.NewSignal(false)
			}
			view := ui.NewTester(func() {
				ui.Column().Children(func() { fields[index].controls(editor, ui.NewSignalFunc(tc.facets, filterbarEqual)) })
			}, 420, 480)
			defer view.Close()
			defer func() {
				if editor.timer != nil {
					editor.timer.Stop()
				}
			}()
			for _, label := range tc.clicks {
				if err := view.Click(label); err != nil {
					t.Fatal(err)
				}
			}
			for _, input := range tc.inputs {
				if err := view.Click(input[0]); err != nil {
					t.Fatal(err)
				}
				view.Type(input[1])
			}
			if tc.field == api.FacetLocation {
				if err := view.Click("laptop (13)"); err != nil {
					t.Fatal(err)
				}
				first, ok := view.Find("server (21)")
				if !ok {
					t.Fatal(view.Texts())
				}
				// The second row has the same value/count and a distinct Not on heading.
				heading, ok := view.Find("Not on")
				if !ok || heading.Y <= first.Y {
					t.Fatalf("location layout: %v, %v", first, heading)
				}
				view.ClickAt(ui.Point{X: first.X + first.W/2, Y: heading.Y + heading.H + first.H/2})
			}
			editor.apply()
			want := baseline
			tc.want(&want)
			if got := model.Snapshot().Filter; !reflect.DeepEqual(got, want) {
				t.Fatalf("query: %#v; want %#v", got, want)
			}
		})
	}
}

// Mutation: changing sort clears predicates/source, reverses the wrong
// direction, or sends the old sort field after a new field is picked.
func TestFilterBarSortKeepsCurrentQuery(t *testing.T) {
	model := NewModel(t.Context(), fakeClient{}, func(func()) {})
	filter := api.Filter{Version: api.FilterVersion, Flag: []api.Flag{api.FlagPick}, Source: &api.FilterSource{Folder: &api.FolderRef{Root: "generated", Path: "south"}}}
	model.SetQuery(filter, nil)
	view := ui.NewTester(func() { FilterBar(model) }, 420, 640)
	defer view.Close()
	for _, label := range []string{"Filters", "Sort by", "File name", "Sort direction: Ascending"} {
		if err := view.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	state := model.Snapshot()
	if state.Sort == nil || *state.Sort != (api.Sort{By: api.SortFileName, Desc: true}) || !reflect.DeepEqual(state.Filter, filter) {
		t.Fatalf("sort=%+v filter=%#v", state.Sort, state.Filter)
	}
}
