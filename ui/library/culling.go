package library

import (
	"context"
	"fmt"
	"slices"

	"github.com/egoist/mygo/ui"
	"github.com/sinkerine/yeuta/api"
)

// Culling supplies the focused grid's key handler and reactive summary overlay.
func Culling(model *Model) GridOptions {
	c := &cullingController{model: model, window: ui.Current(), changed: ui.NewSignal(uint64(0)), photos: make(map[int64]*cullingPhoto)}
	model.culling = c
	return GridOptions{CullingKey: c.key, culling: c}
}

type cullingController struct {
	model       *Model
	window      *ui.Context
	changed     *ui.Signal[uint64]
	photos      map[int64]*cullingPhoto
	queue       []*cullingEdit
	afterWrites func()
}

type cullingPatch struct {
	rating *int
	flag   *api.Flag
	label  *api.ColorLabel
}

func (p cullingPatch) apply(s api.PhotoSummary) api.PhotoSummary {
	if p.rating != nil {
		s.Rating = *p.rating
	}
	if p.flag != nil {
		s.Flag = *p.flag
	}
	if p.label != nil {
		s.ColorLabel = *p.label
	}
	return s
}

type cullingPhoto struct {
	pending []*cullingEdit
	// Only fields changed by culling need covering while the grid catches up.
	confirmed      cullingPatch
	readGeneration uint64
}

type cullingEdit struct {
	ids     []int64
	patch   cullingPatch
	release func([]int64)
}

func (c *cullingController) key(event ui.KeyEvent) bool {
	if event.Mods != 0 {
		return false
	}
	var patch cullingPatch
	switch event.Key {
	case ui.Key0, ui.Key1, ui.Key2, ui.Key3, ui.Key4, ui.Key5:
		patch.rating = new(int(event.Key - ui.Key0))
	case ui.KeyP:
		patch.flag = new(api.FlagPick)
	case ui.KeyX:
		patch.flag = new(api.FlagReject)
	case ui.KeyU:
		patch.flag = new(api.FlagNone)
	case ui.Key6:
		patch.label = new(api.ColorRed)
	case ui.Key7:
		patch.label = new(api.ColorYellow)
	case ui.Key8:
		patch.label = new(api.ColorGreen)
	case ui.Key9:
		patch.label = new(api.ColorBlue)
	case ui.KeyV:
		patch.label = new(api.ColorPurple)
	case ui.KeyC:
		patch.label = new(api.ColorNone)
	default:
		return false
	}
	s := c.model.Snapshot()
	if !s.CanTargetSelection() {
		return false
	}
	ids := make([]int64, 0, max(1, len(s.Selection)))
	for _, id := range s.OrderedIDs {
		if s.Selection[id] {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 && s.ActiveID != 0 && slices.Contains(s.OrderedIDs, s.ActiveID) {
		ids = append(ids, s.ActiveID)
	}
	if len(ids) == 0 {
		return false
	}
	c.model.editGeneration++
	edit := &cullingEdit{ids: ids, patch: patch, release: c.model.HoldCullingPhotos(ids)}
	for _, id := range ids {
		photo := c.photos[id]
		if photo == nil {
			photo = &cullingPhoto{}
			c.photos[id] = photo
		}
		photo.pending = append(photo.pending, edit)
	}
	c.queue = append(c.queue, edit)
	c.changed.Set(c.changed.Peek() + 1)
	if len(c.queue) == 1 {
		c.start(edit)
	}
	return true
}

func (c *cullingController) overlay(summary api.PhotoSummary, readGeneration uint64) api.PhotoSummary {
	c.changed.Get()
	photo := c.photos[summary.PhotoID]
	if photo == nil {
		return summary
	}
	// Only a read started after the write completed can retire its overlay.
	// Its values may already reflect a newer change from another client.
	if photo.readGeneration != 0 && readGeneration >= photo.readGeneration {
		photo.confirmed = cullingPatch{}
		photo.readGeneration = 0
		if len(photo.pending) == 0 {
			delete(c.photos, summary.PhotoID)
		}
	} else {
		summary = photo.confirmed.apply(summary)
	}
	for _, edit := range photo.pending {
		summary = edit.patch.apply(summary)
	}
	return summary
}

func (c *cullingController) start(edit *cullingEdit) {
	StartAction(c.model, func(ctx context.Context, service API) (cullingWriteResult, error) {
		return cullingWrite(ctx, service, edit.ids, edit.patch), nil
	}, func(result cullingWriteResult, _ error) {
		generation := c.model.cullingSummaryGeneration.Peek() + 1
		failed := make([]int64, 0, len(result.failures))
		var firstFailure string
		for _, id := range edit.ids {
			photo := c.photos[id]
			photo.pending[0] = nil
			photo.pending = photo.pending[1:]
			if reason, failure := result.failures[id]; failure {
				failed = append(failed, id)
				if firstFailure == "" {
					firstFailure = fmt.Sprintf("Photo %d: %s", id, reason)
				}
				if len(photo.pending) == 0 && photo.confirmed == (cullingPatch{}) {
					delete(c.photos, id)
				}
				continue
			}
			if edit.patch.rating != nil {
				photo.confirmed.rating = edit.patch.rating
			}
			if edit.patch.flag != nil {
				photo.confirmed.flag = edit.patch.flag
			}
			if edit.patch.label != nil {
				photo.confirmed.label = edit.patch.label
			}
			photo.readGeneration = generation
		}
		if len(failed) > 0 {
			edit.release(failed)
			c.window.AddToast(ui.Toast{Type: "error", Title: fmt.Sprintf("Could not update %d of %d photos", len(failed), len(edit.ids)), Description: firstFailure})
		}
		if len(failed) < len(edit.ids) {
			c.model.cullingSummaryGeneration.Set(generation)
		}
		c.changed.Set(c.changed.Peek() + 1)
		c.queue[0] = nil
		c.queue = c.queue[1:]
		if len(c.queue) > 0 {
			c.start(c.queue[0])
		} else if next := c.afterWrites; next != nil {
			c.afterWrites = nil
			next()
		}
	})
}

type cullingWriteResult struct {
	failures map[int64]string
}

func cullingWrite(ctx context.Context, service API, ids []int64, patch cullingPatch) cullingWriteResult {
	out := cullingWriteResult{failures: make(map[int64]string)}
	request := api.UpdatePhotosRequest{Rating: patch.rating, Flag: patch.flag, ColorLabel: patch.label}
	for chunk := range slices.Chunk(ids, api.MaxExplicitTargetPhotos) {
		request.Target.PhotoIDs = chunk
		action, err := service.UpdatePhotos(ctx, request, 0)
		if err != nil || action.Batch == nil {
			reason := "server did not return an inline photo update"
			if err != nil {
				reason = err.Error()
			}
			for _, id := range chunk {
				out.failures[id] = reason
			}
			continue
		}
		if action.Batch.OperationID > 0 && request.OperationID == nil {
			request.OperationID = new(action.Batch.OperationID)
		}
		items := make(map[int64]api.BatchItem, len(action.Batch.Items))
		for _, item := range action.Batch.Items {
			items[item.PhotoID] = item
		}
		for _, id := range chunk {
			item := items[id]
			if item.Status == "applied" || (item.Status == "skipped" && item.Reason == "no change") {
				continue
			}
			if item.Reason != "" {
				out.failures[id] = item.Reason
			} else {
				out.failures[id] = "server did not report a successful update"
			}
		}
	}

	return out
}
