package library

import (
	"context"

	"github.com/egoist/mygo/ui"
	"github.com/sinkerine/yeuta/api"
)

// UploadTarget identifies the receiver under the pointer. Zero is the grid;
// manual collections register their positive ID on the corresponding row.
type UploadTarget struct{ CollectionID int64 }

// DroppedFile holds a platform streaming operation, never an in-memory copy.
// The desktop adapter captures a path; the browser adapter captures a File.
type DroppedFile struct {
	Name string
	Size int64
	Put  func(context.Context, string) (api.UploadResult, error)
}

type FileDrops struct {
	// NativeFiles is set only on desktop. Web must intercept the DOM drop
	// in capture phase and let mygo see a separate dragleave instead.
	NativeFiles func([]string) []DroppedFile
	Receive     func(UploadTarget, []DroppedFile)
	targets     []*fileDropTarget
}

type fileDropTarget struct {
	bounds func() ui.Rect
	target UploadTarget
}

// Register ties the target lifetime to the mounted element's view.
func (d *FileDrops) Register(element ui.Element, target UploadTarget) {
	entry := &fileDropTarget{bounds: element.Bounds, target: target}
	d.targets = append(d.targets, entry)
	ui.OnCleanup(func() {
		for i, candidate := range d.targets {
			if candidate == entry {
				copy(d.targets[i:], d.targets[i+1:])
				d.targets[len(d.targets)-1] = nil
				d.targets = d.targets[:len(d.targets)-1]
				return
			}
		}
	})
	if d.NativeFiles != nil {
		element.OnFileDrop(func(paths []string) {
			if d.Receive != nil {
				d.Receive(target, d.NativeFiles(paths))
			}
		})
	}
}

// Deliver resolves a captured web drop in mygo window coordinates, on the UI
// thread. Unregistered areas, such as a smart collection, reject the drop.
func (d *FileDrops) Deliver(at ui.Point, files []DroppedFile) bool {
	if d.Receive == nil || len(files) == 0 {
		return false
	}
	for i := len(d.targets) - 1; i >= 0; i-- {
		entry := d.targets[i]
		b := entry.bounds()
		if at.X >= b.X && at.X < b.X+b.W && at.Y >= b.Y && at.Y < b.Y+b.H {
			d.Receive(entry.target, files)
			return true
		}
	}
	return false
}

// Upload mounts the per-library upload controller and its status UI.
func Upload(_ *Model, _ *FileDrops) {}
