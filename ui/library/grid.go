package library

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/sinkerine/yeuta/api"
)

const (
	gridCellWidth     = 214
	gridCellHeight    = 184
	gridGap           = 8
	gridPadding       = 8
	gridPreviewWidth  = 202
	gridPreviewHeight = 144
)

// GridPhotoDrag is the ordered set of photo IDs captured for a cell drag.
type GridPhotoDrag struct{ PhotoIDs []int64 }

// Grid mounts the library browser. Use GridWithSummaryOverlay when displaying pending culling edits.
func Grid(model *Model) { GridWithSummaryOverlay(model, nil) }

// GridWithSummaryOverlay applies overlay as a reactive read after loading each server summary.
func GridWithSummaryOverlay(model *Model, overlay func(api.PhotoSummary) api.PhotoSummary) {
	GridWithOptions(model, GridOptions{SummaryOverlay: overlay})
}

type GridOptions struct {
	SummaryOverlay func(api.PhotoSummary) api.PhotoSummary
	CullingKey     func(ui.KeyEvent) bool
	FileDrops      *FileDrops
	culling        *cullingController
}

func GridWithOptions(model *Model, options GridOptions) {
	overlay := options.SummaryOverlay
	ctx := ui.Current()
	reads := newGridReads(model, ctx)
	scroll := ui.NewScrollState()
	selection := &gridSelection{model: model, scroll: scroll, ctx: ctx}
	ids := ui.NewMemoFunc(func() []int64 { return model.State().OrderedIDs }, gridSameIDs)
	ui.Watch(func() uint64 { return model.State().Invalidation }, func(generation, _ uint64) {
		reads.invalidate(generation, model.Snapshot().ThumbnailInvalidation)
	})
	ui.Watch(func() float32 { return ctx.Scale().Get() * ctx.Zoom() }, func(scale, _ float32) {
		if scale != reads.pixelScale {
			reads.pixelScale = scale
			reads.refreshThumbnails()
		}
	})
	ui.Watch(model.cullingSummaryGeneration.Get, func(_, _ uint64) { reads.refreshSummaries() })
	ui.Watch(scroll.Y, func(_, _ float32) { reads.schedule() })
	ui.OnCleanup(reads.close)
	ui.OnCleanup(selection.stopBox)
	ui.Row().Style(style.Wrap(true), style.Align(style.Center), style.Gap(8)).Children(func() {
		ui.Text("Photos").Style(style.Grow(1), style.FontSize(19), style.FontWeight(style.Bold))
		ui.Button("Select all").OnClick(func() { selection.selectAll(false) })
		ui.Button("Invert selection").OnClick(func() { selection.selectAll(true) })
		ui.Button("Clear selection").OnClick(selection.clear)
		if options.culling != nil {
			showKeys := ui.NewSignal(false)
			keys := ui.Button("Grid keys").OnClick(func() { showKeys.Set(!showKeys.Peek()) })
			ui.Popover(keys, showKeys, func(_ ui.Element) {
				ui.Text("0–5: rate · P: pick · X: reject · U: clear flag")
				ui.Text("6–9/V: set color label · C: clear label")
			})
		}
	})
	status := func() string { return gridStatus(model.State()) }
	ui.Text(status).Hidden(func() bool { return status() == "" }).Style(style.TextColor(style.Palette.TextMuted))
	selection.overlay = ui.Column().Style(style.Grow(1), style.MinHeight(0)).DrawOver(selection.drawBox)
	selection.overlay.Children(func() {
		grid := ui.GridView(ids, func(id int64) int64 { return id }, func(id int64, row ui.ListRow) {
			cell := row.Element()
			state := reads.mount(id, row.Index, cell.Bounds)
			cell.Style(style.BorderWidth(2), style.BorderColor(func() style.Color {
				s := model.State()
				if s.ActiveID == id {
					return style.Palette.Accent
				}
				if s.Selection[id] {
					return style.Palette.TextMuted
				}
				return style.Palette.Border
			}), style.Background(func() style.Color {
				if model.State().Selection[id] {
					return style.Palette.Selection
				}
				return style.Palette.Surface
			}))
			cell.OnPointer(func(ev ui.PointerEvent) { selection.pointer(id, ev) }).DragFrom(func() any { return selection.drag(id) })
			ui.Image(func() ui.ImageSource {
				if bitmap := state.thumb.Get().bitmap; bitmap != nil {
					return bitmap
				}
				return nil
			}).Fit(ui.Contain).Style(style.Height(gridPreviewHeight), style.Width(gridPreviewWidth)).Hidden(func() bool { return state.thumb.Get().bitmap == nil })
			ui.Text(func() string {
				if state.thumb.Get().ready {
					return "No preview"
				}
				if state.thumb.Get().failed {
					return "Preview unavailable"
				}
				return "Loading preview…"
			}).Style(style.Height(gridPreviewHeight), style.TextColor(style.Palette.TextMuted)).Hidden(func() bool { return state.thumb.Get().bitmap != nil })
			summaryNow := func() api.PhotoSummary {
				read := state.summary.Get()
				summary := read.photo
				if options.culling != nil {
					if summary.PhotoID == 0 {
						summary = api.PhotoSummary{PhotoID: id, Rating: -1}
					}
					return options.culling.overlay(summary, read.cullingGeneration)
				}
				if summary.PhotoID != 0 && overlay != nil {
					return overlay(summary)
				}
				return summary
			}
			ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
				ui.Box().Style(style.Width(10), style.Height(10), style.Background(func() style.Color {
					return gridLabelColor(summaryNow().ColorLabel)
				})).Hidden(func() bool { label := summaryNow().ColorLabel; return label == "" || label == api.ColorNone })
				ui.Text(func() string {
					summary := summaryNow()
					if summary.PhotoID == 0 {
						return ""
					}
					var parts []string
					if summary.Rating >= 0 {
						parts = append(parts, fmt.Sprintf("%d ★", summary.Rating))
					}
					if summary.Flag != "" && summary.Flag != api.FlagNone {
						parts = append(parts, string(summary.Flag))
					}
					if summary.ColorLabel != "" && summary.ColorLabel != api.ColorNone {
						parts = append(parts, string(summary.ColorLabel))
					}
					return strings.Join(parts, " · ")
				}).Style(style.FontSize(13), style.NoWrap(true))
			})
		}).CellSize(gridCellWidth, gridCellHeight).Style(style.Grow(1), style.Padding(gridPadding), style.Gap(gridGap)).ItemLabel(func(id int64) string { return fmt.Sprintf("Photo %d", id) })
		selection.grid = grid
		reads.viewport = grid.Bounds
		grid.Label("Photo grid").TrackScroll(scroll)
		if options.FileDrops != nil {
			options.FileDrops.Register(grid.Element, UploadTarget{})
		}
		grid.Focusable().OnKey(func(event ui.KeyEvent) bool {
			if options.CullingKey != nil && model.Snapshot().CanTargetSelection() && options.CullingKey(event) {
				return true
			}
			return selection.key(event)
		}).OnPointer(func(ev ui.PointerEvent) { selection.pointer(0, ev) })
	})
}

func gridSameIDs(a, b []int64) bool {
	return (len(a) == len(b) && len(a) > 0 && &a[0] == &b[0]) || slices.Equal(a, b)
}

func gridStatus(s State) string {
	switch {
	case s.SearchError != "":
		return "Could not load photos: " + s.SearchError
	case s.Searching && !s.Loaded && len(s.OrderedIDs) == 0:
		return "Loading photos…"
	case !s.Loaded && len(s.OrderedIDs) == 0:
		return "Waiting for the library"
	case s.Total == 0 && len(s.OrderedIDs) == 0:
		if !reflect.DeepEqual(s.Filter, api.Filter{Version: api.FilterVersion}) {
			return "No photos match the current filter"
		}
		return "No photos in the library"
	default:
		return ""
	}
}

func gridLabelColor(label api.ColorLabel) style.Color {
	switch label {
	case api.ColorRed:
		return style.Hex("#d94b46")
	case api.ColorYellow:
		return style.Hex("#d6a716")
	case api.ColorGreen:
		return style.Hex("#46995c")
	case api.ColorBlue:
		return style.Hex("#4585d3")
	case api.ColorPurple:
		return style.Hex("#a367cc")
	default:
		return style.Palette.TextMuted
	}
}
