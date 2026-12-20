package library

import (
	"bytes"
	"container/list"
	"context"
	"image"
	"image/jpeg"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/sinkerine/yeuta/api"
)

func TestGridVirtualizes100000AndShowsEmptyStates(t *testing.T) {
	model, tester := selectionTestGrid(t, 100000)
	at := selectionTestPoint(t, tester, 11)
	if _, ok := tester.Find("Photo 300008"); ok {
		t.Fatal("mounted the last photo at startup")
	}
	tester.Scroll(at, 0, 1152)
	if _, ok := tester.Find("Photo 11"); ok {
		t.Fatal("first photo remained visible after scrolling")
	}
	s := model.Snapshot()
	s.OrderedIDs, s.Total = nil, 0
	model.state.Set(s)
	tester.Frame()
	if !tester.HasExactText("No photos in the library") {
		t.Fatal(tester.Texts())
	}
	s.Filter.Flag = []api.Flag{api.FlagPick}
	model.state.Set(s)
	tester.Frame()
	if !tester.HasExactText("No photos match the current filter") {
		t.Fatal(tester.Texts())
	}
	s.Searching, s.Loaded = true, false
	model.state.Set(s)
	tester.Frame()
	if !tester.HasExactText("Loading photos…") {
		t.Fatal(tester.Texts())
	}
	s.Searching, s.SearchError = false, "test search error"
	model.state.Set(s)
	tester.Frame()
	if !tester.HasExactText("Could not load photos: test search error") {
		t.Fatal(tester.Texts())
	}
}

type gridTestReads struct {
	fakeClient
	summaries chan api.GetPhotoSummariesRequest
	thumbs    chan api.GetThumbnailRequest
}

func (f gridTestReads) GetPhotoSummaries(_ context.Context, req api.GetPhotoSummariesRequest) (api.GetPhotoSummariesResult, error) {
	f.summaries <- req
	var result api.GetPhotoSummariesResult
	for _, id := range req.PhotoIDs {
		result.Photos = append(result.Photos, api.PhotoSummary{PhotoID: id, Rating: 4, Flag: api.FlagPick, ColorLabel: "blue"})
	}
	return result, nil
}

func (f gridTestReads) GetThumbnail(_ context.Context, req api.GetThumbnailRequest) (api.GetThumbnailResult, error) {
	f.thumbs <- req
	return api.GetThumbnailResult{}, api.Error{Code: api.NotFound, Message: "test missing preview"}
}

func TestGridLoadsVisibleMetadataAndMissingPreview(t *testing.T) {
	reads := gridTestReads{summaries: make(chan api.GetPhotoSummariesRequest, 300), thumbs: make(chan api.GetThumbnailRequest, 300)}
	callbacks := make(chan func(), 300)
	model := NewModel(t.Context(), reads, func(f func()) { callbacks <- f })
	s := model.Snapshot()
	s.Loaded, s.Total = true, 100000
	for i := range s.Total {
		s.OrderedIDs = append(s.OrderedIDs, int64(11+3*i))
	}
	model.state.Set(s)
	tester := ui.NewTester(func() { Grid(model) }, 680, 460)
	defer tester.Close()
	if !tester.HasExactText("Loading preview…") {
		t.Fatalf("missing loading placeholder: %v", tester.Texts())
	}
	timeout := time.After(2 * time.Second)
	seenSummary, seenThumb := false, false
	for !seenSummary || !seenThumb || !tester.HasExactText("4 ★ · pick · blue") || !tester.HasExactText("No preview") {
		tester.Advance(20 * time.Millisecond)
		select {
		case r := <-reads.summaries:
			if len(r.PhotoIDs) < 2 || len(r.PhotoIDs) > api.MaxPhotoSummaries {
				t.Fatalf("bad batch: %v", r.PhotoIDs)
			}
			for _, id := range r.PhotoIDs {
				if id > 170 {
					t.Fatalf("read offscreen summary %d", id)
				}
				seenSummary = seenSummary || id == 11
			}
		case r := <-reads.thumbs:
			if r.PhotoID > 170 {
				t.Fatalf("read offscreen thumbnail %d", r.PhotoID)
			}
			seenThumb = seenThumb || r.PhotoID == 11
		case f := <-callbacks:
			f()
			tester.Frame()
		case <-timeout:
			t.Fatalf("summary=%t thumb=%t texts=%v", seenSummary, seenThumb, tester.Texts())
		}
	}
}

func TestGridKeepsViewportDuringAtomicRefetch(t *testing.T) {
	model, tester := selectionTestGrid(t, 100000)
	first := selectionTestPoint(t, tester, 11)
	tester.Scroll(first, 0, 720)
	target := selectionTestPoint(t, tester, 56)
	s := model.Snapshot()
	s.Searching = true
	model.state.Set(s)
	tester.Frame()
	s.Searching = false
	s.OrderedIDs = slices.Clone(s.OrderedIDs)
	s.Invalidation++
	model.state.Set(s)
	tester.Frame()
	if at := selectionTestPoint(t, tester, 56); at != target {
		t.Fatalf("refetch moved photo 56 from %+v to %+v", target, at)
	}
	if _, ok := tester.Find("Photo 11"); ok {
		t.Fatal("refetch jumped back to first row")
	}
}

type gridBlockedThumb struct {
	id    int64
	ctx   context.Context
	reply chan []byte
}

type gridBlockingReads struct {
	gridTestReads
	requested chan gridBlockedThumb
}

func (f gridBlockingReads) GetThumbnail(ctx context.Context, req api.GetThumbnailRequest) (api.GetThumbnailResult, error) {
	read := gridBlockedThumb{id: req.PhotoID, ctx: ctx, reply: make(chan []byte, 1)}
	f.requested <- read
	// A reply may arrive after local cancellation, e.g. one queued for dispatch.
	select {
	case data := <-read.reply:
		return api.GetThumbnailResult{Data: data}, nil
	case <-time.After(5 * time.Second):
		return api.GetThumbnailResult{}, ctx.Err()
	}
}

func TestGridCancelsScrolledThumbsWithoutOverbooking(t *testing.T) {
	f := gridBlockingReads{gridTestReads: gridTestReads{summaries: make(chan api.GetPhotoSummariesRequest, 32)}, requested: make(chan gridBlockedThumb, 32)}
	dispatch := make(chan func(), 64)
	model := NewModel(t.Context(), f, func(fn func()) { dispatch <- fn })
	s := model.Snapshot()
	s.Loaded, s.Total = true, 1000
	for i := range s.Total {
		s.OrderedIDs = append(s.OrderedIDs, int64(11+3*i))
	}
	model.state.Set(s)
	tester := ui.NewTester(func() { Grid(model) }, 680, 460)
	defer tester.Close()
	tester.Advance(20 * time.Millisecond)
	wait := time.After(2 * time.Second)
	initial := make([]gridBlockedThumb, 0, ThumbnailConcurrency)
	for len(initial) < ThumbnailConcurrency {
		select {
		case r := <-f.requested:
			initial = append(initial, r)
		case <-wait:
			t.Fatal("did not fill the thumbnail slots")
		}
	}
	tester.Scroll(selectionTestPoint(t, tester, 11), 0, 4200)
	tester.Advance(40 * time.Millisecond)
	for _, r := range initial {
		if r.ctx.Err() != context.Canceled {
			t.Fatalf("photo %d request was not canceled", r.id)
		}
	}
	select {
	case r := <-f.requested:
		t.Fatalf("request %d exceeded %d in-flight reads", r.id, ThumbnailConcurrency)
	default:
	}
	// Complete one obsolete request. The next slot must go to the new viewport.
	initial[0].reply <- nil
	var next gridBlockedThumb
	for next.id == 0 {
		select {
		case fn := <-dispatch:
			fn()
			tester.Advance(20 * time.Millisecond)
		case next = <-f.requested:
		case <-wait:
			t.Fatal("no read for the new viewport")
		}
	}
	if next.id <= 130 || next.ctx.Err() != nil {
		t.Fatalf("expected live post-scroll request, got %d (%v)", next.id, next.ctx.Err())
	}
	next.reply <- nil
	for _, r := range initial[1:] {
		r.reply <- nil
	}
}

func TestGridThumbnailCacheEvictsPixelsByBytes(t *testing.T) {
	// Use distinct cached IDs that all cost 100 KiB each, plus entry metadata.
	b := ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 160, 160)))
	r := &gridReads{cache: make(map[int64]*list.Element)}
	r.store(11, gridThumbnail{bitmap: b, ready: true})
	oldest := r.cache[11]
	limit := int64(gridCacheBytes / (4*160*160 + 64))
	for i := int64(1); i <= limit; i++ {
		r.store(100+i, gridThumbnail{bitmap: b, ready: true})
	}
	if oldest.Value != nil || r.cache[11] != nil || r.cache[100+limit] == nil || int64(r.lru.Len()) != limit || r.bytes != int(limit)*(4*160*160+64) {
		t.Fatalf("cache bytes=%d entries=%d oldest gone=%t", r.bytes, r.lru.Len(), oldest.Value == nil)
	}
}

func TestGridModelChangesDoNotWriteFromReactiveReads(t *testing.T) {
	model, tester := selectionTestGrid(t, 15)
	s := model.Snapshot()
	s.OrderedIDs = []int64{17, 20, 23, 26}
	s.Total = len(s.OrderedIDs)
	s.Invalidation++
	s.Event.Refetch = true
	model.state.Set(s)
	tester.Frame()
	if writes := tester.OwnedWrites(); len(writes) > 0 {
		t.Fatalf("signal written from a reactive read: %v", writes)
	}
}

func TestGridDecodeThumbnailFitsPortraitAndLandscape(t *testing.T) {
	for _, tc := range []struct {
		name         string
		w, h         int
		scale        float32
		wantW, wantH float32
	}{
		{"portrait", 240, 360, 1, 96, 144},
		{"landscape", 360, 180, 1, 202, 101},
		{"retina", 640, 320, 2, 404, 202},
	} {
		t.Run(tc.name, func(t *testing.T) {
			im := image.NewRGBA(image.Rect(0, 0, tc.w, tc.h))
			var data bytes.Buffer
			if err := jpeg.Encode(&data, im, nil); err != nil {
				t.Fatal(err)
			}
			bitmap, err := gridDecodeThumbnail(data.Bytes(), tc.scale)
			if err != nil {
				t.Fatal(err)
			}
			w, h := ui.ImageSize(bitmap)
			if w != tc.wantW || h != tc.wantH {
				t.Fatalf("dimensions %g × %g, want %g × %g", w, h, tc.wantW, tc.wantH)
			}
		})
	}
}

func TestGridSummaryBatchLimitAndOrdering(t *testing.T) {
	f := gridTestReads{summaries: make(chan api.GetPhotoSummariesRequest, 4)}
	done := make(chan func(), 4)
	m := NewModel(t.Context(), f, func(fn func()) { done <- fn })
	var r *gridReads
	tester := ui.NewTester(func() {
		r = newGridReads(m, ui.Current())
		r.viewport = func() ui.Rect { return ui.Rect{H: 500} }
		ui.OnCleanup(r.close)
	}, 680, 460)
	defer tester.Close()
	for i := range 259 {
		id := int64(19 + 5*i)
		r.cells[id] = &gridCell{id: id, index: func() int { return i }, bounds: func() ui.Rect { return ui.Rect{H: 1} }, thumb: ui.NewSignal(gridThumbnail{ready: true})}
	}
	r.load()
	batches := map[int64][]int64{}
	for len(batches) < 2 {
		select {
		case req := <-f.summaries:
			if len(req.PhotoIDs) == 0 {
				t.Fatal("empty summary request")
			}
			batches[req.PhotoIDs[0]] = req.PhotoIDs
		case <-time.After(2 * time.Second):
			t.Fatal("expected two bounded summary requests")
		}
	}
	for start, ids := range batches {
		length, wantStart := 256, int64(19)
		if start != 19 {
			length, wantStart = 3, 1299
		}
		if len(ids) != length {
			t.Fatalf("request of %d, want %d", len(ids), length)
		}
		for i, id := range ids {
			if id != wantStart+int64(5*i) {
				t.Fatalf("position %d: photo %d want %d", i, id, wantStart+int64(5*i))
			}
		}
	}
}

type gridSummaryFlight struct {
	ctx     context.Context
	respond chan api.PhotoSummary
}

type gridGatedSummaries struct {
	fakeClient
	calls chan gridSummaryFlight
}

func (f gridGatedSummaries) GetPhotoSummaries(ctx context.Context, _ api.GetPhotoSummariesRequest) (api.GetPhotoSummariesResult, error) {
	flight := gridSummaryFlight{ctx: ctx, respond: make(chan api.PhotoSummary, 1)}
	f.calls <- flight
	select {
	case summary := <-flight.respond:
		return api.GetPhotoSummariesResult{Photos: []api.PhotoSummary{summary}}, nil
	case <-time.After(5 * time.Second):
		return api.GetPhotoSummariesResult{}, ctx.Err()
	}
}

func TestGridInvalidationRejectsLateSummaryAndPreservesPreviewOnEdit(t *testing.T) {
	f := gridGatedSummaries{calls: make(chan gridSummaryFlight, 4)}
	dispatch := make(chan func(), 4)
	m := NewModel(t.Context(), f, func(fn func()) { dispatch <- fn })
	var reads *gridReads
	var cell *gridCell
	preview := gridThumbnail{bitmap: ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 8, 5))), ready: true}
	tester := ui.NewTester(func() {
		reads = newGridReads(m, ui.Current())
		reads.viewport = func() ui.Rect { return ui.Rect{H: 500} }
		ui.OnCleanup(reads.close)
	}, 680, 460)
	defer tester.Close()
	cell = &gridCell{id: 27, index: func() int { return 0 }, bounds: func() ui.Rect { return ui.Rect{H: 1} }, summary: ui.NewSignal(gridSummary{}), thumb: ui.NewSignal(preview)}
	reads.cells[cell.id] = cell
	reads.schedule()
	next := func() gridSummaryFlight {
		t.Helper()
		select {
		case flight := <-f.calls:
			return flight
		case <-time.After(2 * time.Second):
			t.Fatal("missing summary request")
			return gridSummaryFlight{}
		}
	}
	apply := func() {
		t.Helper()
		select {
		case fn := <-dispatch:
			fn()
		case <-time.After(2 * time.Second):
			t.Fatal("missing summary completion")
		}
	}
	tester.Advance(20 * time.Millisecond)
	old := next()
	reads.invalidate(1, 0)
	if old.ctx.Err() != context.Canceled || cell.thumb.Peek() != preview {
		t.Fatal("edit did not cancel stale metadata or invalidated embedded preview")
	}
	tester.Advance(20 * time.Millisecond)
	fresh := next()
	wants := api.PhotoSummary{PhotoID: 27, Revision: 45, Rating: 2, Flag: api.FlagPick, ColorLabel: api.ColorPurple}
	fresh.respond <- wants
	apply()
	old.respond <- api.PhotoSummary{PhotoID: 27, Revision: 42, Rating: 5, Flag: api.FlagReject, ColorLabel: api.ColorGreen}
	apply()
	if got := cell.summary.Peek().photo; got != wants {
		t.Fatalf("stale response overwrote summary: %+v", got)
	}
	reads.invalidate(2, 1)
	if got := cell.thumb.Peek(); got != preview || !cell.thumbStale {
		t.Fatal("reconnect must refresh the preview without blanking it")
	}
}

func TestGridMetadataInvalidationKeepsVisiblePreview(t *testing.T) {
	model := NewModel(t.Context(), nil, func(f func()) { f() })
	r := newGridReads(model, nil)
	defer r.close()
	cell := &gridCell{thumb: ui.NewSignal(gridThumbnail{ready: true})}
	r.cells[11] = cell
	r.invalidate(1, 0)
	if !cell.thumb.Peek().ready || cell.thumbStale {
		t.Fatal("a metadata-only change invalidated the visible thumbnail")
	}
	r.invalidate(2, 1)
	if !cell.thumb.Peek().ready {
		t.Fatal("a reconnect discarded the visible thumbnail before its replacement")
	}
}

func TestGridSummaryBatchSurvivesOneDeparture(t *testing.T) {
	model := NewModel(t.Context(), nil, func(f func()) { f() })
	r := newGridReads(model, nil)
	defer r.close()
	r.viewport = func() ui.Rect { return ui.Rect{H: 400} }
	gone := &gridCell{bounds: func() ui.Rect { return ui.Rect{Y: 2000, H: 100} }}
	visible := &gridCell{summaryReady: true, bounds: func() ui.Rect { return ui.Rect{H: 100} }, thumb: ui.NewSignal(gridThumbnail{ready: true})}
	canceled := false
	req := &gridSummaryRequest{cancel: func() { canceled = true }, cells: []*gridCell{gone, visible}}
	gone.summaryRequest, visible.summaryRequest = req, req
	r.cells[11], r.cells[12] = gone, visible
	r.load()
	if canceled || visible.summaryRequest != req || gone.summaryRequest != nil {
		t.Fatal("departing cell canceled work needed by a visible cell")
	}
	visible.bounds = gone.bounds
	r.load()
	if !canceled {
		t.Fatal("batch survived after both cells departed")
	}
}

func TestGridSameIDsComparesOrderAndContents(t *testing.T) {
	original := []int64{11, 24, 35}
	if !gridSameIDs(original, slices.Clone(original)) || gridSameIDs(original, []int64{24, 11, 35}) || gridSameIDs(original, []int64{11, 24, 36}) {
		t.Fatal("box identity must compare order and contents, not backing array")
	}
}

func TestGridRetriesTransientReadsAndKeepsDefiniteAbsences(t *testing.T) {
	m := NewModel(t.Context(), retryGridReads{}, nil)
	dispatch := make(chan func(), 4)
	m.dispatch = func(fn func()) { dispatch <- fn }
	var r *gridReads
	tester := ui.NewTester(func() { r = newGridReads(m, ui.Current()) }, 680, 460)
	defer tester.Close()
	defer r.close()
	cell := &gridCell{id: 11, summary: ui.NewSignal(gridSummary{}), thumb: ui.NewSignal(gridThumbnail{})}
	r.loadSummaries([]*gridCell{cell})
	r.loadThumbnail(cell)
	for range 2 {
		select {
		case fn := <-dispatch:
			fn()
		case <-time.After(time.Second):
			t.Fatal("missing read callback")
		}
	}
	if cell.summaryReady || cell.thumb.Peek().ready || cell.summaryRequest != nil || cell.thumbRequest != nil {
		t.Fatal("transient failures were recorded as loaded")
	}
	cell.id = 22
	r.loadThumbnail(cell)
	select {
	case fn := <-dispatch:
		fn()
	case <-time.After(time.Second):
		t.Fatal("missing thumbnail callback")
	}
	if !cell.thumb.Peek().ready || cell.thumb.Peek().bitmap != nil {
		t.Fatal("definite No preview did not produce a cacheable placeholder")
	}
}

type retryGridReads struct{ fakeClient }

func (retryGridReads) GetPhotoSummaries(context.Context, api.GetPhotoSummariesRequest) (api.GetPhotoSummariesResult, error) {
	return api.GetPhotoSummariesResult{}, api.Error{Code: api.Unavailable, Message: "try again"}
}

func (retryGridReads) GetThumbnail(_ context.Context, request api.GetThumbnailRequest) (api.GetThumbnailResult, error) {
	if request.PhotoID == 22 {
		return api.GetThumbnailResult{}, api.Error{Code: api.NotFound, Message: "no embedded preview"}
	}
	return api.GetThumbnailResult{}, api.Error{Code: api.Unavailable, Message: "try again"}
}

type gridRemountSummaryAPI struct {
	fakeClient
	calls chan gridRemountFlight
}

type gridRemountFlight struct {
	ctx     context.Context
	ids     []int64
	respond chan api.GetPhotoSummariesResult
}

func (a gridRemountSummaryAPI) GetPhotoSummaries(ctx context.Context, req api.GetPhotoSummariesRequest) (api.GetPhotoSummariesResult, error) {
	if slices.Contains(req.PhotoIDs, 11) {
		ch := make(chan api.GetPhotoSummariesResult, 1)
		a.calls <- gridRemountFlight{ctx: ctx, ids: slices.Clone(req.PhotoIDs), respond: ch}
		return <-ch, nil
	}
	out := make([]api.PhotoSummary, 0, len(req.PhotoIDs))
	for _, id := range req.PhotoIDs {
		out = append(out, api.PhotoSummary{PhotoID: id, Rating: 0})
	}
	return api.GetPhotoSummariesResult{Photos: out}, nil
}

func (gridRemountSummaryAPI) GetThumbnail(context.Context, api.GetThumbnailRequest) (api.GetThumbnailResult, error) {
	return api.GetThumbnailResult{}, api.Error{Code: api.NotFound, Message: "none"}
}

func TestGridLateSummaryAfterScrollOutAndRemount(t *testing.T) {
	service := gridRemountSummaryAPI{calls: make(chan gridRemountFlight, 8)}
	dispatch := make(chan func(), 128)
	model := NewModel(t.Context(), service, func(fn func()) { dispatch <- fn })
	s := model.Snapshot()
	for i := range 200 {
		s.OrderedIDs = append(s.OrderedIDs, int64(11+i))
	}
	s.Loaded, s.Total = true, len(s.OrderedIDs)
	model.state.Set(s)

	tester := ui.NewTester(func() { Grid(model) }, 680, 460)
	defer tester.Close()
	drain := func() {
		for {
			select {
			case fn := <-dispatch:
				fn()
			default:
				tester.Frame()
				return
			}
		}
	}
	nextFlight := func() gridRemountFlight {
		t.Helper()
		deadline := time.After(2 * time.Second)
		for {
			drain()
			select {
			case f := <-service.calls:
				return f
			default:
			}
			select {
			case f := <-service.calls:
				return f
			case fn := <-dispatch:
				fn()
				tester.Frame()
			case <-time.After(10 * time.Millisecond):
				tester.Advance(10 * time.Millisecond)
			case <-deadline:
				t.Fatal("timed out waiting for Photo 11 summary request")
			}
		}
	}

	// Capture the initial summary request for Photo 11 and hold its reply.
	oldFlight := nextFlight()

	// Scroll down far enough that Photo 11 and its entire initial batch unmount.
	tester.Scroll(ui.Point{X: 200, Y: 200}, 0, 4200)
	drain()
	if _, mounted := tester.Find("Photo 11"); mounted {
		t.Fatal("Photo 11 did not scroll out of mount window")
	}
	if oldFlight.ctx.Err() != context.Canceled {
		t.Fatalf("scrolling out did not cancel old summary request: %v", oldFlight.ctx.Err())
	}

	// Scroll back to the top until Photo 11 is mounted again.
	tester.Scroll(ui.Point{X: 200, Y: 200}, 0, -4200)
	drain()
	if _, mounted := tester.Find("Photo 11"); !mounted {
		t.Fatal("Photo 11 did not remount after scrolling back")
	}

	// Deliver the fresh summary for the remounted cell.
	freshFlight := nextFlight()
	freshPhotos := make([]api.PhotoSummary, 0, len(freshFlight.ids))
	for _, id := range freshFlight.ids {
		if id == 11 {
			freshPhotos = append(freshPhotos, api.PhotoSummary{PhotoID: 11, Revision: 9, Rating: 4, Flag: api.FlagPick})
		} else {
			freshPhotos = append(freshPhotos, api.PhotoSummary{PhotoID: id})
		}
	}
	freshFlight.respond <- api.GetPhotoSummariesResult{Photos: freshPhotos}
	deadline := time.After(2 * time.Second)
	for !tester.HasExactText("4 ★ · pick") {
		select {
		case fn := <-dispatch:
			fn()
			tester.Frame()
		case <-deadline:
			t.Fatalf("fresh summary not shown after remount: %v", tester.Texts())
		}
	}

	// Now deliver the late reply from before scroll-out and verify it is ignored.
	oldPhotos := make([]api.PhotoSummary, 0, len(oldFlight.ids))
	for _, id := range oldFlight.ids {
		if id == 11 {
			oldPhotos = append(oldPhotos, api.PhotoSummary{PhotoID: 11, Revision: 2, Rating: 1, Flag: api.FlagReject})
		} else {
			oldPhotos = append(oldPhotos, api.PhotoSummary{PhotoID: id})
		}
	}
	oldFlight.respond <- api.GetPhotoSummariesResult{Photos: oldPhotos}
	for range 10 {
		select {
		case fn := <-dispatch:
			fn()
			tester.Frame()
		case <-time.After(15 * time.Millisecond):
		}
	}
	if !tester.HasExactText("4 ★ · pick") || tester.HasExactText("1 ★ · reject") {
		t.Fatalf("late reply after remount corrupted cell summary: %v", tester.Texts())
	}
}
