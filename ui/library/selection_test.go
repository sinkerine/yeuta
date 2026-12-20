package library

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/style"

	"github.com/egoist/mygo/ui"
	"github.com/sinkerine/yeuta/api"
)

func selectionTestGrid(t testing.TB, n int) (*Model, *ui.Tester) {
	t.Helper()
	model := NewModel(context.Background(), nil, func(f func()) { f() })
	s := model.Snapshot()
	for i := range n {
		s.OrderedIDs = append(s.OrderedIDs, int64(11+3*i))
	}
	s.Loaded, s.Total = true, n
	model.state.Set(s)
	tester := ui.NewTester(func() { Grid(model) }, 680, 460)
	t.Cleanup(tester.Close)
	return model, tester
}

func selectionTestPoint(t testing.TB, tester *ui.Tester, id int64) ui.Point {
	t.Helper()
	r, ok := tester.Find(fmt.Sprintf("Photo %d", id))
	if !ok {
		t.Fatalf("photo %d not mounted", id)
	}
	return ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}
}

func selectionTestExpect(t *testing.T, model *Model, active int64, ids ...int64) {
	t.Helper()
	want := make(map[int64]bool)
	for _, id := range ids {
		want[id] = true
	}
	s := model.Snapshot()
	if s.ActiveID != active || !maps.Equal(s.Selection, want) {
		t.Fatalf("active=%d selection=%v; want %d %v", s.ActiveID, s.Selection, active, want)
	}
}

func TestSelectionClickToggleAndAnchoredRange(t *testing.T) {
	model, tester := selectionTestGrid(t, 19)
	click := func(id int64, mods ui.Modifiers) {
		tester.HoldModifiers(mods)
		tester.ClickAt(selectionTestPoint(t, tester, id))
		tester.HoldModifiers(0)
	}
	click(14, 0)
	selectionTestExpect(t, model, 14, 14)
	click(20, ui.Cmd)
	selectionTestExpect(t, model, 20, 14, 20)
	click(17, ui.Shift)
	selectionTestExpect(t, model, 17, 17, 20)
	click(11, ui.Shift)
	selectionTestExpect(t, model, 11, 11, 14, 17, 20)
	click(14, ui.Cmd)
	selectionTestExpect(t, model, 14, 11, 17, 20)
}

func TestSelectionKeyboardRangeAllInvertClearAndActive(t *testing.T) {
	model, tester := selectionTestGrid(t, 100000)
	tester.ClickAt(selectionTestPoint(t, tester, 14))
	tester.Key(ui.Shift, ui.KeyRight)
	selectionTestExpect(t, model, 17, 14, 17)
	tester.Key(ui.Shift, ui.KeyLeft)
	selectionTestExpect(t, model, 14, 14)
	tester.Key(ui.Shift, ui.KeyEnd)
	s := model.Snapshot()
	if s.ActiveID != 300008 || len(s.Selection) != 99999 || s.Selection[11] || !s.Selection[200000] {
		t.Fatalf("invalid off-screen range: active=%d size=%d", s.ActiveID, len(s.Selection))
	}
	tester.Key(ui.Cmd, ui.KeyI)
	selectionTestExpect(t, model, 300008, 11)
	tester.Key(ui.Cmd, ui.KeyA)
	s = model.Snapshot()
	if s.ActiveID != 300008 || len(s.Selection) != 100000 || !s.Selection[11] || !s.Selection[300008] {
		t.Fatal("select all lost the active photo or ids")
	}
	tester.Key(0, ui.KeyEscape)
	selectionTestExpect(t, model, 0)
}

func TestSelectionFilterPrunesActiveAndAnchor(t *testing.T) {
	model, tester := selectionTestGrid(t, 16)
	tester.ClickAt(selectionTestPoint(t, tester, 14))
	tester.HoldModifiers(ui.Cmd)
	tester.ClickAt(selectionTestPoint(t, tester, 20))
	tester.HoldModifiers(0)
	s := model.Snapshot()
	s.Filter.Flag = []api.Flag{api.FlagPick}
	s.OrderedIDs = []int64{11, 14, 23, 29}
	s.Total = len(s.OrderedIDs)
	keepVisibleSelection(&s)
	model.state.Set(s)
	tester.Frame()
	selectionTestExpect(t, model, 0, 14)
	tester.HoldModifiers(ui.Shift)
	tester.ClickAt(selectionTestPoint(t, tester, 29))
	selectionTestExpect(t, model, 29, 29)
}

func BenchmarkSelection100000(b *testing.B) {
	for _, name := range []string{"all", "invert"} {
		b.Run(name, func(b *testing.B) {
			_, tester := selectionTestGrid(b, 100000)
			tester.ClickAt(selectionTestPoint(b, tester, 11))
			key := ui.KeyA
			if name == "invert" {
				key = ui.KeyI
			}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				tester.Key(ui.Cmd, key)
			}
		})
	}
}

func TestSelectionBoxFromEmptyAndShiftCell(t *testing.T) {
	for _, name := range []string{"empty", "shift-cell"} {
		t.Run(name, func(t *testing.T) {
			model, tester := selectionTestGrid(t, 1000)
			first := selectionTestPoint(t, tester, 11)
			second := selectionTestPoint(t, tester, 14)
			tester.ClickAt(selectionTestPoint(t, tester, 20))
			start := first
			if name == "empty" {
				start.X = 2
			} else {
				tester.HoldModifiers(ui.Shift)
			}
			tester.PressButton(start, 0, 1)
			tester.MoveTo(second)
			tester.ReleaseButton(second, 0)
			tester.HoldModifiers(0)
			selectionTestExpect(t, model, 14, 11, 14)
		})
	}
}

func TestSelectionBoxScrollsHeldPointerAndEscapeRestores(t *testing.T) {
	model, tester := selectionTestGrid(t, 1000)
	tester.ClickAt(selectionTestPoint(t, tester, 20))
	first := selectionTestPoint(t, tester, 11)
	at := ui.Point{X: first.X, Y: 459}
	tester.PressButton(ui.Point{X: 2, Y: first.Y}, 0, 1)
	tester.MoveTo(at)
	before := len(model.Snapshot().Selection)
	tester.Advance(1400 * time.Millisecond)
	after := model.Snapshot()
	if len(after.Selection) <= before || !after.Selection[11] || !after.Selection[74] {
		t.Fatalf("held edge did not extend selection: before %d, after %v", before, after.Selection)
	}
	tester.Key(0, ui.KeyEscape)
	tester.ReleaseButton(at, 0)
	selectionTestExpect(t, model, 20, 20)
}

func TestSelectionDragUsesPrePressIDs(t *testing.T) {
	for _, test := range []struct {
		name string
		from int64
		want []int64
	}{
		{"selected", 14, []int64{14, 20}},
		{"unselected", 17, []int64{17}},
	} {
		t.Run(test.name, func(t *testing.T) {
			model := NewModel(t.Context(), nil, func(fn func()) { fn() })
			s := model.Snapshot()
			s.OrderedIDs = []int64{11, 14, 17, 20, 23, 26}
			s.Total, s.Loaded = 6, true
			model.state.Set(s)
			model.SetSelection(map[int64]bool{14: true, 20: true}, 20)
			var drop GridPhotoDrag
			tester := ui.NewTester(func() {
				ui.Column().Style(style.Height(style.Fill)).Children(func() {
					ui.Text("Drop here").Style(style.Height(40)).OnDrop(func(v GridPhotoDrag, _ ui.Point) { drop = v })
					Grid(model)
				})
			}, 680, 460)
			defer tester.Close()
			target, ok := tester.Find("Drop here")
			if !ok {
				t.Fatal("drop target missing")
			}
			tester.Drag(selectionTestPoint(t, tester, test.from), ui.Point{X: target.X + target.W/2, Y: target.Y + target.H/2})
			if !slices.Equal(drop.PhotoIDs, test.want) {
				t.Fatalf("drag payload %v, want %v", drop.PhotoIDs, test.want)
			}
		})
	}
}

func TestSelectionShiftBoxCanReleaseAfterSourceScrollsAway(t *testing.T) {
	model, tester := selectionTestGrid(t, 1000)
	first := selectionTestPoint(t, tester, 11)
	tester.HoldModifiers(ui.Shift)
	tester.PressButton(first, 0, 1)
	edge := ui.Point{X: first.X + 20, Y: 459}
	tester.MoveTo(edge)
	tester.Advance(1800 * time.Millisecond)
	if bounds, ok := tester.Find("Photo 11"); !ok || bounds.Y+bounds.H >= 0 {
		t.Fatalf("shift-box source should stay mounted out of view until release: %+v, mounted=%t", bounds, ok)
	}
	tester.ReleaseButton(edge, 0)
	tester.HoldModifiers(0)
	before := maps.Clone(model.Snapshot().Selection)
	if !before[74] || !before[11] {
		t.Fatalf("shift box did not select offscreen IDs: %v", before)
	}
	tester.Advance(1400 * time.Millisecond)
	if !maps.Equal(model.Snapshot().Selection, before) {
		t.Fatal("box kept scrolling after release")
	}
	tester.Key(0, ui.KeyEscape)
	selectionTestExpect(t, model, 0)
}

func TestSelectionMouseCommandsAndKeyboardToggle(t *testing.T) {
	model, tester := selectionTestGrid(t, 8)
	tester.ClickAt(selectionTestPoint(t, tester, 17))
	tester.Key(ui.Cmd, ui.KeyRight)
	selectionTestExpect(t, model, 20, 17)
	tester.Key(ui.Cmd, ui.KeySpace)
	selectionTestExpect(t, model, 20, 17, 20)
	tester.Key(ui.Cmd, ui.KeySpace)
	selectionTestExpect(t, model, 20, 17)
	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	click("Invert selection")
	selectionTestExpect(t, model, 20, 11, 14, 20, 23, 26, 29, 32)
	click("Select all")
	selectionTestExpect(t, model, 20, 11, 14, 17, 20, 23, 26, 29, 32)
	click("Clear selection")
	selectionTestExpect(t, model, 0)
}

func TestSelectionShiftUpAndDownUseGridColumns(t *testing.T) {
	model, tester := selectionTestGrid(t, 30)
	tester.ClickAt(selectionTestPoint(t, tester, 14))
	tester.Key(ui.Shift, ui.KeyDown)
	selectionTestExpect(t, model, 23, 14, 17, 20, 23)
	tester.Key(ui.Shift, ui.KeyUp)
	selectionTestExpect(t, model, 14, 14)
}

func TestSelectionBoxRefetchSameOrderAndChangedOrder(t *testing.T) {
	t.Run("same-ids-new-slice", func(t *testing.T) {
		model, tester := selectionTestGrid(t, 20)
		first := selectionTestPoint(t, tester, 11)
		second := selectionTestPoint(t, tester, 14)
		third := selectionTestPoint(t, tester, 17)
		tester.ClickAt(selectionTestPoint(t, tester, 20))
		selectionTestExpect(t, model, 20, 20)

		tester.PressButton(ui.Point{X: 2, Y: first.Y}, 0, 1)
		tester.MoveTo(second)
		selectionTestExpect(t, model, 14, 11, 14)

		// Refetch delivers the exact same IDs in a newly allocated slice with
		// incremented Invalidation/QueryRevision before pointer release.
		s := model.Snapshot()
		s.OrderedIDs = slices.Clone(s.OrderedIDs)
		s.Invalidation++
		s.QueryRevision++
		model.state.Set(s)
		tester.Frame()

		tester.MoveTo(third)
		tester.ReleaseButton(third, 0)
		selectionTestExpect(t, model, 17, 11, 14, 17)
	})

	t.Run("changed-order-cancels-box", func(t *testing.T) {
		model, tester := selectionTestGrid(t, 20)
		first := selectionTestPoint(t, tester, 11)
		second := selectionTestPoint(t, tester, 14)
		third := selectionTestPoint(t, tester, 17)
		tester.ClickAt(selectionTestPoint(t, tester, 20))
		selectionTestExpect(t, model, 20, 20)

		tester.PressButton(ui.Point{X: 2, Y: first.Y}, 0, 1)
		tester.MoveTo(second)
		selectionTestExpect(t, model, 14, 11, 14)

		// Refetch delivers the same IDs in a different order before release.
		s := model.Snapshot()
		reordered := slices.Clone(s.OrderedIDs)
		reordered[0], reordered[1] = reordered[1], reordered[0]
		s.OrderedIDs = reordered
		s.Invalidation++
		s.QueryRevision++
		model.state.Set(s)
		tester.Frame()

		tester.MoveTo(third)
		tester.ReleaseButton(third, 0)
		selectionTestExpect(t, model, 20, 20)
	})
}

func TestSelectionShiftClickAcrossUnmountedRows(t *testing.T) {
	model, tester := selectionTestGrid(t, 1000)
	tester.ClickAt(selectionTestPoint(t, tester, 14))
	selectionTestExpect(t, model, 14, 14)

	// Scroll down until row 0 (Photo 14) is unmounted and a far-away row is visible inside the viewport.
	targetID := model.Snapshot().OrderedIDs[150]
	for range 400 {
		if r, mounted := tester.Find(fmt.Sprintf("Photo %d", targetID)); mounted && r.Y >= 40 && r.Y+r.H <= 440 {
			break
		}
		tester.Scroll(ui.Point{X: 200, Y: 200}, 0, 80)
	}
	if _, anchorMounted := tester.Find("Photo 14"); anchorMounted {
		t.Fatal("anchor row is still mounted; test must span unmounted rows")
	}
	targetPt := selectionTestPoint(t, tester, targetID)
	tester.HoldModifiers(ui.Shift)
	tester.ClickAt(targetPt)
	tester.HoldModifiers(0)

	s := model.Snapshot()
	want := make(map[int64]bool, 150)
	for _, id := range s.OrderedIDs[1:151] {
		want[id] = true
	}
	if s.ActiveID != targetID || !maps.Equal(s.Selection, want) {
		t.Fatalf("active=%d (want %d), len(selection)=%d (want %d)", s.ActiveID, targetID, len(s.Selection), len(want))
	}
}
