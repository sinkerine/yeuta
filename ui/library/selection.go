package library

import (
	"slices"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type gridSelection struct {
	model    *Model
	ctx      *ui.Context
	grid     *ui.GridElement[int64, int64]
	overlay  ui.Element
	scroll   *ui.ScrollState
	anchor   int64
	press    State
	pressID  int64
	box      *selectionBox
	stopTick func()
}

type selectionBox struct {
	from, end      ui.Point // Local to the grid, excluding its scroll offset.
	startY         float32  // In content coordinates.
	previous       State
	previousAnchor int64
	moved          bool
}

func (g *gridSelection) choose(id int64, mods ui.Modifiers) {
	s := g.model.Snapshot()
	switch {
	case mods&ui.Shift != 0:
		at := slices.Index(s.OrderedIDs, id)
		anchor := slices.Index(s.OrderedIDs, g.anchor)
		if at < 0 {
			return
		}
		if anchor < 0 {
			anchor = at
			g.anchor = id
		}
		chosen := make(map[int64]bool, max(at, anchor)-min(at, anchor)+1)
		for _, key := range s.OrderedIDs[min(at, anchor) : max(at, anchor)+1] {
			chosen[key] = true
		}
		g.model.SetSelection(chosen, id)
	case mods&ui.Cmd != 0:
		chosen := make(map[int64]bool, len(s.Selection)+1)
		for key, selected := range s.Selection {
			if selected && key != id {
				chosen[key] = true
			}
		}
		if !s.Selection[id] {
			chosen[id] = true
		}
		g.anchor = id
		g.model.SetSelection(chosen, id)
	default:
		g.anchor = id
		g.model.SetSelection(map[int64]bool{id: true}, id)
	}
}

func (g *gridSelection) selectAll(invert bool) {
	s := g.model.Snapshot()
	if len(s.OrderedIDs) == 0 {
		return
	}
	count := len(s.OrderedIDs)
	if invert {
		count = max(0, count-len(s.Selection))
	}
	chosen := make(map[int64]bool, count)
	for _, id := range s.OrderedIDs {
		if !invert || !s.Selection[id] {
			chosen[id] = true
		}
	}
	g.model.SetSelection(chosen, s.ActiveID)
}

func (g *gridSelection) clear() {
	g.anchor = 0
	g.model.SetSelection(nil, 0)
}

func (g *gridSelection) dimensions() (cols int, width float32) {
	available := max(1, g.grid.Bounds().W-2*gridPadding)
	cols = max(1, int((available+gridGap)/(gridCellWidth+gridGap)))
	return cols, (available - float32(cols-1)*gridGap) / float32(cols)
}

func (g *gridSelection) key(event ui.KeyEvent) bool {
	if event.Key == ui.KeyEscape {
		if g.box != nil {
			g.cancelBox()
		} else {
			g.clear()
		}
		return true
	}
	if event.Mods == ui.Cmd {
		switch event.Key {
		case ui.KeyA:
			g.selectAll(false)
			return true
		case ui.KeyI:
			g.selectAll(true)
			return true
		}
	}
	s := g.model.Snapshot()
	if len(s.OrderedIDs) == 0 {
		return false
	}
	at := slices.Index(s.OrderedIDs, s.ActiveID)
	if event.Key == ui.KeySpace {
		if at < 0 {
			at = 0
		}
		g.choose(s.OrderedIDs[at], event.Mods)
		return true
	}
	cols, _ := g.dimensions()
	to := at
	switch event.Key {
	case ui.KeyLeft:
		to--
	case ui.KeyRight:
		to++
	case ui.KeyUp:
		to -= cols
	case ui.KeyDown:
		to += cols
	case ui.KeyHome:
		to = 0
	case ui.KeyEnd:
		to = len(s.OrderedIDs) - 1
	default:
		return false
	}
	if at < 0 && event.Key != ui.KeyEnd {
		to = 0
	}
	to = max(0, min(to, len(s.OrderedIDs)-1))
	if event.Mods == ui.Cmd {
		g.anchor = s.OrderedIDs[to]
		g.model.SetSelection(s.Selection, g.anchor)
	} else {
		if event.Mods&ui.Shift != 0 && g.anchor == 0 && at >= 0 {
			g.anchor = s.OrderedIDs[at]
		}
		g.choose(s.OrderedIDs[to], event.Mods)
	}
	g.grid.ScrollTo(to, 0)
	return true
}

func (g *gridSelection) pointer(id int64, event ui.PointerEvent) {
	if event.Button != 0 {
		return
	}
	x, y, _ := g.grid.WindowToLocal(event.Window.X, event.Window.Y)
	p := ui.Point{X: x, Y: y}
	switch event.Kind {
	case ui.PointerPress:
		g.stopBox()
		g.grid.Focus(ui.FocusOptions{PreventScroll: true})
		g.pressID, g.press = id, g.model.Snapshot()
		if id == 0 || event.Mods&ui.Shift != 0 {
			g.box = &selectionBox{from: p, end: p, startY: p.Y + g.scroll.Y() - gridPadding, previous: g.press, previousAnchor: g.anchor}
		} else {
			g.choose(id, event.Mods)
		}
	case ui.PointerMove:
		if b := g.box; b != nil {
			b.end = p
			if dx, dy := p.X-b.from.X, p.Y-b.from.Y; dx*dx+dy*dy >= 16 {
				b.moved = true
			}
			if b.moved {
				g.updateBox()
				g.tickBox()
			}
		}
	case ui.PointerRelease:
		if b := g.box; b != nil {
			if b.moved {
				b.end = p
				g.updateBox()
			} else if id != 0 {
				g.choose(id, event.Mods)
			} else {
				g.clear()
			}
			g.stopBox()
		}
		g.pressID, g.press = 0, State{}
	case ui.PointerCancel:
		g.cancelBox()
		g.pressID, g.press = 0, State{}
	}
}

func (g *gridSelection) drag(id int64) any {
	s := g.model.Snapshot()
	if g.box != nil || g.pressID != id || !s.CanTargetSelection() || g.press.QueryRevision != s.QueryRevision {
		return nil
	}
	if !g.press.Selection[id] {
		return GridPhotoDrag{PhotoIDs: []int64{id}}
	}
	keys := make([]int64, 0, len(g.press.Selection))
	for _, key := range g.model.Snapshot().OrderedIDs {
		if g.press.Selection[key] {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	// A regular press collapses the selection for clicking; a drag keeps it.
	g.model.SetSelection(g.press.Selection, id)
	return GridPhotoDrag{PhotoIDs: keys}
}

func (g *gridSelection) tickBox() {
	if g.stopTick != nil || g.box == nil {
		return
	}
	height := g.grid.Bounds().H
	y := g.box.end.Y
	const edge = 30
	distance := float32(0)
	switch {
	case y < edge:
		distance = -min(edge, edge-y)
	case y > height-edge:
		distance = min(edge, y-(height-edge))
	}
	if distance == 0 {
		return
	}
	g.stopTick = g.ctx.After(16*time.Millisecond, func() {
		g.stopTick = nil
		if g.box == nil {
			return
		}
		offset := g.scroll.Y()
		to := max(0, min(g.scroll.MaxY(), offset+distance/2))
		g.updateBox()
		if g.box != nil && to != offset {
			g.scroll.ScrollTo(0, to)
			g.tickBox()
		}
	})
}

func (g *gridSelection) updateBox() {
	b := g.box
	s := g.model.Snapshot()
	if !gridSameIDs(s.OrderedIDs, b.previous.OrderedIDs) {
		g.cancelBox()
		return
	}
	cols, width := g.dimensions()
	x1, x2 := min(b.from.X, b.end.X)-gridPadding, max(b.from.X, b.end.X)-gridPadding
	endY := min(max(0, b.end.Y), g.grid.Bounds().H) + g.scroll.Y() - gridPadding
	y1, y2 := min(b.startY, endY), max(b.startY, endY)
	const pitchY = gridCellHeight + gridGap
	first, last := max(0, int(y1/pitchY)), min((len(s.OrderedIDs)-1)/cols, int(y2/pitchY))
	chosen := make(map[int64]bool)
	var active int64
	for row := first; row <= last; row++ {
		if float32(row*pitchY+gridCellHeight) < y1 {
			continue
		}
		for col := 0; col < cols; col++ {
			i := row*cols + col
			x := float32(col) * (width + gridGap)
			if i >= len(s.OrderedIDs) || x > x2 || x+width < x1 {
				continue
			}
			active = s.OrderedIDs[i]
			chosen[active] = true
		}
	}
	if chosen[b.previous.ActiveID] {
		active = b.previous.ActiveID
	}
	g.anchor = active
	g.model.SetSelection(chosen, active)
	g.overlay.Repaint()
}

func (g *gridSelection) cancelBox() {
	if b := g.box; b != nil {
		restore := b.previous
		if ids := g.model.Snapshot().OrderedIDs; !gridSameIDs(ids, restore.OrderedIDs) {
			restore.OrderedIDs = ids
			keepVisibleSelection(&restore)
		}
		g.anchor = b.previousAnchor
		g.model.SetSelection(restore.Selection, restore.ActiveID)
		g.stopBox()
	}
}

func (g *gridSelection) stopBox() {
	if g.stopTick != nil {
		g.stopTick()
		g.stopTick = nil
	}
	if g.box != nil {
		g.box = nil
		g.overlay.Repaint()
	}
}

func (g *gridSelection) drawBox(p *ui.Painter, _ ui.Rect) {
	if b := g.box; b != nil && b.moved {
		startY := b.startY + gridPadding - g.scroll.Y()
		bounds := g.grid.Bounds()
		x1, x2 := max(0, min(b.from.X, b.end.X)), min(bounds.W, max(b.from.X, b.end.X))
		y1, y2 := max(0, min(startY, b.end.Y)), min(bounds.H, max(startY, b.end.Y))
		if x2 > x1 && y2 > y1 {
			p.StrokeDashed(ui.Rect{X: x1, Y: y1, W: x2 - x1, H: y2 - y1}, style.Palette.Accent, 0, 2)
		}
	}
}
