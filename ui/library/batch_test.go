package library

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/client"
)

func TestBatchCapturedTargetsAndContinuation(t *testing.T) {
	ids := make([]int64, 1001)
	for i := range ids {
		ids[i] = int64(i + 1)
	}
	var calls int
	result, err := batchExecute(context.Background(), nil, api.Target{PhotoIDs: ids}, false, func(_ context.Context, _ API, target api.Target, _ bool, operation *int64) (client.ActionResult, error) {
		calls++
		if calls == 1 && (!reflect.DeepEqual(target.PhotoIDs, ids[:1000]) || operation != nil) {
			t.Fatalf("first request: %v %v", len(target.PhotoIDs), operation)
		}
		if calls == 2 && (!reflect.DeepEqual(target.PhotoIDs, ids[1000:]) || operation == nil || *operation != 42) {
			t.Fatalf("continuation: %v %v", target.PhotoIDs, operation)
		}
		return client.ActionResult{Batch: &api.BatchResult{OperationID: 42, Applied: len(target.PhotoIDs)}}, nil
	})
	if err != nil || calls != 2 || result.result.Applied != 1001 || result.result.OperationID != 42 {
		t.Fatalf("%d %+v %v", calls, result, err)
	}
}

func TestBatchFolderTargetPreservesScope(t *testing.T) {
	for _, recursive := range []bool{false, true} {
		folder := api.FolderRef{Root: "test", Path: "shoot", Recursive: recursive}
		target := batchFolderTarget(folder, api.Filter{Version: 1, Source: &api.FilterSource{Folder: &folder}, Flag: []api.Flag{api.FlagPick}}, true)
		if target.Folder == nil || *target.Folder != folder || target.Filter == nil || target.Filter.Source != nil || !reflect.DeepEqual(target.Filter.Flag, []api.Flag{api.FlagPick}) || target.PhotoIDs != nil {
			t.Fatalf("recursive=%v: %+v", recursive, target)
		}
	}
}

type batchHistoryAPI struct {
	API
	called api.UndoOperationRequest
}

func (*batchHistoryAPI) Owns(event api.ChangeEvent) bool { return event.ClientID == "mine" }
func (*batchHistoryAPI) ListOperations(context.Context, int64, int) (api.ListOperationsResult, error) {
	return api.ListOperationsResult{Operations: []api.Operation{{ID: 60, ClientID: "other", State: "undone"}, {ID: 59, ClientID: "mine", State: "undone"}, {ID: 58, ClientID: "mine", State: "undone"}}}, nil
}
func (a *batchHistoryAPI) UndoOperation(_ context.Context, request api.UndoOperationRequest) (api.BatchResult, error) {
	a.called = request
	return api.BatchResult{OperationID: request.UndoOperationID, Skipped: 1, Items: []api.BatchItem{{PhotoID: 7, Status: "skipped", Reason: "changed elsewhere: rating"}}}, nil
}
func (*batchHistoryAPI) GetPhotoSummaries(_ context.Context, request api.GetPhotoSummariesRequest) (api.GetPhotoSummariesResult, error) {
	return api.GetPhotoSummariesResult{Photos: []api.PhotoSummary{{PhotoID: request.PhotoIDs[0], FileName: "changed.arw"}}}, nil
}

// Mutation: choose the newest operation instead of the last undone operation,
// or discard the server's conflict reason.
func TestBatchRedoPrefersLastUndoneAndShowsConflict(t *testing.T) {
	a := new(batchHistoryAPI)
	out, err := batchReverse(t.Context(), a, true, 58)
	if err != nil || a.called.UndoOperationID != 58 || !a.called.Redo || out.result.Skipped != 1 || !reflect.DeepEqual(out.result.Items, []api.BatchItem{{PhotoID: 7, Status: "skipped", Reason: "changed elsewhere: rating"}}) {
		t.Fatalf("%+v %+v %v", a.called, out, err)
	}
}

type batchTesterAPI struct {
	batchHistoryAPI
	writes    chan api.UpdatePhotosRequest
	reversals chan api.UndoOperationRequest
}

func (*batchTesterAPI) ListCollections(context.Context) (api.ListCollectionsResult, error) {
	return api.ListCollectionsResult{}, nil
}
func (a *batchTesterAPI) UpdatePhotos(_ context.Context, request api.UpdatePhotosRequest, _ int) (client.ActionResult, error) {
	a.writes <- request
	if request.DryRun {
		return client.ActionResult{Preview: &api.TargetPreview{Count: 3, FileNames: []string{"a.arw", "b.arw", "c.arw"}}}, nil
	}
	return client.ActionResult{Batch: &api.BatchResult{OperationID: 63, Applied: len(request.Target.PhotoIDs)}}, nil
}
func (a *batchTesterAPI) ListOperations(context.Context, int64, int) (api.ListOperationsResult, error) {
	return api.ListOperationsResult{Operations: []api.Operation{{ID: 63, ClientID: "mine", State: "applied"}, {ID: 61, ClientID: "mine", State: "undone"}}}, nil
}
func (a *batchTesterAPI) UndoOperation(ctx context.Context, request api.UndoOperationRequest) (api.BatchResult, error) {
	a.reversals <- request
	return a.batchHistoryAPI.UndoOperation(ctx, request)
}

// Mutation: apply the folder without a preview or drop its recursive and
// narrowing switches in the write; wire either keyboard binding incorrectly.
func TestBatchFolderConfirmationAndKeyboardUndoRedo(t *testing.T) {
	for _, recursive := range []bool{false, true} {
		t.Run(fmt.Sprintf("recursive=%t", recursive), func(t *testing.T) { testBatchFolderConfirmationAndKeyboardUndoRedo(t, recursive) })
	}
}

func testBatchFolderConfirmationAndKeyboardUndoRedo(t *testing.T, recursive bool) {
	callbacks := make(chan func(), 20)
	service := &batchTesterAPI{writes: make(chan api.UpdatePhotosRequest, 4), reversals: make(chan api.UndoOperationRequest, 4)}
	model := NewModel(t.Context(), service, func(f func()) { callbacks <- f })
	ref := api.FolderRef{Root: "generated", Path: "week"}
	model.state.Set(State{Loaded: true, QueryRevision: 8, Filter: api.Filter{Version: 1, Source: &api.FilterSource{Folder: &ref}, Flag: []api.Flag{api.FlagReject}}})
	view := ui.NewTester(func() { Batch(model) }, 900, 570)
	defer view.Close()
	click := func(name string) {
		t.Helper()
		if err := view.Click(name); err != nil {
			t.Fatalf("%s: %v; %v", name, err, view.Texts())
		}
	}
	nextWrite := func() api.UpdatePhotosRequest {
		t.Helper()
		select {
		case req := <-service.writes:
			return req
		case <-time.After(time.Second):
			t.Fatal("missing write")
			return api.UpdatePhotosRequest{}
		}
	}
	click("Batch actions")
	click("Target folder")
	if recursive {
		click("Include subfolders")
	}
	click("Set rating")
	before := nextWrite()
	detailsTestWait(t, view, callbacks, "Affect 3 photos?")
	click("Apply batch")
	write := nextWrite()
	for _, req := range []api.UpdatePhotosRequest{before, write} {
		if req.Target.Folder == nil || *req.Target.Folder != (api.FolderRef{Root: "generated", Path: "week", Recursive: recursive}) || req.Target.Filter == nil || req.Target.Filter.Source != nil || !reflect.DeepEqual(req.Target.Filter.Flag, []api.Flag{api.FlagReject}) || req.Rating == nil || *req.Rating != 0 {
			t.Fatalf("wrong request: %+v", req)
		}
	}
	if !before.DryRun || write.DryRun || write.Target.MaxPhotos == nil || *write.Target.MaxPhotos != 3 {
		t.Fatalf("preview=%+v apply=%+v", before, write)
	}
	detailsTestWait(t, view, callbacks, "0 applied · 0 skipped · 0 failed")
	for _, mods := range []ui.Modifiers{ui.Cmd, ui.Cmd | ui.Shift} {
		view.Key(mods, ui.KeyZ)
		select {
		case req := <-service.reversals:
			if req.UndoOperationID != 63 || req.Redo != (mods != ui.Cmd) {
				t.Fatalf("wrong undo/redo: %+v", req)
			}
		case <-time.After(time.Second):
			t.Fatal("missing undo/redo")
		}
		detailsTestWait(t, view, callbacks, "0 applied · 1 skipped · 0 failed")
	}
}

// Mutation: stop polling after queue admission, or omit the final outcome page.
func TestBatchWaitFollowsQueuedJobAndReadsLastPage(t *testing.T) {
	var offsets []int
	service := detailsTestWrites{job: func(request api.GetJobRequest) (api.Job, error) {
		if request.JobID != 95 {
			t.Fatalf("wrong job request: %+v", request)
		}
		offsets = append(offsets, request.Offset)
		if len(offsets) == 1 {
			return api.Job{ID: 95, Type: "target_batch", State: api.JobQueued}, nil
		}
		result := api.BatchResult{OperationID: 71, Applied: 500, Failed: 1}
		if request.Offset == 0 {
			result.Items = make([]api.BatchItem, api.JobResultPageSize)
			for i := range result.Items {
				result.Items[i] = api.BatchItem{PhotoID: int64(i + 1), Status: "applied"}
			}
		} else {
			result.Items = []api.BatchItem{{PhotoID: 501, Status: "failed", Reason: "photo unavailable"}}
		}
		data, err := json.Marshal(result)
		return api.Job{ID: 95, Type: "target_batch", State: api.JobSucceeded, Result: data}, err
	}}
	got, err := batchWait(t.Context(), service, 95)
	if err != nil || got == nil || got.OperationID != 71 || got.Applied != 500 || got.Failed != 1 || len(got.Items) != 501 || got.Items[500] != (api.BatchItem{PhotoID: 501, Status: "failed", Reason: "photo unavailable"}) || !reflect.DeepEqual(offsets, []int{0, 0, 500}) {
		t.Fatalf("unexpected result: %+v offsets=%v err=%v", got, offsets, err)
	}
}

func TestBatchContinuesAfterFailedChunk(t *testing.T) {
	ids := make([]int64, 2*api.MaxExplicitTargetPhotos+1)
	for i := range ids {
		ids[i] = int64(i + 1)
	}
	calls := 0
	out, _ := batchExecute(t.Context(), nil, api.Target{PhotoIDs: ids}, false, func(_ context.Context, _ API, target api.Target, _ bool, operation *int64) (client.ActionResult, error) {
		calls++
		if calls == 2 {
			return client.ActionResult{}, errors.New("chunk unavailable")
		}
		if calls == 3 && (operation == nil || *operation != 42) {
			t.Fatalf("continuation = %v", operation)
		}
		return client.ActionResult{Batch: &api.BatchResult{OperationID: 42, Applied: len(target.PhotoIDs)}}, nil
	})
	if calls != 3 || out.result.Applied != api.MaxExplicitTargetPhotos+1 || out.result.Failed != api.MaxExplicitTargetPhotos || len(out.result.Items) != api.MaxExplicitTargetPhotos {
		t.Fatalf("calls=%d applied=%d failed=%d rows=%d", calls, out.result.Applied, out.result.Failed, len(out.result.Items))
	}
	for i, item := range out.result.Items {
		want := api.BatchItem{PhotoID: ids[api.MaxExplicitTargetPhotos+i], Status: "failed", Reason: "chunk unavailable"}
		if item != want {
			t.Fatalf("row %d = %+v, want %+v", i, item, want)
		}
	}
}

func TestBatchHistoryOffersAgentAndSystemNotOtherUI(t *testing.T) {
	owner := new(batchHistoryAPI)
	for _, tc := range []struct {
		source, id string
		want       bool
	}{
		{"mcp", "", true}, {"system", "", true}, {"web", "mine", true}, {"desktop", "other", false},
	} {
		if got := batchCanReverse(owner, api.Operation{Source: tc.source, ClientID: tc.id}); got != tc.want {
			t.Fatalf("%s %s reversible=%v", tc.source, tc.id, got)
		}
	}
}

type batchCullingAPI struct {
	*cullingTestService
	reversals chan api.UndoOperationRequest
}

func (*batchCullingAPI) Owns(event api.ChangeEvent) bool { return event.ClientID == "mine" }
func (*batchCullingAPI) ListOperations(context.Context, int64, int) (api.ListOperationsResult, error) {
	return api.ListOperationsResult{Operations: []api.Operation{{ID: 91, ClientID: "mine", State: "applied"}}}, nil
}
func (s *batchCullingAPI) UndoOperation(_ context.Context, request api.UndoOperationRequest) (api.BatchResult, error) {
	s.reversals <- request
	return api.BatchResult{OperationID: request.UndoOperationID, Applied: 1}, nil
}

func TestBatchUndoWaitsForCullingAndNewCullingEndsRedo(t *testing.T) {
	h := newSearchHarness(t)
	s := &batchCullingAPI{cullingTestService: &cullingTestService{fakeClient: fakeClient{searchPhotos: h.serveSearch}, calls: make(chan cullingTestCall, 2), photos: make(map[int64]api.PhotoSummary)}, reversals: make(chan api.UndoOperationRequest, 2)}
	h.model.api = s
	h.loaded()
	h.model.SetSelection(nil, 91)
	var keys GridOptions
	view := ui.NewTester(func() {
		keys = Culling(h.model)
		ui.Column().Children(func() {
			Batch(h.model)
			ui.TextInput(ui.NewSignal("")).Label("Text edit")
		})
	}, 900, 570)
	defer view.Close()
	key := func(k ui.Key) cullingTestCall {
		t.Helper()
		if !keys.CullingKey(ui.KeyEvent{Key: k}) {
			t.Fatal("unhandled culling key")
		}
		select {
		case call := <-s.calls:
			return call
		case <-h.ctx.Done():
			t.Fatal("no culling write")
			return cullingTestCall{}
		}
	}
	call := key(ui.Key5)
	if err := view.Click("Text edit"); err != nil {
		t.Fatal(err)
	}
	view.Key(ui.Cmd, ui.KeyZ)
	if err := view.Click("Undo"); err != nil {
		t.Fatal(err)
	}
	select {
	case reversed := <-s.reversals:
		t.Fatalf("undo ran before queued edit: %+v", reversed)
	case <-time.After(30 * time.Millisecond):
	}
	cullingTestReplyBatch(call, 91, 0)
	h.run()
	select {
	case request := <-s.reversals:
		if request.UndoOperationID != 91 || request.Redo {
			t.Fatal(request)
		}
	case <-h.ctx.Done():
		t.Fatal("no undo after write")
	}
	h.run()
	call = key(ui.Key3)
	cullingTestReplyBatch(call, 92, 0)
	h.run()
	if err := view.Click("Redo"); err != nil {
		t.Fatal(err)
	}
	view.Frame()
	if !view.HasText("no operations to redo") {
		t.Fatalf("redo survived new edit: %v", view.Texts())
	}
}

func TestBatchMountedFlagLabelAndTagDirections(t *testing.T) {
	callbacks := make(chan func(), 20)
	service := &batchTesterAPI{writes: make(chan api.UpdatePhotosRequest, 4)}
	model := NewModel(t.Context(), service, func(f func()) { callbacks <- f })
	model.state.Set(State{Loaded: true, Selection: map[int64]bool{7: true, 13: true}})
	view := ui.NewTester(func() { Batch(model) }, 1120, 720)
	defer view.Close()
	click := func(label string) {
		t.Helper()
		if err := view.Click(label); err != nil {
			t.Fatalf("%s: %v %v", label, err, view.Texts())
		}
	}
	click("Batch actions")
	for _, tc := range []struct {
		button string
		want   api.UpdatePhotosRequest
	}{
		{"Set flag", api.UpdatePhotosRequest{Flag: new(api.FlagPick)}},
		{"Set label", api.UpdatePhotosRequest{ColorLabel: new(api.ColorNone)}},
		{"Add tag", api.UpdatePhotosRequest{AddTags: []string{"proof"}}},
		{"Remove tag", api.UpdatePhotosRequest{RemoveTags: []string{"proof"}}},
	} {
		t.Run(tc.button, func(t *testing.T) {
			if tc.button == "Add tag" {
				click("Tag name")
				view.Type("proof")
			}
			click(tc.button)
			select {
			case got := <-service.writes:
				tc.want.Target.PhotoIDs = []int64{7, 13}
				if !reflect.DeepEqual(got, tc.want) {
					t.Fatalf("got %+v want %+v", got, tc.want)
				}
			case <-time.After(time.Second):
				t.Fatal("missing write")
			}
			detailsTestWait(t, view, callbacks, "2 applied · 0 skipped · 0 failed")
		})
	}
}

func TestBatchFolderConfirmationRejectsNewQuery(t *testing.T) {
	callbacks := make(chan func(), 20)
	service := &batchTesterAPI{writes: make(chan api.UpdatePhotosRequest, 4)}
	model := NewModel(t.Context(), service, func(f func()) { callbacks <- f })
	filter := api.Filter{Version: api.FilterVersion, Source: &api.FilterSource{Folder: &api.FolderRef{Root: "generated", Path: "shoot"}}}
	model.state.Set(State{Loaded: true, Filter: filter})
	view := ui.NewTester(func() { Batch(model) }, 900, 570)
	defer view.Close()
	click := func(label string) {
		t.Helper()
		if err := view.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	click("Batch actions")
	click("Target folder")
	click("Set rating")
	select {
	case req := <-service.writes:
		if req.Target.Folder == nil || req.Target.Folder.Recursive || !req.DryRun {
			t.Fatalf("nonrecursive preview = %+v", req)
		}
	case <-time.After(time.Second):
		t.Fatal("missing preview")
	}
	detailsTestWait(t, view, callbacks, "Affect 3 photos?")
	point, ok := view.Find("Apply batch")
	if !ok {
		t.Fatal("missing confirmation")
	}
	model.SetQuery(api.Filter{Version: api.FilterVersion}, nil)
	view.Frame()
	view.ClickAt(ui.Point{X: point.X + 5, Y: point.Y + 5})
	if view.HasText("Affect 3 photos?") {
		t.Fatal("stale confirmation visible")
	}
	select {
	case got := <-service.writes:
		t.Fatalf("stale confirmation wrote %+v", got)
	case <-time.After(30 * time.Millisecond):
	}
}

type batchRemovalAPI struct {
	API
	offsets []int
}

func (a *batchRemovalAPI) UpdatePhotos(_ context.Context, req api.UpdatePhotosRequest, offset int) (client.ActionResult, error) {
	a.offsets = append(a.offsets, offset)
	if !req.DryRun || req.Target.Folder == nil || req.Target.Folder.Path != "shoot" {
		return client.ActionResult{}, errors.New("incorrect dry run")
	}
	ids := []int64{15, 19}
	if offset == 2 {
		ids = []int64{77}
	}
	return client.ActionResult{Preview: &api.TargetPreview{Count: 3, PhotoIDs: ids}}, nil
}
func TestBatchFolderRemovalCapturesEveryPreviewPage(t *testing.T) {
	a := new(batchRemovalAPI)
	result, err := batchPreviewRemoval(t.Context(), a, api.Target{Folder: &api.FolderRef{Root: "generated", Path: "shoot"}})
	if err != nil || result.Preview == nil || result.Preview.Count != 3 || !reflect.DeepEqual(result.Preview.PhotoIDs, []int64{15, 19, 77}) || !reflect.DeepEqual(a.offsets, []int{0, 2}) {
		t.Fatalf("preview=%+v offsets=%v err=%v", result.Preview, a.offsets, err)
	}
}

type batchSummaryAPI struct {
	API
	requests chan []int64
}

func (a batchSummaryAPI) GetPhotoSummaries(_ context.Context, request api.GetPhotoSummariesRequest) (api.GetPhotoSummariesResult, error) {
	a.requests <- request.PhotoIDs
	var photos []api.PhotoSummary
	for _, id := range request.PhotoIDs {
		photos = append(photos, api.PhotoSummary{PhotoID: id, FileName: fmt.Sprintf("generated-%d.arw", id)})
	}
	return api.GetPhotoSummariesResult{Photos: photos}, nil
}

func TestBatchResultsReadMountedFailuresFirst(t *testing.T) {
	requests := make(chan []int64, 4)
	callbacks := make(chan func(), 4)
	model := NewModel(t.Context(), batchSummaryAPI{requests: requests}, func(f func()) { callbacks <- f })
	items := make([]api.BatchItem, 400)
	for i := range items {
		items[i] = api.BatchItem{PhotoID: int64(i + 1), Status: "applied"}
	}
	items[399].Status, items[399].Reason = "failed", "not available"
	out := batchOutcome{result: api.BatchResult{Applied: 399, Failed: 1, Items: items}}
	view := ui.NewTester(func() { batchOutcomeView(model, out, func() {}) }, 700, 320)
	defer view.Close()
	view.Advance(2 * time.Millisecond)
	detailsTestWait(t, view, callbacks, "generated-400.arw: failed — not available")
	select {
	case ids := <-requests:
		if len(ids) < 2 || len(ids) > 12 || !slices.Contains(ids, int64(400)) || slices.Contains(ids, int64(200)) {
			t.Fatalf("mounted names request=%v", ids)
		}
	case <-time.After(time.Second):
		t.Fatal("missing summary batch")
	}
	fail, ok := view.Find("generated-400.arw: failed — not available")
	applied, otherOK := view.Find("generated-1.arw: applied")
	if !ok || !otherOK || fail.Y >= applied.Y {
		t.Fatalf("failed row not before applied row: %v %v", fail, applied)
	}
}

// Mutation: call target(model.State()) inside Batch's disabled() closure or
// ignore Loaded / false-only selection entries.
func TestBatchDisabledZeroAllocAndExactTarget(t *testing.T) {
	largeSel := make(map[int64]bool, 20_000)
	for i := int64(1); i <= 20_000; i++ {
		largeSel[i] = true
	}
	largeState := State{Loaded: true, Selection: largeSel}
	if !batchHasTarget(largeState, false) {
		t.Fatal("expected large selection to have target")
	}
	if allocs := testing.AllocsPerRun(50, func() {
		if !batchHasTarget(largeState, false) {
			t.Fatal("unexpected false")
		}
	}); allocs != 0 {
		t.Fatalf("batchHasTarget allocated %.1f times per call, want 0", allocs)
	}

	for _, tc := range []struct {
		name       string
		state      State
		folderMode bool
		want       bool
	}{
		{"empty_selection", State{Loaded: true, Selection: map[int64]bool{}}, false, false},
		{"false_only_selection", State{Loaded: true, Selection: map[int64]bool{1: false, 2: false}}, false, false},
		{"unloaded_query", State{Loaded: false, Selection: map[int64]bool{1: true}}, false, false},
		{"loaded_with_true", State{Loaded: true, Selection: map[int64]bool{1: false, 2: true}}, false, true},
		{"folder_mode_without_loaded", State{Loaded: false, Filter: api.Filter{Source: &api.FilterSource{Folder: &api.FolderRef{Root: "r", Path: "."}}}}, true, true},
	} {
		if got := batchHasTarget(tc.state, tc.folderMode); got != tc.want {
			t.Errorf("%s: batchHasTarget=%v, want %v", tc.name, got, tc.want)
		}
	}

	callbacks := make(chan func(), 20)
	service := &batchTesterAPI{writes: make(chan api.UpdatePhotosRequest, 4), reversals: make(chan api.UndoOperationRequest, 4)}
	model := NewModel(t.Context(), service, func(f func()) { callbacks <- f })
	model.state.Set(State{Loaded: true, QueryRevision: 1})
	view := ui.NewTester(func() { Batch(model) }, 900, 570)
	defer view.Close()

	if err := view.Click("Batch actions"); err != nil {
		t.Fatalf("expand batch actions: %v", err)
	}
	view.Frame()

	assertDisabled := func(label string, s State) {
		t.Helper()
		model.state.Set(s)
		view.Frame()
		_ = view.Click("Set rating")
		view.Frame()
		select {
		case req := <-service.writes:
			t.Fatalf("%s: expected Set rating disabled, got write %+v", label, req)
		default:
		}
	}

	assertDisabled("empty selection", State{Loaded: true, QueryRevision: 1, Selection: map[int64]bool{}})
	assertDisabled("false-only selection", State{Loaded: true, QueryRevision: 1, Selection: map[int64]bool{4: false, 9: false}})
	assertDisabled("unloaded query", State{Loaded: false, QueryRevision: 1, Selection: map[int64]bool{5: true, 2: true}})

	// Loaded selection with true entries enables Set rating and start() sends exact sorted IDs.
	model.state.Set(State{Loaded: true, QueryRevision: 1, Selection: map[int64]bool{5: true, 2: true, 9: false}})
	view.Frame()
	if err := view.Click("Set rating"); err != nil {
		t.Fatalf("click enabled Set rating: %v", err)
	}
	select {
	case req := <-service.writes:
		if !slices.Equal(req.Target.PhotoIDs, []int64{2, 5}) {
			t.Fatalf("start() sent PhotoIDs=%v, want [2 5]", req.Target.PhotoIDs)
		}
	case <-time.After(time.Second):
		t.Fatal("expected Set rating write")
	}
	for len(callbacks) > 0 {
		(<-callbacks)()
		view.Frame()
	}

	// With 20,000 selected photos and Batch actions open, updating state must not
	// allocate a 20,000-element target slice (160 KiB per button) in disabled().
	model.state.Set(State{Loaded: true, QueryRevision: 2, Selection: largeSel, ActiveID: 1})
	view.Frame()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	s := model.Snapshot()
	s.ActiveID = 2
	model.state.Set(s)
	view.Frame()
	runtime.ReadMemStats(&after)
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated >= 160_000 {
		t.Fatalf("frame with 20,000 selected allocated %d bytes (>= 160000); disabled() must not build target slice", allocated)
	}
}

type batchChangingPreviewAPI struct {
	API
	pages map[int]api.TargetPreview
}

func (a batchChangingPreviewAPI) UpdatePhotos(_ context.Context, _ api.UpdatePhotosRequest, offset int) (client.ActionResult, error) {
	p := a.pages[offset]
	return client.ActionResult{Preview: &p}, nil
}

// Mutation UIL-05: skip folder-change count consistency check across multi-page removal preview.
func TestBatchPreviewRemovalRejectsFolderCountChange(t *testing.T) {
	service := batchChangingPreviewAPI{
		pages: map[int]api.TargetPreview{
			0: {Count: 3, PhotoIDs: []int64{1, 2}, FileNames: []string{"a.arw", "b.arw"}},
			2: {Count: 2, PhotoIDs: []int64{3}, FileNames: []string{"c.arw"}},
		},
	}
	_, err := batchPreviewRemoval(t.Context(), service, api.Target{Folder: &api.FolderRef{Root: "photos", Path: "."}})
	if err == nil || !strings.Contains(err.Error(), "folder changed during preview") {
		t.Fatalf("batchPreviewRemoval err = %v, want folder changed during preview", err)
	}
}
