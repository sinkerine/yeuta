package library

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/egoist/mygo/style"

	"github.com/egoist/mygo/ui"
	"github.com/sinkerine/yeuta/api"
)

// UploadTarget identifies the receiver under the pointer. Zero is the grid;
// manual collections register their positive ID on the corresponding row.
type UploadTarget struct {
	CollectionID   int64
	CollectionName string
	Refusal        string
}

// DroppedFile holds a platform streaming operation, never an in-memory copy.
// The desktop adapter captures a path; the browser adapter captures a File.
type DroppedFile struct {
	Name     string
	Size     int64
	Validate func() error
	Put      func(context.Context, string) (api.UploadResult, error)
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
	clip   func() ui.Rect
	target UploadTarget
}

// Register ties the target lifetime to the mounted element's view.
func (d *FileDrops) Register(element ui.Element, target UploadTarget) {
	d.uploadRegister(element, target, nil)
}

func (d *FileDrops) uploadRegister(element ui.Element, target UploadTarget, clip func() ui.Rect) {
	entry := &fileDropTarget{bounds: element.Bounds, target: target, clip: clip}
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
	element.OnFileDrop(func(paths []string) {
		if d.Receive != nil && d.NativeFiles != nil {
			d.Receive(target, d.NativeFiles(paths))
		}
	})
}

// Deliver resolves a captured web drop in mygo window coordinates, on the UI
// thread. The shell registers a refusal target behind the specific targets.
func (d *FileDrops) Deliver(at ui.Point, files []DroppedFile) bool {
	if d.Receive == nil || len(files) == 0 {
		return false
	}
	for i := len(d.targets) - 1; i >= 0; i-- {
		entry := d.targets[i]
		if uploadContains(entry.bounds(), at) && (entry.clip == nil || uploadContains(entry.clip(), at)) {
			d.Receive(entry.target, files)
			return true
		}
	}
	return false
}

// Upload mounts the per-library upload controller and its status UI.
func Upload(model *Model, drops *FileDrops) {
	if drops == nil {
		return
	}
	type progress struct {
		position, total   int
		name, destination string
		size              int64
		rows              []string
		running           bool
		canceled          bool
		notSent           int
	}
	state := ui.NewSignalFunc(progress{}, func(progress, progress) bool { return false })
	var cancel context.CancelFunc
	mounted := true
	notice := ui.NewSignal("")
	drops.Receive = func(target UploadTarget, files []DroppedFile) {
		if len(files) == 0 {
			return
		}
		if target.Refusal != "" {
			notice.Set(target.Refusal)
			return
		}
		if state.Peek().running {
			notice.Set("Finish or cancel the current drop before dropping more files.")
			return
		}
		notice.Set("")
		model.editGeneration++
		ctx, stop := context.WithCancel(model.Context())
		cancel = stop
		destination := "library"
		if target.CollectionID > 0 {
			destination = "collection " + target.CollectionName
		}
		publish := func(next progress) {
			model.dispatch(func() {
				if mounted && model.Context().Err() == nil {
					state.Set(next)
				}
			})
		}
		current := progress{total: len(files), running: true, destination: destination}
		state.Set(current)
		go func() {
			defer stop()
			for i, file := range files {
				if ctx.Err() != nil {
					current.canceled = true
					current.notSent = len(files) - i
					break
				}
				current.position, current.name, current.size = i+1, file.Name, file.Size
				publish(current)
				result, err := uploadPut(ctx, model.API(), file)
				message := uploadFailure(ctx, err)
				if err == nil {
					message = "cataloged"
					if result.Duplicate != nil && *result.Duplicate {
						message = "duplicate"
					}
					if target.CollectionID > 0 {
						if err = uploadAddToCollection(ctx, model.API(), target.CollectionID, result.PhotoID); err != nil {
							message += "; not added to collection — " + err.Error()
						} else {
							message += "; added to collection"
						}
					}
				}
				current.rows = append(slices.Clone(current.rows), file.Name+": "+message)
				if ctx.Err() != nil {
					current.canceled = true
					current.notSent = len(files) - (i + 1)
					break
				}
				publish(current)
			}
			current.running = false
			publish(current)
		}()
	}
	ui.OnCleanup(func() {
		drops.Receive = nil
		mounted = false
		if cancel != nil {
			cancel()
		}
	})
	ui.Text(notice.Get).Hidden(func() bool { return notice.Get() == "" })
	ui.Dynamic(func() {
		current := state.Get()
		if current.total == 0 {
			return
		}
		if current.running {
			ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
				message := fmt.Sprintf("Uploading to %s · %d/%d · %s", current.destination, current.position, current.total, current.name)
				if current.size >= 0 && current.name != "" {
					message += fmt.Sprintf(" (%d bytes)", current.size)
				}
				ui.Text(message)
				ui.Button("Cancel uploads").OnClick(func() {
					if cancel != nil {
						cancel()
					}
				})
			})
		} else {
			ui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
				if current.canceled {
					ui.Text(fmt.Sprintf("Upload canceled · %d files not sent · %s", current.notSent, current.destination))
				} else {
					ui.Text(fmt.Sprintf("Upload finished · %d files · %s", len(current.rows), current.destination))
				}
				ui.Button("Dismiss upload results").OnClick(func() { state.Set(progress{}) })
			})
		}
		if len(current.rows) > 0 {
			ui.ScrollView().Style(style.Height(min(89, float32(len(current.rows)*23))), style.Width(style.Fill)).Children(func() {
				for _, row := range current.rows {
					ui.Text(row)
				}
			})
		}
	})
}

func uploadContains(b ui.Rect, at ui.Point) bool {
	return at.X >= b.X && at.X < b.X+b.W && at.Y >= b.Y && at.Y < b.Y+b.H
}

func uploadPut(ctx context.Context, service API, file DroppedFile) (api.UploadResult, error) {
	if err := ctx.Err(); err != nil {
		return api.UploadResult{}, err
	}
	if file.Put == nil {
		return api.UploadResult{}, fmt.Errorf("file is unavailable")
	}
	if file.Validate != nil {
		if err := file.Validate(); err != nil {
			return api.UploadResult{}, err
		}
	}
	ticket, err := service.CreateUpload(ctx, api.CreateUploadRequest{FileName: file.Name})
	if err != nil {
		return api.UploadResult{}, err
	}
	result, err := file.Put(ctx, ticket.UploadURL)
	if err == nil && result.PhotoID <= 0 {
		err = fmt.Errorf("server did not return a cataloged photo")
	}
	return result, err
}

func uploadFailure(ctx context.Context, err error) string {
	if err == nil {
		return ""
	}
	if ctx.Err() != nil {
		return "canceled"
	}
	var refusal api.Error
	if errors.As(err, &refusal) {
		return "refused — " + refusal.Message
	}
	return "transfer failed — " + err.Error()
}

func uploadAddToCollection(ctx context.Context, service API, id, photoID int64) error {
	var conflict error
	for range 3 {
		err := uploadAddWithCurrentRevision(ctx, service, id, photoID)
		var domain api.Error
		if !errors.As(err, &domain) || domain.Code != api.Conflict {
			return err
		}
		conflict = err
	}
	return conflict
}

func uploadAddWithCurrentRevision(ctx context.Context, service API, id, photoID int64) error {
	collections, err := service.ListCollections(ctx)
	if err != nil {
		return err
	}
	for _, collection := range collections.Collections {
		if collection.ID != id || collection.Kind != api.CollectionKindManual {
			continue
		}
		target := api.Target{PhotoIDs: []int64{photoID}}
		result, err := service.UpdateCollection(ctx, api.UpdateCollectionRequest{Action: api.CollectionActionAdd, CollectionID: &id, BaseRevision: &collection.Revision, Target: &target}, 0)
		if err != nil {
			return err
		}
		if result.Batch == nil || len(result.Batch.Items) != 1 {
			return fmt.Errorf("server did not return a collection membership result")
		}
		item := result.Batch.Items[0]
		alreadyMember := item.Status == "skipped" && item.Reason == "no change"
		if item.PhotoID != photoID || (item.Status != "applied" && !alreadyMember) {
			return fmt.Errorf("%s: %s", item.Status, item.Reason)
		}
		return nil
	}
	return fmt.Errorf("manual collection is unavailable")
}
