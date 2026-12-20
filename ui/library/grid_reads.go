package library

import (
	"bytes"
	"container/list"
	"context"
	"errors"
	"image/jpeg"
	"math"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/sinkerine/yeuta/api"
)

const gridCacheBytes = 24 << 20
const gridReadAttempts = 3

type gridThumbnail struct {
	bitmap *ui.Bitmap
	ready  bool
	failed bool
}

type gridSummary struct {
	photo             api.PhotoSummary
	cullingGeneration uint64
}

type gridCell struct {
	id              int64
	index           func() int
	bounds          func() ui.Rect
	summary         *ui.Signal[gridSummary]
	thumb           *ui.Signal[gridThumbnail]
	summaryReady    bool
	summaryFailures int
	thumbFailures   int
	thumbStale      bool
	summaryRequest  *gridSummaryRequest
	thumbRequest    *gridThumbnailRequest
}

type gridSummaryRequest struct {
	cancel context.CancelFunc
	cells  []*gridCell
}

type gridThumbnailRequest struct{ cancel context.CancelFunc }

type gridCachedThumbnail struct {
	id    int64
	value gridThumbnail
	bytes int
}

type gridReads struct {
	model                 *Model
	ctx                   *ui.Context
	cancel                context.CancelFunc
	lifetime              context.Context
	pending               func()
	closed                bool
	invalidation          uint64
	thumbnailInvalidation uint64
	cells                 map[int64]*gridCell
	viewport              func() ui.Rect
	inFlight              int
	pixelScale            float32
	cache                 map[int64]*list.Element
	lru                   list.List
	bytes                 int
}

func newGridReads(model *Model, ctx *ui.Context) *gridReads {
	lifetime, cancel := context.WithCancel(model.Context())
	return &gridReads{pixelScale: 1, model: model, ctx: ctx, lifetime: lifetime, cancel: cancel, cells: make(map[int64]*gridCell), cache: make(map[int64]*list.Element), invalidation: model.Snapshot().Invalidation, thumbnailInvalidation: model.Snapshot().ThumbnailInvalidation}
}

func (r *gridReads) mount(id int64, index func() int, bounds func() ui.Rect) *gridCell {
	var thumb gridThumbnail
	if cached := r.cache[id]; cached != nil {
		thumb = cached.Value.(gridCachedThumbnail).value
		r.evict(cached)
	}
	c := &gridCell{id: id, index: index, bounds: bounds, summary: ui.NewSignal(gridSummary{}), thumb: ui.NewSignal(thumb)}
	r.cells[id] = c
	r.schedule()
	ui.OnCleanup(func() {
		delete(r.cells, id)
		r.detachSummary(c)
		if c.thumbRequest != nil {
			c.thumbRequest.cancel()
			c.thumbRequest = nil
		}
		if thumb := c.thumb.Peek(); thumb.ready && !c.thumbStale && !r.closed {
			r.store(id, thumb)
		}
		r.schedule()
	})
	return c
}

func (r *gridReads) close() {
	r.closed = true
	r.cancel()
	if r.pending != nil {
		r.pending()
		r.pending = nil
	}
	r.clearCache()
}

func (r *gridReads) store(id int64, value gridThumbnail) {
	bytes := 64 // Account for missing placeholders as well as decoded pixels.
	if value.bitmap != nil {
		w, h := ui.ImageSize(value.bitmap)
		bytes += 4 * int(w) * int(h)
	}
	r.cache[id] = r.lru.PushFront(gridCachedThumbnail{id: id, value: value, bytes: bytes})
	r.bytes += bytes
	for r.bytes > gridCacheBytes {
		r.evict(r.lru.Back())
	}
}

func (r *gridReads) evict(e *list.Element) {
	entry := e.Value.(gridCachedThumbnail)
	delete(r.cache, entry.id)
	r.bytes -= entry.bytes
	r.lru.Remove(e)
	// A scaled mygo bitmap has no restore source. Dropping the last reference
	// lets its pixels be collected, without an image decode on the UI thread.
	e.Value = nil
}

func (r *gridReads) clearCache() {
	for r.lru.Len() > 0 {
		r.evict(r.lru.Back())
	}
}

func (r *gridReads) cancelSummary(req *gridSummaryRequest) {
	if req == nil {
		return
	}
	req.cancel()
	for _, c := range req.cells {
		if c.summaryRequest == req {
			c.summaryRequest = nil
		}
	}
}

func (r *gridReads) detachSummary(cell *gridCell) {
	request := cell.summaryRequest
	if request == nil {
		return
	}
	cell.summaryRequest = nil
	for _, c := range request.cells {
		if c.summaryRequest == request {
			return
		}
	}
	request.cancel()
}

func (r *gridReads) invalidate(generation, thumbnailGeneration uint64) {
	if generation == r.invalidation {
		return
	}
	r.invalidation = generation
	// A coalesced photo event may describe new or replaced originals. Edits
	// never change the embedded preview served by the Phase 1 API.
	if thumbnailGeneration != r.thumbnailInvalidation {
		r.thumbnailInvalidation = thumbnailGeneration
		r.refreshThumbnails()
	}
	r.refreshSummaries()
}

func (r *gridReads) refreshSummaries() {
	for _, c := range r.cells {
		r.cancelSummary(c.summaryRequest)
		c.summaryReady = false
		c.summaryFailures = 0
	}
	r.schedule()
}

func (r *gridReads) refreshThumbnails() {
	r.clearCache()
	for _, c := range r.cells {
		if c.thumbRequest != nil {
			c.thumbRequest.cancel()
			c.thumbRequest = nil
		}
		c.thumbStale = true
		c.thumbFailures = 0
	}
	r.schedule()
}

func (r *gridReads) schedule() { r.scheduleAfter(time.Millisecond) }

func (r *gridReads) scheduleAfter(delay time.Duration) {
	if r.closed || r.pending != nil || r.model.API() == nil {
		return
	}
	r.pending = r.ctx.After(delay, func() { r.pending = nil; r.load() })
}

func (r *gridReads) load() {
	if r.closed || r.lifetime.Err() != nil || r.viewport == nil {
		return
	}
	viewport := r.viewport()
	const margin = 2 * (gridCellHeight + gridGap)
	cells := make([]*gridCell, 0, len(r.cells))
	for _, c := range r.cells {
		b := c.bounds()
		// mygo keeps the pressed cell mounted during box autoscroll even
		// past its virtual margin. Its presence alone doesn't justify I/O.
		if b.H <= 0 || b.Y+b.H <= viewport.Y-margin || b.Y >= viewport.Y+viewport.H+margin {
			r.detachSummary(c)
			if c.thumbRequest != nil {
				c.thumbRequest.cancel()
				c.thumbRequest = nil
			}
			continue
		}
		cells = append(cells, c)
	}
	slices.SortFunc(cells, func(a, b *gridCell) int { return a.index() - b.index() })
	var summaries []*gridCell
	for _, c := range cells {
		if !c.summaryReady && c.summaryRequest == nil && c.summaryFailures < gridReadAttempts {
			summaries = append(summaries, c)
		}
		if r.inFlight < ThumbnailConcurrency && (!c.thumb.Peek().ready || c.thumbStale) && c.thumbRequest == nil && c.thumbFailures < gridReadAttempts {
			r.loadThumbnail(c)
		}
	}
	for batch := range slices.Chunk(summaries, api.MaxPhotoSummaries) {
		r.loadSummaries(batch)
	}
}

func (r *gridReads) loadSummaries(cells []*gridCell) {
	ctx, cancel := context.WithCancel(r.lifetime)
	request := &gridSummaryRequest{cancel: cancel, cells: cells}
	generation := r.model.cullingSummaryGeneration.Peek()
	ids := make([]int64, 0, len(cells))
	for _, c := range cells {
		c.summaryRequest = request
		ids = append(ids, c.id)
	}
	go func() {
		defer cancel()
		result, err := r.model.API().GetPhotoSummaries(ctx, api.GetPhotoSummariesRequest{PhotoIDs: ids})
		summaries := make(map[int64]api.PhotoSummary, len(result.Photos))
		for _, summary := range result.Photos {
			summaries[summary.PhotoID] = summary
		}
		r.model.dispatch(func() {
			if r.closed || r.lifetime.Err() != nil {
				return
			}
			for _, c := range cells {
				if c.summaryRequest != request {
					continue
				}
				c.summaryRequest = nil
				if summary, ok := summaries[c.id]; err == nil && ok {
					c.summaryReady = true
					c.summary.Set(gridSummary{photo: summary, cullingGeneration: generation})
				} else {
					c.summaryFailures++
					if c.summaryFailures < gridReadAttempts {
						r.scheduleAfter(150 * time.Millisecond)
					}
				}
			}
		})
	}()
}

func (r *gridReads) loadThumbnail(c *gridCell) {
	ctx, cancel := context.WithCancel(r.lifetime)
	request := &gridThumbnailRequest{cancel: cancel}
	c.thumbRequest = request
	r.inFlight++
	scale := r.pixelScale
	go func() {
		defer cancel()
		result, err := r.model.API().GetThumbnail(ctx, api.GetThumbnailRequest{PhotoID: c.id})
		value := gridThumbnail{}
		if err == nil && ctx.Err() == nil {
			value.bitmap, err = gridDecodeThumbnail(result.Data, scale)
		}
		var apiErr api.Error
		value.ready = err == nil || (errors.As(err, &apiErr) && apiErr.Code == api.NotFound)
		r.model.dispatch(func() {
			if r.closed || r.lifetime.Err() != nil {
				return
			}
			r.inFlight--
			if c.thumbRequest == request {
				c.thumbRequest = nil
				if value.ready {
					c.thumbStale = false
					c.thumb.Set(value)
				} else {
					c.thumbFailures++
					if c.thumbFailures == gridReadAttempts && !c.thumb.Peek().ready {
						c.thumb.Set(gridThumbnail{failed: true})
					}
					r.scheduleAfter(150 * time.Millisecond)
				}
			}
			r.schedule()
		})
	}()
}

func gridDecodeThumbnail(data []byte, scale float32) (*ui.Bitmap, error) {
	// The server JPEG already contains orientation-corrected pixels.
	config, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	longEdge := max(config.Width, config.Height)
	fitEdge := int(math.Ceil(float64(scale) * min(float64(gridPreviewWidth*longEdge)/float64(config.Width), float64(gridPreviewHeight*longEdge)/float64(config.Height))))
	return ui.DecodeBitmapScaled(data, fitEdge)
}
