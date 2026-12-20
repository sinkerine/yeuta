package library

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/client"
)

type cullingTestCall struct {
	request api.UpdatePhotosRequest
	reply   chan cullingTestReply
}

type cullingTestReply struct {
	result client.ActionResult
	err    error
}

type cullingTestService struct {
	fakeClient
	calls        chan cullingTestCall
	mu           sync.Mutex
	photos       map[int64]api.PhotoSummary
	summaryReads int
}

func (s *cullingTestService) UpdatePhotos(ctx context.Context, req api.UpdatePhotosRequest, offset int) (client.ActionResult, error) {
	if offset != 0 || req.DryRun || req.Target.Folder != nil || req.Target.Filter != nil {
		return client.ActionResult{}, fmt.Errorf("unexpected culling request: %+v, offset %d", req, offset)
	}
	call := cullingTestCall{request: req, reply: make(chan cullingTestReply, 1)}
	select {
	case s.calls <- call:
	case <-ctx.Done():
		return client.ActionResult{}, ctx.Err()
	}
	select {
	case response := <-call.reply:
		s.mu.Lock()
		defer s.mu.Unlock()
		if response.result.Batch != nil {
			for _, item := range response.result.Batch.Items {
				if item.Status != "applied" {
					continue
				}
				p := s.summary(item.PhotoID)
				p.Revision++
				if req.Rating != nil {
					p.Rating = *req.Rating
				}
				if req.Flag != nil {
					p.Flag = *req.Flag
				}
				if req.ColorLabel != nil {
					p.ColorLabel = *req.ColorLabel
				}
				s.photos[p.PhotoID] = p
			}
		}
		return response.result, response.err
	case <-ctx.Done():
		return client.ActionResult{}, ctx.Err()
	}
}

func (s *cullingTestService) summary(id int64) api.PhotoSummary {
	if p, ok := s.photos[id]; ok {
		return p
	}
	return api.PhotoSummary{PhotoID: id, Revision: 1, Rating: 2, Flag: api.FlagNone, ColorLabel: api.ColorNone}
}

func (s *cullingTestService) GetPhotoSummaries(_ context.Context, req api.GetPhotoSummariesRequest) (api.GetPhotoSummariesResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.summaryReads++
	var result api.GetPhotoSummariesResult
	if len(req.PhotoIDs) > api.MaxPhotoSummaries {
		return result, errors.New("summary limit exceeded")
	}
	for _, id := range req.PhotoIDs {
		result.Photos = append(result.Photos, s.summary(id))
	}
	return result, nil
}

func (*cullingTestService) GetThumbnail(context.Context, api.GetThumbnailRequest) (api.GetThumbnailResult, error) {
	return api.GetThumbnailResult{}, api.Error{Code: api.NotFound}
}

func (*cullingTestService) GetFilterValues(context.Context, api.GetFilterValuesRequest) (api.GetFilterValuesResult, error) {
	return api.GetFilterValuesResult{}, nil
}

type cullingTestHarness struct {
	*searchHarness
	service *cullingTestService
	view    *ui.Tester
	options GridOptions
}

func cullingTestMount(t *testing.T, grid bool) *cullingTestHarness {
	h := newSearchHarness(t)
	h.dispatches = make(chan func(), 1024)
	s := &cullingTestService{fakeClient: fakeClient{searchPhotos: h.serveSearch}, calls: make(chan cullingTestCall, 32), photos: make(map[int64]api.PhotoSummary)}
	h.model.api = s
	c := &cullingTestHarness{searchHarness: h, service: s}
	c.view = ui.NewTester(func() {
		c.options = Culling(h.model)
		if !grid {
			return
		}
		ui.Column().Style(style.Height(style.Fill)).Children(func() {
			FilterBar(h.model)
			text := ui.NewSignal("")
			ui.TextInput(text).Label("Other text field")
			GridWithOptions(h.model, c.options)
		})
	}, 740, 500)
	t.Cleanup(c.view.Close)
	return c
}

func (h *cullingTestHarness) key(mods ui.Modifiers, key ui.Key, handled bool) {
	h.t.Helper()
	if h.options.CullingKey == nil || h.options.CullingKey(ui.KeyEvent{Mods: mods, Key: key}) != handled {
		h.t.Fatalf("key %v mods %v: want handled=%v", key, mods, handled)
	}
}

func (h *cullingTestHarness) call(ids ...int64) cullingTestCall {
	h.t.Helper()
	select {
	case call := <-h.service.calls:
		if !slices.Equal(call.request.Target.PhotoIDs, ids) {
			h.t.Fatalf("targets=%v, want %v", call.request.Target.PhotoIDs, ids)
		}
		return call
	case <-h.ctx.Done():
		h.t.Fatal("no write")
		return cullingTestCall{}
	}
}

func (h *cullingTestHarness) expect(id int64, rating int, flag api.Flag, label api.ColorLabel) {
	h.t.Helper()
	base := api.PhotoSummary{PhotoID: id, Revision: 1, Rating: 2, Flag: api.FlagNone, ColorLabel: api.ColorNone}
	got := h.options.culling.overlay(base, 0)
	if got.PhotoID != id || got.Rating != rating || got.Flag != flag || got.ColorLabel != label {
		h.t.Fatalf("photo %d got %+v; want rating=%d flag=%q label=%q", id, got, rating, flag, label)
	}
}

func cullingTestReplyBatch(call cullingTestCall, op int64, failed int64) {
	batch := &api.BatchResult{OperationID: op}
	for _, id := range call.request.Target.PhotoIDs {
		if id == failed {
			batch.Failed++
			batch.Items = append(batch.Items, api.BatchItem{PhotoID: id, Status: "failed", Reason: "generated denial"})
		} else {
			batch.Applied++
			batch.Items = append(batch.Items, api.BatchItem{PhotoID: id, Status: "applied"})
		}
	}
	call.reply <- cullingTestReply{result: client.ActionResult{Batch: batch}}
}

func TestCullingKeyMapsExactValues(t *testing.T) {
	// Mutation: mis-map any key or send unrelated fields in the same update.
	for _, tc := range []struct {
		key    ui.Key
		rating *int
		flag   *api.Flag
		label  *api.ColorLabel
	}{
		{key: ui.Key0, rating: new(0)}, {key: ui.Key1, rating: new(1)}, {key: ui.Key2, rating: new(2)},
		{key: ui.Key3, rating: new(3)}, {key: ui.Key4, rating: new(4)}, {key: ui.Key5, rating: new(5)},
		{key: ui.KeyP, flag: new(api.FlagPick)}, {key: ui.KeyX, flag: new(api.FlagReject)}, {key: ui.KeyU, flag: new(api.FlagNone)},
		{key: ui.Key6, label: new(api.ColorRed)}, {key: ui.Key7, label: new(api.ColorYellow)}, {key: ui.Key8, label: new(api.ColorGreen)},
		{key: ui.Key9, label: new(api.ColorBlue)}, {key: ui.KeyV, label: new(api.ColorPurple)}, {key: ui.KeyC, label: new(api.ColorNone)},
	} {
		t.Run(fmt.Sprint(tc.key), func(t *testing.T) {
			h := cullingTestMount(t, false)
			h.loaded()
			h.model.SetSelection(nil, 63)
			h.key(0, tc.key, true)
			rating, flag, label := 2, api.FlagNone, api.ColorNone
			if tc.rating != nil {
				rating = *tc.rating
			}
			if tc.flag != nil {
				flag = *tc.flag
			}
			if tc.label != nil {
				label = *tc.label
			}
			h.expect(63, rating, flag, label)
			req := h.call(63).request
			if !cullingTestEqual(req.Rating, tc.rating) || !cullingTestEqual(req.Flag, tc.flag) || !cullingTestEqual(req.ColorLabel, tc.label) {
				t.Fatalf("unexpected key patch: %+v", req)
			}
		})
	}
}

func cullingTestEqual[T comparable](a, b *T) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

func TestCullingQueuesLatestPerPhotoAndRollsBackOnlyFailures(t *testing.T) {
	// Mutations: include the active outsider, coalesce queued edits, clear a
	// newer pending field on an old failure, or revert a successful batch item.
	h := cullingTestMount(t, false)
	h.loaded()
	h.model.SetSelection(map[int64]bool{27: true, 91: true}, 63)
	h.key(0, ui.Key5, true)
	first := h.call(91, 27)
	h.expect(63, 2, api.FlagNone, api.ColorNone)
	h.expect(27, 5, api.FlagNone, api.ColorNone)
	h.model.SetSelection(nil, 91)
	h.key(0, ui.Key4, true)
	h.key(0, ui.KeyP, true)
	h.expect(91, 4, api.FlagPick, api.ColorNone)
	cullingTestReplyBatch(first, 34, 91)
	h.run()
	h.expect(27, 5, api.FlagNone, api.ColorNone)
	h.expect(91, 4, api.FlagPick, api.ColorNone)
	second := h.call(91)
	if second.request.Rating == nil || *second.request.Rating != 4 {
		t.Fatal(second.request)
	}
	second.reply <- cullingTestReply{err: errors.New("write unavailable")}
	h.run()
	h.expect(91, 2, api.FlagPick, api.ColorNone)
	third := h.call(91)
	if third.request.Flag == nil || *third.request.Flag != api.FlagPick {
		t.Fatal(third.request)
	}
	cullingTestReplyBatch(third, 35, 0)
	h.run()
	h.expect(91, 2, api.FlagPick, api.ColorNone)
	h.view.Frame()
	if text := strings.Join(h.view.Texts(), " "); !strings.Contains(text, "generated denial") || !strings.Contains(text, "write unavailable") {
		t.Fatal(text)
	}
	got := h.options.culling.overlay(api.PhotoSummary{PhotoID: 27, Revision: 4, Rating: 3, Flag: api.FlagReject, ColorLabel: api.ColorBlue}, 2)
	if got.Rating != 3 || got.Flag != api.FlagReject || got.ColorLabel != api.ColorBlue {
		t.Fatalf("later server change masked: %+v", got)
	}
}

func TestCullingOverLimitKeepsOneOperation(t *testing.T) {
	// Mutation: truncate the explicit target or allocate a separate journal operation per chunk.
	h := cullingTestMount(t, false)
	ids := make([]int64, api.MaxExplicitTargetPhotos+3)
	selected := make(map[int64]bool, len(ids))
	for i := range ids {
		ids[i] = int64(i + 1)
		selected[ids[i]] = true
	}
	s := h.model.Snapshot()
	s.Loaded, s.OrderedIDs, s.Selection, s.ActiveID = true, ids, selected, 1
	h.model.state.Set(s)
	h.key(0, ui.KeyX, true)
	h.expect(ids[len(ids)-1], 2, api.FlagReject, api.ColorNone)
	first := h.call(ids[:api.MaxExplicitTargetPhotos]...)
	if first.request.OperationID != nil {
		t.Fatal(first.request.OperationID)
	}
	cullingTestReplyBatch(first, 94, 0)
	second := h.call(ids[api.MaxExplicitTargetPhotos:]...)
	if second.request.OperationID == nil || *second.request.OperationID != 94 || second.request.Flag == nil || *second.request.Flag != api.FlagReject {
		t.Fatal(second.request)
	}
	cullingTestReplyBatch(second, 94, ids[len(ids)-1])
	h.run()
	h.expect(ids[0], 2, api.FlagReject, api.ColorNone)
	h.expect(ids[len(ids)-2], 2, api.FlagReject, api.ColorNone)
	h.expect(ids[len(ids)-1], 2, api.FlagNone, api.ColorNone)
}

func TestCullingDoesNotStealKeysFromTextFields(t *testing.T) {
	// Mutation: install culling bindings at window scope instead of grid focus.
	h := cullingTestMount(t, true)
	h.loaded()
	h.view.Frame()
	if err := h.view.Click("Filters"); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"Search photos", "Other text field"} {
		if err := h.view.Focus(field); err != nil {
			t.Fatal(err)
		}
		h.view.Type("5px")
		h.view.Key(0, ui.Key5)
		h.expect(91, 2, api.FlagNone, api.ColorNone)
		h.expect(27, 2, api.FlagNone, api.ColorNone)
	}
	if err := h.view.Focus("Photo grid"); err != nil {
		t.Fatal(err)
	}
	h.view.Key(0, ui.Key5)
	h.expect(91, 5, api.FlagNone, api.ColorNone)
	call := h.call(91, 27)
	cullingTestReplyBatch(call, 61, 0)
}

func TestCullingOwnPhotoRefetchKeepsDeepGridPosition(t *testing.T) {
	// Mutations: omit the hold for one/both targets or discard it on the SSE
	// refresh rather than on movement or explicit filter reapplication.
	for _, multiple := range []bool{false, true} {
		t.Run(fmt.Sprintf("multiple=%v", multiple), func(t *testing.T) {
			h := cullingTestMount(t, true)
			ids := make([]int64, 300)
			for i := range ids {
				ids[i] = int64(i + 1)
			}
			loaded := h.model.Snapshot()
			loaded.Connection, loaded.Loaded = client.Connected, true
			loaded.Filter.Rating = &api.RatingFilter{Op: api.RatingEQ, Value: 2}
			loaded.OrderedIDs, loaded.Total = ids, len(ids)
			h.model.state.Set(loaded)
			h.view.Frame()
			h.view.Scroll(selectionTestPoint(t, h.view, 2), 0, 9500)
			var active int64
			var bounds ui.Rect
			for _, id := range ids[100:230] {
				if box, ok := h.view.Find(fmt.Sprintf("Photo %d", id)); ok && box.Y >= 150 && box.Y+box.H < 500 {
					active, bounds = id, box
					break
				}
			}
			if active == 0 {
				t.Fatal("no deep visible cell")
			}
			targets := []int64{active}
			if multiple {
				targets = append(targets, active+1)
			}
			selected := make(map[int64]bool)
			for _, id := range targets {
				selected[id] = true
			}
			h.model.SetSelection(selected, active)
			if err := h.view.Focus("Photo grid"); err != nil {
				t.Fatal(err)
			}
			h.key(0, ui.Key5, true)
			call := h.call(targets...)
			cullingTestReplyBatch(call, 81, 0)
			h.model.HandleEvents(client.EventUpdate{State: client.Connected, Own: true, Kinds: map[api.ChangeKind]bool{api.ChangePhoto: true}})
			q := h.search()
			if q.query.Filter.Rating == nil || *q.query.Filter.Rating != *loaded.Filter.Rating {
				t.Fatalf("refetch changed filter: %+v", q.query)
			}
			matches := slices.DeleteFunc(slices.Clone(ids), func(id int64) bool { return selected[id] })
			h.part(q, 0, len(matches), matches...)
			q.responses <- func(func(api.PhotoSearchPart) error) (bool, error) { return true, nil }
			for h.model.Snapshot().Searching {
				h.run()
			}
			h.searchHarness.expect(true, false, len(matches), ids, selected, active)
			h.view.Frame()
			if box, ok := h.view.Find(fmt.Sprintf("Photo %d", active)); !ok || box != bounds {
				t.Fatalf("deep cell moved during refetch: %+v -> %+v (mounted=%v)", bounds, box, ok)
			}
			if multiple {
				h.model.SetQuery(loaded.Filter, nil)
				q = h.search()
				h.part(q, 0, len(matches), matches...)
				q.responses <- func(func(api.PhotoSearchPart) error) (bool, error) { return true, nil }
				for h.model.Snapshot().Searching {
					h.run()
				}
				h.searchHarness.expect(true, false, len(matches), matches, nil, 0)
			} else {
				h.model.SetSelection(map[int64]bool{active + 1: true}, active+1)
				h.searchHarness.expect(true, false, len(matches), matches, map[int64]bool{active + 1: true}, active+1)
			}
		})
	}
}

func TestCullingOverlayWaitsForPostWriteSummary(t *testing.T) {
	// Mutation: remove the overlay on the HTTP reply or when an older row
	// happens to have the same value as the last queued edit.
	h := cullingTestMount(t, false)
	h.loaded()
	h.model.SetSelection(nil, 91)
	h.key(ui.Cmd, ui.Key5, false)
	h.key(0, ui.KeyA, false)
	h.key(0, ui.Key5, true)
	first := h.call(91)
	h.key(0, ui.Key2, true)
	cullingTestReplyBatch(first, 91, 0)
	h.run()
	second := h.call(91)
	if second.request.Rating == nil || *second.request.Rating != 2 {
		t.Fatal(second.request)
	}
	cullingTestReplyBatch(second, 92, 0)
	h.run()
	for _, stale := range []api.PhotoSummary{
		{PhotoID: 91, Revision: 1, Rating: 2, Flag: api.FlagNone},
		{PhotoID: 91, Revision: 2, Rating: 5, Flag: api.FlagNone},
	} {
		if got := h.options.culling.overlay(stale, 0); got.Rating != 2 || got.Flag != api.FlagNone {
			t.Fatalf("stale grid summary overrode pending value: %+v", got)
		}
	}
	// Even the first successful follow-up read can contain a newer client edit.
	fresh := api.PhotoSummary{PhotoID: 91, Revision: 4, Rating: 3, Flag: api.FlagNone}
	if got := h.options.culling.overlay(fresh, 2); got != fresh {
		t.Fatalf("confirmed summary = %+v", got)
	}
	fresh.Revision, fresh.Rating = 5, 4
	if got := h.options.culling.overlay(fresh, 2); got != fresh {
		t.Fatalf("remote summary = %+v", got)
	}
}

func TestCullingFocusedGridAcceptsKeysDuringAndAfterFailedRefetch(t *testing.T) {
	// Mutation: keep an extra Searching/SearchError guard on the focused key path.
	h := cullingTestMount(t, true)
	h.loaded()
	h.view.Frame()
	if err := h.view.Focus("Photo grid"); err != nil {
		t.Fatal(err)
	}
	h.model.HandleEvents(client.EventUpdate{State: client.Connected, Own: true, Kinds: map[api.ChangeKind]bool{api.ChangePhoto: true}})
	q := h.search()
	h.view.Key(0, ui.Key4)
	h.expect(91, 4, api.FlagNone, api.ColorNone)
	first := h.call(91, 27)
	if first.request.Rating == nil || *first.request.Rating != 4 {
		t.Fatal(first.request)
	}
	q.responses <- func(func(api.PhotoSearchPart) error) (bool, error) { return true, errors.New("refetch failed") }
	for h.model.Snapshot().Searching {
		h.run()
	}
	h.view.Key(0, ui.Key5)
	h.expect(91, 5, api.FlagNone, api.ColorNone)
	h.expect(27, 5, api.FlagNone, api.ColorNone)
	cullingTestReplyBatch(first, 101, 0)
	var second cullingTestCall
	waiting := true
	for waiting {
		select {
		case second = <-h.service.calls:
			waiting = false
		case dispatch := <-h.dispatches:
			dispatch()
		case <-h.ctx.Done():
			t.Fatal("no second write after failed refetch")
		}
	}
	if !slices.Equal(second.request.Target.PhotoIDs, []int64{91, 27}) || second.request.Rating == nil || *second.request.Rating != 5 {
		t.Fatal(second.request)
	}
	cullingTestReplyBatch(second, 102, 0)
}

func TestCullingDoesNotReadOffscreenSummaries(t *testing.T) {
	h := cullingTestMount(t, false)
	h.loaded()
	h.model.SetSelection(nil, 91)
	h.key(0, ui.Key5, true)
	cullingTestReplyBatch(h.call(91), 41, 0)
	h.run()
	if h.service.summaryReads != 0 {
		t.Fatalf("culling issued %d summary reads without a grid", h.service.summaryReads)
	}
}

func TestGridStatusKeepsHeldPhotosWithoutEmptyNotice(t *testing.T) {
	filter := api.Filter{Version: api.FilterVersion, Flag: []api.Flag{api.FlagPick}}
	state := State{Loaded: true, Filter: filter, OrderedIDs: []int64{91}}
	if status := gridStatus(state); status != "" {
		t.Fatalf("held photo with zero server matches displayed %q", status)
	}
	state.OrderedIDs = nil
	if status := gridStatus(state); status != "No photos match the current filter" {
		t.Fatalf("empty filter displayed %q", status)
	}
}

func TestCullingShowsRatingBeforeFirstSummary(t *testing.T) {
	h := cullingTestMount(t, true)
	h.loaded()
	h.model.SetSelection(nil, 91)
	h.view.Frame()
	// No async read response has been dispatched to the grid.
	if h.view.HasText("2 ★") {
		t.Fatal("server summary already visible")
	}
	h.key(0, ui.Key5, true)
	call := h.call(91)
	h.view.Frame()
	if !h.view.HasText("5 ★") {
		t.Fatalf("optimistic rating missing: %v", h.view.Texts())
	}
	cullingTestReplyBatch(call, 41, 0)
}

// Mutation UIL-02: do not release culling hold for failed photos.
func TestCullingFailedEditReleasesHold(t *testing.T) {
	h := cullingTestMount(t, false)
	h.loaded()
	h.model.SetSelection(nil, 91)
	h.key(0, ui.Key5, true)
	call := h.call(91)

	// Background refetch removes photo 91 from the server's matching set while it is held.
	h.model.HandleEvents(client.EventUpdate{State: client.Connected, Own: true, Kinds: map[api.ChangeKind]bool{api.ChangePhoto: true}})
	q := h.search()
	q.responses <- func(part func(api.PhotoSearchPart) error) (bool, error) {
		return true, part(api.PhotoSearchPart{Total: 2, PhotoIDs: []int64{27, 63}})
	}
	for h.model.Snapshot().Searching {
		h.run()
	}
	if !slices.Contains(h.model.Snapshot().OrderedIDs, int64(91)) {
		t.Fatalf("expected photo 91 to be held while edit is in flight; OrderedIDs=%v", h.model.Snapshot().OrderedIDs)
	}

	// Failing the edit must release photo 91 from the culling hold.
	cullingTestReplyBatch(call, 55, 91)
	h.run()
	if slices.Contains(h.model.Snapshot().OrderedIDs, int64(91)) {
		t.Fatalf("failed photo 91 stayed stuck in OrderedIDs=%v after failure", h.model.Snapshot().OrderedIDs)
	}
}
