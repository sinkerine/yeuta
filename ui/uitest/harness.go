// Package uitest mounts the real Yeuta Shell in a headless mygo ui.Tester
// for benchmarks and tests outside ui/ without leaking mygo imports.
package uitest

import (
	"context"
	"fmt"
	"image/color"
	"strings"
	"sync"
	"time"

	myui "github.com/egoist/mygo/ui"
	"github.com/sinkerine/yeuta/client"
	"github.com/sinkerine/yeuta/ui"
	"github.com/sinkerine/yeuta/ui/library"
)

// MountedClient mounts the real Yeuta Shell and live event stream in a headless
// mygo ui.Tester window against a real client.Client.
type MountedClient struct {
	cancel     context.CancelFunc
	model      *library.Model
	tester     *myui.Tester
	dispatches chan func()
	wg         sync.WaitGroup
}

func NewMountedClient(ctx context.Context, c *client.Client) *MountedClient {
	childCtx, cancel := context.WithCancel(ctx)
	dispatches := make(chan func(), 4096)
	dispatch := func(fn func()) {
		select {
		case dispatches <- fn:
		case <-childCtx.Done():
		}
	}
	model := library.NewModel(childCtx, c, dispatch)
	tester := myui.NewTester(ui.Shell(model), 1120, 720)
	m := &MountedClient{
		cancel:     cancel,
		model:      model,
		tester:     tester,
		dispatches: dispatches,
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		events := c.WatchEvents(childCtx)
		defer events.Close()
		for range events.Ready() {
			update := events.Take()
			dispatch(func() {
				if childCtx.Err() == nil {
					model.HandleEvents(update)
				}
			})
		}
	}()
	return m
}

func (m *MountedClient) Close() {
	m.cancel()
	m.wg.Wait()
	m.tester.Close()
}

func (m *MountedClient) State() library.State {
	return m.model.Snapshot()
}

func (m *MountedClient) SetSelection(ids map[int64]bool, active int64) {
	m.model.SetSelection(ids, active)
	m.tester.Frame()
}

func (m *MountedClient) Drain() {
	ran := false
	for {
		select {
		case fn := <-m.dispatches:
			fn()
			ran = true
		default:
			if ran {
				m.tester.Frame()
			}
			return
		}
	}
}

// Wait drains UI dispatches and advances frames until cond returns true or
// timeout elapses. It wakes immediately when a dispatch arrives.
func (m *MountedClient) Wait(timeout time.Duration, cond func() bool) error {
	m.Drain()
	if cond() {
		return nil
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case fn := <-m.dispatches:
			fn()
			m.Drain()
			m.tester.Frame()
			if cond() {
				return nil
			}
		case <-tick.C:
			m.Drain()
			m.tester.Frame()
			if cond() {
				return nil
			}
		case <-deadline.C:
			m.Drain()
			m.tester.Frame()
			if cond() {
				return nil
			}
			return fmt.Errorf("condition not met within %s", timeout)
		}
	}
}

func (m *MountedClient) Click(label string) error {
	return m.tester.Click(label)
}

func (m *MountedClient) Focus(label string) error {
	return m.tester.Focus(label)
}

func (m *MountedClient) Type(text string) {
	m.tester.Type(text)
}

func (m *MountedClient) ReplaceText(label, text string) error {
	if err := m.tester.Click(label); err != nil {
		return err
	}
	m.tester.Key(myui.Cmd, myui.KeyA)
	m.tester.Key(0, myui.KeyBackspace)
	m.tester.Type(text)
	return nil
}

func (m *MountedClient) PressKey(key string) error {
	var k myui.Key
	switch key {
	case "0":
		k = myui.Key0
	case "1":
		k = myui.Key1
	case "2":
		k = myui.Key2
	case "3":
		k = myui.Key3
	case "4":
		k = myui.Key4
	case "5":
		k = myui.Key5
	case "p":
		k = myui.KeyP
	case "x":
		k = myui.KeyX
	case "u":
		k = myui.KeyU
	case "c":
		k = myui.KeyC
	case "escape":
		k = myui.KeyEscape
	default:
		return fmt.Errorf("unsupported key %q", key)
	}
	m.tester.Key(0, k)
	return nil
}

func (m *MountedClient) Drag(fromLabel, toLabel string) error {
	fromBox, ok := m.tester.Find(fromLabel)
	if !ok {
		return fmt.Errorf("drag source %q not found", fromLabel)
	}
	toBox, ok := m.tester.Find(toLabel)
	if !ok {
		return fmt.Errorf("drag target %q not found", toLabel)
	}
	m.tester.Drag(
		myui.Point{X: fromBox.X + fromBox.W/2, Y: fromBox.Y + fromBox.H/2},
		myui.Point{X: toBox.X + toBox.W/2, Y: toBox.Y + toBox.H/2},
	)
	return nil
}

func (m *MountedClient) Texts() []string {
	return m.tester.Texts()
}

func (m *MountedClient) HasExactText(text string) bool {
	return m.tester.HasExactText(text)
}

func (m *MountedClient) HasText(substr string) bool {
	return m.tester.HasText(substr)
}

func (m *MountedClient) Find(label string) bool {
	_, ok := m.tester.Find(label)
	return ok
}

// CellText returns the summary text currently rendered inside the mounted grid
// cell for photoID, if that cell is mounted and has a summary string.
func (m *MountedClient) CellText(photoID int64) (string, bool) {
	label := fmt.Sprintf("Photo %d", photoID)
	texts := m.tester.Texts()
	for i, text := range texts {
		if text != label {
			continue
		}
		for j := i + 1; j < len(texts); j++ {
			next := texts[j]
			if strings.HasPrefix(next, "Photo ") {
				break
			}
			if strings.Contains(next, "★") {
				return next, true
			}
		}
		return "", true
	}
	return "", false
}

// CellBackground returns the RGBA color sampled near the interior of the
// mounted grid cell for photoID, verifying painted visual state.
func (m *MountedClient) CellBackground(photoID int64) (color.RGBA, bool) {
	box, ok := m.tester.Find(fmt.Sprintf("Photo %d", photoID))
	if !ok || box.W < 10 || box.H < 10 {
		return color.RGBA{}, false
	}
	img := m.tester.Image()
	if img == nil {
		return color.RGBA{}, false
	}
	x := int(box.X + 4)
	y := int(box.Y + 4)
	if x < 0 || y < 0 || x >= img.Bounds().Dx() || y >= img.Bounds().Dy() {
		return color.RGBA{}, false
	}
	return img.RGBAAt(x, y), true
}
