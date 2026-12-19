package library

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/client"
)

type searchRequest struct {
	query     api.SearchPhotosRequest
	responses chan func(func(api.PhotoSearchPart) error) (bool, error)
}

type searchHarness struct {
	t          *testing.T
	ctx        context.Context
	model      *Model
	requests   chan searchRequest
	dispatches chan func()
}

func newSearchHarness(t *testing.T) *searchHarness {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	t.Cleanup(cancel)
	h := &searchHarness{t: t, ctx: ctx, requests: make(chan searchRequest, 2), dispatches: make(chan func(), 8)}
	h.model = NewModel(ctx, &fakeClient{searchPhotos: h.serveSearch}, func(fn func()) { h.dispatches <- fn })
	return h
}

func (h *searchHarness) serveSearch(ctx context.Context, query api.SearchPhotosRequest, receive func(api.PhotoSearchPart) error) error {
	req := searchRequest{query: query, responses: make(chan func(func(api.PhotoSearchPart) error) (bool, error))}
	select {
	case h.requests <- req:
	case <-ctx.Done():
		return ctx.Err()
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case step := <-req.responses:
			if finished, err := step(receive); finished || err != nil {
				return err
			}
		}
	}
}

func (h *searchHarness) search() searchRequest {
	h.t.Helper()
	select {
	case req := <-h.requests:
		return req
	case <-h.ctx.Done():
		h.t.Fatal("no search")
		return searchRequest{}
	}
}
func (h *searchHarness) run() {
	h.t.Helper()
	select {
	case apply := <-h.dispatches:
		apply()
	case <-h.ctx.Done():
		h.t.Fatal("no UI dispatch")
	}
}
func (h *searchHarness) drain() {
	for {
		select {
		case apply := <-h.dispatches:
			apply()
		default:
			return
		}
	}
}
func (h *searchHarness) part(req searchRequest, offset, total int, ids ...int64) {
	h.t.Helper()
	received := make(chan struct{})
	step := func(receive func(api.PhotoSearchPart) error) (bool, error) {
		defer close(received)
		return false, receive(api.PhotoSearchPart{Offset: offset, Total: total, PhotoIDs: ids})
	}
	select {
	case req.responses <- step:
	case <-h.ctx.Done():
		h.t.Fatal("search did not take part")
	}
	select {
	case <-received:
	case <-h.ctx.Done():
		h.t.Fatal("search did not deliver part")
	}
	h.drain()
}
func (h *searchHarness) finish(req searchRequest, err error) {
	h.t.Helper()
	select {
	case req.responses <- func(func(api.PhotoSearchPart) error) (bool, error) { return true, err }:
	case <-h.ctx.Done():
		h.t.Fatal("search did not finish")
	}
	h.run()
}
func (h *searchHarness) connect() searchRequest {
	h.model.HandleEvents(client.EventUpdate{State: client.Connected, Refetch: true})
	return h.search()
}
func (h *searchHarness) loaded() {
	q := h.connect()
	h.part(q, 0, 4, 91, 17)
	h.part(q, 2, 4, 63, 27)
	h.finish(q, nil)
	h.model.SetSelection(map[int64]bool{91: true, 27: true}, 91)
	h.expect(true, false, 4, []int64{91, 17, 63, 27}, map[int64]bool{91: true, 27: true}, 91)
}
func (h *searchHarness) expect(loaded, searching bool, total int, ids []int64, selection map[int64]bool, active int64) {
	h.t.Helper()
	s := h.model.Snapshot()
	if s.Loaded != loaded || s.Searching != searching || s.Total != total || !slices.Equal(s.OrderedIDs, ids) || !maps.Equal(s.Selection, selection) || s.ActiveID != active {
		h.t.Fatalf("snapshot = %+v; want loaded=%v searching=%v total=%d ids=%v selection=%v active=%d", s, loaded, searching, total, ids, selection, active)
	}
}
func TestRefreshSwapsCompleteLoadedList(t *testing.T) {
	h := newSearchHarness(t)
	h.loaded()
	q := h.connect()
	h.part(q, 0, 3, 27, 63)
	h.expect(true, true, 4, []int64{91, 17, 63, 27}, map[int64]bool{91: true, 27: true}, 91)
	h.model.SetSelection(map[int64]bool{63: true, 91: true}, 63)
	h.part(q, 2, 3, 52)
	h.expect(true, true, 4, []int64{91, 17, 63, 27}, map[int64]bool{63: true, 91: true}, 63)
	h.finish(q, nil)
	h.expect(true, false, 3, []int64{27, 63, 52}, map[int64]bool{63: true}, 63)
}

func TestRefreshFailureKeepsCompleteLoadedList(t *testing.T) {
	h := newSearchHarness(t)
	h.loaded()
	q := h.connect()
	h.part(q, 0, 9, 36)
	h.finish(q, errors.New("response was cut off"))
	h.expect(true, false, 4, []int64{91, 17, 63, 27}, map[int64]bool{91: true, 27: true}, 91)
	if got := h.model.Snapshot().SearchError; got != "response was cut off" {
		t.Fatalf("search error = %q", got)
	}
}

// Mutations: block actions on a loaded refresh or its failure; allow a streamed new query.
func TestCanTargetSelectionUsesCompleteQueryAcrossRefetch(t *testing.T) {
	h := newSearchHarness(t)
	h.loaded()
	h.model.HandleEvents(client.EventUpdate{State: client.Connected, Own: true, Kinds: map[api.ChangeKind]bool{api.ChangePhoto: true}})
	q := h.search()
	h.part(q, 0, 1, 17)
	if s := h.model.Snapshot(); !s.CanTargetSelection() || !s.Searching || s.ActiveID != 91 || !s.Selection[27] {
		t.Errorf("loaded refetch target = %+v", s)
	}
	h.finish(q, errors.New("late stream failure"))
	if s := h.model.Snapshot(); !s.CanTargetSelection() || s.SearchError != "late stream failure" || s.ActiveID != 91 || !s.Selection[27] {
		t.Errorf("failed refetch target = %+v", s)
	}
	h.model.SetQuery(api.Filter{Version: api.FilterVersion, Flag: []api.Flag{api.FlagPick}}, nil)
	q = h.search()
	h.part(q, 0, 2, 91)
	if s := h.model.Snapshot(); s.CanTargetSelection() || !s.Searching || !slices.Equal(s.OrderedIDs, []int64{91}) {
		t.Errorf("partial new query = %+v", s)
	}
	h.finish(q, errors.New("new query failed"))
	if s := h.model.Snapshot(); s.CanTargetSelection() || s.SearchError != "new query failed" {
		t.Errorf("failed new query = %+v", s)
	}
}

func TestRefreshDisconnectKeepsCompleteListUntilReconnectResult(t *testing.T) {
	h := newSearchHarness(t)
	h.loaded()
	q := h.connect()
	h.part(q, 0, 5, 36)
	h.model.HandleEvents(client.EventUpdate{State: client.Reconnecting})
	h.run() // canceled search completion is stale
	h.expect(true, false, 4, []int64{91, 17, 63, 27}, map[int64]bool{91: true, 27: true}, 91)
	retry := h.connect()
	h.part(retry, 0, 2, 17)
	h.expect(true, true, 4, []int64{91, 17, 63, 27}, map[int64]bool{91: true, 27: true}, 91)
	h.part(retry, 1, 2, 27)
	h.finish(retry, nil)
	h.expect(true, false, 2, []int64{17, 27}, map[int64]bool{27: true}, 0)
}

func TestSetQueryDuringRefreshDiscardsStaleCompletionAndStreamsNewQuery(t *testing.T) {
	h := newSearchHarness(t)
	h.loaded()
	old := h.connect()
	h.part(old, 0, 8, 36)
	// Queue a completed obsolete result without running its UI completion yet.
	h.part(old, 1, 8, 38, 39, 40, 41, 42, 43, 44)
	select {
	case old.responses <- func(func(api.PhotoSearchPart) error) (bool, error) { return true, nil }:
	case <-h.ctx.Done():
		t.Fatal("old search did not finish")
	}
	sort := api.Sort{By: api.SortRating, Desc: true}
	filter := api.Filter{Version: api.FilterVersion, Flag: []api.Flag{api.FlagPick}}
	h.model.SetQuery(filter, &sort)
	fresh := h.search()
	h.run()
	if !slices.Equal(fresh.query.Filter.Flag, filter.Flag) || fresh.query.Sort == nil || *fresh.query.Sort != sort {
		t.Fatalf("new query = %+v", fresh.query)
	}
	h.expect(false, true, 0, nil, map[int64]bool{91: true, 27: true}, 91)
	h.part(fresh, 0, 2, 27)
	h.expect(false, true, 2, []int64{27}, map[int64]bool{91: true, 27: true}, 91)
	h.part(fresh, 1, 2, 31)
	h.finish(fresh, nil)
	h.expect(true, false, 2, []int64{27, 31}, map[int64]bool{27: true}, 0)
}

func TestInterruptedFirstSearchIsReplacedOnRetry(t *testing.T) {
	h := newSearchHarness(t)
	first := h.connect()
	h.part(first, 0, 5, 36, 22)
	h.finish(first, errors.New("truncated first search"))
	h.expect(false, false, 5, []int64{36, 22}, nil, 0)
	retry := h.connect()
	h.expect(false, true, 0, nil, nil, 0)
	h.part(retry, 0, 3, 88)
	h.expect(false, true, 3, []int64{88}, nil, 0)
	h.part(retry, 1, 3, 91, 92)
	h.finish(retry, nil)
	h.expect(true, false, 3, []int64{88, 91, 92}, nil, 0)
}

func TestRefreshStreamsAndPreservesInvalidationDuringSearch(t *testing.T) {
	h := newSearchHarness(t)
	q := h.connect()
	if q.query.Filter.Version != api.FilterVersion {
		t.Fatalf("filter version=%d", q.query.Filter.Version)
	}
	h.part(q, 0, 3, 91, 17)
	h.expect(false, true, 3, []int64{91, 17}, nil, 0)
	h.part(q, 2, 3, 63)
	h.model.SetSelection(map[int64]bool{91: true, 17: true}, 91)
	h.model.HandleEvents(client.EventUpdate{State: client.Connected, Remote: true, Kinds: map[api.ChangeKind]bool{api.ChangePhoto: true}})
	h.finish(q, nil)
	again := h.search()
	h.part(again, 0, 2, 63, 17)
	h.finish(again, nil)
	h.expect(true, false, 2, []int64{63, 17}, map[int64]bool{17: true}, 0)
}

func TestStartActionDeliversTypedResultAndErrorOnDispatch(t *testing.T) {
	h := newSearchHarness(t)
	called := false
	failure := errors.New("tag update conflict")
	StartAction(h.model, func(ctx context.Context, service API) (api.UpdateTagResult, error) {
		if ctx != h.ctx || service != h.model.API() {
			return api.UpdateTagResult{}, errors.New("wrong context or API")
		}
		return api.UpdateTagResult{Count: 27}, failure
	}, func(result api.UpdateTagResult, err error) {
		called = true
		if result.Count != 27 || err != failure {
			t.Fatalf("tag result %+v, error %v", result, err)
		}
	})
	if called {
		t.Fatal("completion ran before dispatch")
	}
	h.run()
	if !called {
		t.Fatal("dispatch did not run completion")
	}
	StartAction(h.model, func(context.Context, API) (client.ActionResult, error) {
		return client.ActionResult{Queued: &api.QueuedBatch{JobID: 74, OperationID: 35, Count: 19}}, nil
	}, func(result client.ActionResult, err error) {
		if err != nil || result.Queued == nil || *result.Queued != (api.QueuedBatch{JobID: 74, OperationID: 35, Count: 19}) {
			t.Fatalf("batch result %+v, error %v", result.Queued, err)
		}
	})
	h.run()
}

func TestLibraryAPIExposesLaneCalls(t *testing.T) {
	// The shared contract must let lanes use these methods without asserting *client.Client.
	var service API = (*client.Client)(nil)
	_ = []any{service.UpdatePhotos, service.UpdateLibraryFolder, service.ReloadEquipment,
		service.CancelJob, service.ListTags, service.UpdateTag, service.ListCollections,
		service.ListOperations, service.UndoOperation, service.CreateUpload}
}

func TestCullingHoldSurvivesOwnPhotoRefetchUntilActivePhotoChanges(t *testing.T) {
	h := newSearchHarness(t)
	h.loaded()
	h.model.HoldCullingPhotos([]int64{91, 27})
	h.model.HandleEvents(client.EventUpdate{State: client.Connected, Own: true, Kinds: map[api.ChangeKind]bool{api.ChangePhoto: true}})
	q := h.search()
	h.part(q, 0, 2, 17, 63)
	h.finish(q, nil)
	h.expect(true, false, 2, []int64{91, 17, 63, 27}, map[int64]bool{91: true, 27: true}, 91)
	h.model.SetSelection(map[int64]bool{63: true}, 63)
	h.expect(true, false, 2, []int64{17, 63}, map[int64]bool{63: true}, 63)
}

func TestCullingHoldRollbackDropsOnlyFailedTargets(t *testing.T) {
	h := newSearchHarness(t)
	h.loaded()
	h.model.HoldCullingPhotos([]int64{91})
	rollback := h.model.HoldCullingPhotos([]int64{91, 27})
	q := h.connect()
	h.part(q, 0, 2, 17, 63)
	h.finish(q, nil)
	rollback([]int64{91, 27})
	h.expect(true, false, 2, []int64{91, 17, 63}, map[int64]bool{91: true}, 91)
}

func TestThumbnailInvalidationSurvivesLaterMetadataUpdate(t *testing.T) {
	h := newSearchHarness(t)
	h.loaded()
	before := h.model.Snapshot().ThumbnailInvalidation
	h.model.HandleEvents(client.EventUpdate{State: client.Connected, ThumbnailMayHaveChanged: true, Kinds: map[api.ChangeKind]bool{api.ChangePhoto: true}})
	h.model.HandleEvents(client.EventUpdate{State: client.Connected, Kinds: map[api.ChangeKind]bool{api.ChangePhoto: true}})
	if got := h.model.Snapshot().ThumbnailInvalidation; got != before+1 {
		t.Fatalf("thumbnail revision=%d, want %d", got, before+1)
	}
}
