package library

import (
	"context"
	"fmt"
	"slices"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/sinkerine/yeuta/api"
)

type detailsLensOutcome struct {
	preview *api.TargetPreview
	batch   *api.BatchResult
	jobs    []api.QueuedBatch
}

func detailsLensControls(model *Model, nav *DetailsNavigation, photo *ui.Signal[detailsResult[api.Photo]], equipment *ui.Signal[detailsResult[api.ListEquipmentResult]], refresh func()) {
	profile := ui.NewSignal("")
	busy, problem := ui.NewSignal(false), ui.NewSignal("")
	outcome := ui.NewSignalFunc(detailsLensOutcome{}, func(a, b detailsLensOutcome) bool { return false })
	var captured api.SetLensProfileRequest
	var capturedQuery uint64
	run := func(request api.SetLensProfileRequest) {
		state := model.Snapshot()
		if !state.CanTargetSelection() {
			return
		}
		if !request.DryRun {
			model.editGeneration++
		}
		busy.Set(true)
		problem.Set("")
		outcome.Set(detailsLensOutcome{})
		StartAction(model, func(ctx context.Context, service API) (detailsLensOutcome, error) {
			return detailsSetLens(ctx, service, request)
		}, func(result detailsLensOutcome, err error) {
			busy.Set(false)
			if err != nil {
				problem.Set(err.Error())
			}
			if result.preview != nil && err == nil {
				captured, capturedQuery = request, state.QueryRevision
			}
			outcome.Set(result)
			if !request.DryRun || result.batch != nil {
				refresh()
			}
		})
	}
	begin := func(selection, clear bool) {
		ids := detailsLensTarget(model.Snapshot(), selection)
		value := profile.Peek()
		if len(ids) == 0 || (!clear && value == "") {
			return
		}
		request := api.SetLensProfileRequest{TargetWriteRequest: api.TargetWriteRequest{Target: api.Target{PhotoIDs: ids}, DryRun: len(ids) > 1}}
		if !clear {
			request.ProfileID = &value
		}
		run(request)
	}
	ui.Show(func() bool { return model.State().ActiveID != 0 || len(model.State().Selection) > 0 }, func() {
		detailsText("Lens override")
		detailsReadStatus(equipment)
		ui.SelectNamed(profile, func() []string {
			values := []string{""}
			for _, p := range equipment.Get().value.Profiles {
				if p.Kind == "lens" && p.Enabled {
					values = append(values, p.ID)
				}
			}
			return values
		}, func(value string) string {
			if value == "" {
				return "Choose lens profile"
			}
			return value
		}).Label("Choose lens profile").Style(style.Width(style.Fill))
		allowed := func(selection bool) bool {
			s := model.State()
			if !s.CanTargetSelection() {
				return false
			}
			if selection {
				for _, selected := range s.Selection {
					if selected {
						return true
					}
				}
				return false
			}
			return s.ActiveID != 0 && photo.Get().value.ID == s.ActiveID
		}
		disabled := func(selection, clear bool) bool {
			if busy.Get() || outcome.Get().preview != nil || !allowed(selection) {
				return true
			}
			if clear {
				return false
			}
			for _, p := range equipment.Get().value.Profiles {
				if p.Kind == "lens" && p.Enabled && profile.Get() == p.ID {
					return false
				}
			}
			return true
		}
		for _, choice := range []struct {
			label            string
			selection, clear bool
		}{
			{"Apply to active photo", false, false}, {"Clear active override", false, true},
			{"Apply to selection", true, false}, {"Clear selection overrides", true, true},
		} {
			ui.Button(choice.label).Style(style.Width(style.Fill)).Disabled(func() bool { return disabled(choice.selection, choice.clear) }).OnClick(func() { begin(choice.selection, choice.clear) })
		}
	})
	detailsProblem(problem.Get)
	ui.Dynamic(func() {
		result := outcome.Get()
		if preview := result.preview; preview != nil {
			verb := "Set lens override"
			if captured.ProfileID == nil {
				verb = "Clear lens override"
			}
			detailsText(fmt.Sprintf("%s for %d photos?", verb, preview.Count))
			for _, name := range preview.FileNames {
				detailsText(name)
			}
			canConfirm := func() bool { s := model.State(); return s.CanTargetSelection() && s.QueryRevision == capturedQuery }
			ui.Button("Confirm lens change").Disabled(func() bool { return !canConfirm() }).OnClick(func() {
				if !canConfirm() {
					return
				}
				request := captured
				request.DryRun = false
				run(request)
			})
			ui.Button("Discard preview").OnClick(func() { outcome.Set(detailsLensOutcome{}) })
		}
		if result.batch != nil {
			detailsBatch(result.batch)
		}
		for _, job := range result.jobs {
			ui.Button(fmt.Sprintf("Open queued job #%d (%d photos)", job.JobID, job.Count)).OnClick(func() { nav.ShowJobs(job.JobID) })
		}
	})
}

func detailsLensTarget(state State, selection bool) []int64 {
	if !state.CanTargetSelection() {
		return nil
	}
	if !selection {
		if state.ActiveID == 0 {
			return nil
		}
		return []int64{state.ActiveID}
	}
	ids := make([]int64, 0, len(state.Selection))
	for id, selected := range state.Selection {
		if selected {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

// The server caps explicit targets. Keep the captured IDs even when the grid
// changes, share an operation ID across inline chunks, and never substitute a
// live folder or filter for the selection the user confirmed.
func detailsSetLens(ctx context.Context, service API, request api.SetLensProfileRequest) (detailsLensOutcome, error) {
	var outcome detailsLensOutcome
	for chunk := range slices.Chunk(request.Target.PhotoIDs, api.MaxExplicitTargetPhotos) {
		request.Target.PhotoIDs = chunk
		result, err := service.SetLensProfile(ctx, request, 0)
		if err != nil {
			return outcome, err
		}
		switch {
		case result.Preview != nil:
			if outcome.preview == nil {
				outcome.preview = &api.TargetPreview{}
			}
			outcome.preview.Count += result.Preview.Count
			for _, name := range result.Preview.FileNames {
				if len(outcome.preview.FileNames) < api.TargetPreviewFileNames {
					outcome.preview.FileNames = append(outcome.preview.FileNames, name)
				}
			}
		case result.Batch != nil:
			if outcome.batch == nil {
				outcome.batch = &api.BatchResult{OperationID: result.Batch.OperationID}
			}
			outcome.batch.Applied += result.Batch.Applied
			outcome.batch.Skipped += result.Batch.Skipped
			outcome.batch.Failed += result.Batch.Failed
			outcome.batch.Items = append(outcome.batch.Items, result.Batch.Items...)
			if result.Batch.OperationID > 0 {
				id := result.Batch.OperationID
				request.OperationID = &id
			}
		case result.Queued != nil:
			outcome.jobs = append(outcome.jobs, *result.Queued)
		case result.Collection != nil:
			return outcome, fmt.Errorf("server returned a collection instead of a lens change result")
		default:
			return outcome, fmt.Errorf("server did not return a lens change result")
		}
	}
	return outcome, nil
}
