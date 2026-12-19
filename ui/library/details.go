package library

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/sinkerine/yeuta/api"
)

type detailsPage struct {
	view      string
	folder    api.FolderRef
	folderSet bool
	jobID     int64
}

// DetailsNavigation can be shared by the sidebar and the details panel. Call
// its methods on the UI thread, without modifying the grid's source or selection.
type DetailsNavigation struct{ page *ui.Signal[detailsPage] }

func NewDetailsNavigation() *DetailsNavigation {
	return &DetailsNavigation{ui.NewSignal(detailsPage{view: "Photo"})}
}
func (n *DetailsNavigation) ShowPhoto()   { n.page.Set(detailsPage{view: "Photo"}) }
func (n *DetailsNavigation) ShowFolders() { n.page.Set(detailsPage{view: "Folders"}) }
func (n *DetailsNavigation) ShowFolder(folder api.FolderRef) {
	n.page.Set(detailsPage{view: "Folders", folder: folder, folderSet: true})
}
func (n *DetailsNavigation) ShowEquipment() { n.page.Set(detailsPage{view: "Equipment"}) }

// ShowJobs opens the job list. Pass a positive ID to open that job directly.
func (n *DetailsNavigation) ShowJobs(jobID int64) {
	n.page.Set(detailsPage{view: "Jobs", jobID: jobID})
}

func Details(model *Model) { DetailsWithNavigation(model, NewDetailsNavigation()) }

func DetailsWithNavigation(model *Model, navigation *DetailsNavigation) {
	ui.Text("Details").Style(style.FontSize(17), style.FontWeight(style.Bold))
	ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Gap(4)).Children(func() {
		ui.Button("Photo").OnClick(navigation.ShowPhoto)
		ui.Button("Folders").OnClick(func() {
			if source := model.Snapshot().Filter.Source; source != nil && source.Folder != nil {
				navigation.ShowFolder(*source.Folder)
				return
			}
			navigation.ShowFolders()
		})
		ui.Button("Equipment").OnClick(navigation.ShowEquipment)
		ui.Button("Jobs").OnClick(func() { navigation.ShowJobs(0) })
	})
	ui.ScrollView().Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill)).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
			ui.DynamicOn(navigation.page.Get, func(page detailsPage) {
				switch page.view {
				case "Folders":
					detailsFolders(model, page)
				case "Equipment":
					detailsEquipment(model)
				case "Jobs":
					detailsJobs(model, navigation, page.jobID)
				default:
					detailsPhoto(model, navigation)
				}
			})
		})
	})
}

type detailsResult[T any] struct {
	value   T
	loading bool
	problem string
}

type detailsReadKey[K comparable] struct {
	target           K
	revision, reload uint64
	skip             bool
}

// The read is scoped to the mounted view and the current input. In-place
// refreshes keep the last authoritative value visible, unlike target changes.
func detailsRead[K comparable, T any](model *Model, key func() detailsReadKey[K], read func(context.Context, K) (T, error)) *ui.Signal[detailsResult[T]] {
	result := ui.NewSignalFunc(detailsResult[T]{}, func(a, b detailsResult[T]) bool { return false })
	var cancel context.CancelFunc
	ui.OnCleanup(func() {
		if cancel != nil {
			cancel()
		}
	})
	ui.Watch(key, func(next, previous detailsReadKey[K]) {
		if cancel != nil {
			cancel()
		}
		current := result.Peek()
		if next.target != previous.target {
			current = detailsResult[T]{}
		}
		if next.skip || model.API() == nil {
			result.Set(detailsResult[T]{})
			return
		}
		current.loading = true
		current.problem = ""
		result.Set(current)
		ctx, stop := context.WithCancel(model.ctx)
		cancel = stop
		go func() {
			value, err := read(ctx, next.target)
			model.dispatch(func() {
				if ctx.Err() != nil || key() != next {
					return
				}
				current.loading = false
				if err != nil {
					current.problem = err.Error()
				} else {
					current.value = value
				}
				result.Set(current)
			})
		}()
	})
	return result
}

func detailsReadStatus[T any](result *ui.Signal[detailsResult[T]]) {
	ui.Text("Loading…").Hidden(func() bool { return !result.Get().loading })
	detailsProblem(func() string { return result.Get().problem })
}

func detailsProblem(message func() string) {
	ui.Text(message).Style(style.Width(style.Fill)).Hidden(func() bool { return message() == "" })
}

func detailsText(message string) { ui.Text(message).Style(style.Width(style.Fill)) }

func detailsLocalTime(value time.Time) string { return value.Local().Format("2006-01-02 15:04:05 MST") }

func detailsPhoto(model *Model, nav *DetailsNavigation) {
	refresh := ui.NewSignal(uint64(0))
	photo := detailsRead(model, func() detailsReadKey[int64] {
		s := model.State()
		return detailsReadKey[int64]{target: s.ActiveID, revision: s.Invalidation, reload: refresh.Get(), skip: s.ActiveID == 0}
	}, func(ctx context.Context, id int64) (api.Photo, error) {
		return model.API().GetPhoto(ctx, api.GetPhotoRequest{PhotoID: id})
	})
	equipment := detailsRead(model, func() detailsReadKey[bool] {
		s := model.State()
		return detailsReadKey[bool]{revision: s.Invalidation, skip: s.ActiveID == 0 && len(s.Selection) == 0}
	}, func(ctx context.Context, _ bool) (api.ListEquipmentResult, error) {
		return model.API().ListEquipment(ctx)
	})
	ui.Show(func() bool { return model.State().ActiveID == 0 }, func() { detailsText("Select a photo") }, func() {
		detailsReadStatus(photo)
		ui.Dynamic(func() {
			p := photo.Get().value
			if p.ID != 0 && p.ID == model.State().ActiveID {
				detailsPhotoMetadata(p)
				for _, profile := range equipment.Get().value.Profiles {
					if profile.Kind == "camera" && profile.ID == p.CameraProfileID && profile.ColorCalibrationAvailable != nil {
						detailsText(detailsCalibration(*profile.ColorCalibrationAvailable))
						break
					}
				}
			}
		})
	})
	detailsLensControls(model, nav, photo, equipment, func() { refresh.Set(refresh.Peek() + 1) })
}

func detailsPhotoMetadata(p api.Photo) {
	m := p.Metadata
	detailsText(fmt.Sprintf("Photo #%d", p.ID))
	for _, field := range []struct{ label, value string }{
		{"Camera", strings.TrimSpace(strings.Join([]string{m.CameraMake, m.CameraModel}, " "))},
		{"Lens", m.LensName}, {"Lens ID", m.LensID}, {"Orientation", m.Orientation},
		{"Camera profile", p.CameraProfileID}, {"Lens profile", p.LensProfileID}, {"Lens override", p.LensProfileOverride},
	} {
		if field.value != "" {
			detailsText(field.label + ": " + field.value)
		}
	}
	if m.CapturedAt != nil {
		detailsText("Captured: " + detailsLocalTime(*m.CapturedAt))
	} else if m.CapturedLocal != "" {
		detailsText("Captured: " + m.CapturedLocal)
	}
	if !p.ImportedAt.IsZero() {
		detailsText("Imported: " + detailsLocalTime(p.ImportedAt))
	}
	if p.EditedAt != nil {
		detailsText("Edited: " + detailsLocalTime(*p.EditedAt))
	}
	if m.Width > 0 && m.Height > 0 {
		detailsText(fmt.Sprintf("%d × %d px", m.Width, m.Height))
	}
	if m.ISO > 0 {
		detailsText(fmt.Sprintf("ISO %d", m.ISO))
	}
	if m.Aperture > 0 {
		detailsText(fmt.Sprintf("Aperture: f/%g", m.Aperture))
	}
	if m.ShutterSeconds > 0 {
		detailsText(fmt.Sprintf("Shutter: %g s", m.ShutterSeconds))
	}
	if m.FocalMM > 0 {
		detailsText(fmt.Sprintf("Focal length: %g mm", m.FocalMM))
	}
	detailsText(fmt.Sprintf("Rating: %d · Flag: %s · Label: %s", p.Rating, p.Flag, p.ColorLabel))
	if len(p.Tags) > 0 {
		detailsText("Tags: " + strings.Join(p.Tags, ", "))
	}
	if p.DevelopStatus != "" {
		detailsText("Develop: " + strings.ReplaceAll(p.DevelopStatus, "_", " "))
	}
	if p.Error != "" {
		detailsText(p.Error)
	}
	available := false
	for _, file := range p.Files {
		available = available || file.Available
	}
	if !available {
		detailsText("Missing original")
	}
	for _, file := range p.Files {
		detailsText(file.Computer + " · " + strings.TrimSuffix(file.Root, "/") + "/" + file.RelPath)
		status := "Available"
		if !file.Available {
			status = "Missing"
		}
		detailsText(fmt.Sprintf("%s · %d bytes", status, file.Size))
		if !file.MTime.IsZero() {
			detailsText("Modified: " + detailsLocalTime(file.MTime))
		}
	}
}

func detailsCalibration(available bool) string {
	if available {
		return "Color calibration available"
	}
	return "Color calibration missing; using baseline color"
}
