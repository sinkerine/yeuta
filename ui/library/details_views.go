package library

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/sinkerine/yeuta/api"
)

func detailsFolders(model *Model, page detailsPage) {
	var request api.ListLibraryFoldersRequest
	if page.folderSet {
		folder := page.folder
		request.Folder = &folder
	}
	folders := detailsRead(model, func() detailsReadKey[bool] { return detailsReadKey[bool]{revision: model.State().Invalidation} }, func(ctx context.Context, _ bool) (api.ListLibraryFoldersResult, error) {
		return model.API().ListLibraryFolders(ctx, request)
	})
	detailsReadStatus(folders)
	ui.Dynamic(func() {
		result := folders.Get()
		if len(result.value.Folders) == 0 && !result.loading && result.problem == "" {
			detailsText("No folders")
		}
		for _, folder := range result.value.Folders {
			name := folder.Root
			if folder.Path != "" && folder.Path != "." {
				name += "/" + folder.Path
			}
			detailsText(name)
			state := "Not watched"
			if folder.Watched {
				state = "Watched"
			}
			detailsText(fmt.Sprintf("%s · %d photos · %s", folder.Computer, folder.PhotoCount, state))
			if folder.LastScanAt != nil {
				detailsText("Last scan: " + detailsLocalTime(*folder.LastScanAt))
			}
			if folder.LastError != "" {
				detailsText(folder.LastError)
			}
			for _, problem := range folder.Problems {
				detailsText(fmt.Sprintf("%s · %s: %s", problem.Path, problem.Code, problem.Reason))
			}
		}
	})
}

func detailsEquipment(model *Model) {
	refresh := ui.NewSignal(uint64(0))
	equipment := detailsRead(model, func() detailsReadKey[bool] {
		return detailsReadKey[bool]{revision: model.State().Invalidation, reload: refresh.Get()}
	}, func(ctx context.Context, _ bool) (api.ListEquipmentResult, error) {
		return model.API().ListEquipment(ctx)
	})
	busy, problem := ui.NewSignal(false), ui.NewSignal("")
	ui.Button("Reload equipment").Disabled(busy).OnClick(func() {
		busy.Set(true)
		problem.Set("")
		StartAction(model, func(ctx context.Context, service API) (api.ReloadEquipmentResult, error) {
			return service.ReloadEquipment(ctx, api.ReloadEquipmentRequest{})
		}, func(_ api.ReloadEquipmentResult, err error) {
			busy.Set(false)
			if err != nil {
				problem.Set(err.Error())
				return
			}
			refresh.Set(refresh.Peek() + 1)
		})
	})
	detailsProblem(problem.Get)
	detailsReadStatus(equipment)
	ui.Dynamic(func() {
		result := equipment.Get()
		if len(result.value.Errors) == 0 && !result.loading && result.problem == "" {
			detailsText("No equipment errors")
		}
		for _, issue := range result.value.Errors {
			detailsText(issue.File + ": " + issue.Message)
		}
		for _, profile := range result.value.Profiles {
			state := "Disabled"
			if profile.Enabled {
				state = "Enabled"
			}
			name := fmt.Sprintf("%s · %s · v%d · %s", profile.ID, profile.Kind, profile.Version, state)
			if profile.ColorCalibrationAvailable != nil {
				name += " · " + detailsCalibration(*profile.ColorCalibrationAvailable)
			}
			detailsText(name)
		}
	})
}

func detailsJobs(model *Model, nav *DetailsNavigation, id int64) {
	reload := ui.NewSignal(uint64(0))
	refresh := func() { reload.Set(reload.Peek() + 1) }
	ui.Button("Refresh jobs").OnClick(refresh)
	if id == 0 {
		jobs := detailsRead(model, func() detailsReadKey[bool] {
			return detailsReadKey[bool]{revision: model.State().Invalidation, reload: reload.Get()}
		}, func(ctx context.Context, _ bool) (api.ListJobsResult, error) {
			return model.API().ListJobs(ctx, api.ListJobsRequest{})
		})
		detailsReadStatus(jobs)
		ui.Dynamic(func() {
			result := jobs.Get()
			if len(result.value.Jobs) == 0 && !result.loading && result.problem == "" {
				detailsText("No jobs")
			}
			for _, job := range result.value.Jobs {
				ui.Button(detailsJobHeading(job)).Style(style.Width(style.Fill)).OnClick(func() { nav.ShowJobs(job.ID) })
			}
		})
		return
	}
	ui.Button("All jobs").OnClick(func() { nav.ShowJobs(0) })
	job := detailsRead(model, func() detailsReadKey[int64] {
		return detailsReadKey[int64]{target: id, revision: model.State().Invalidation, reload: reload.Get()}
	}, func(ctx context.Context, id int64) (api.Job, error) { return detailsGetJob(ctx, model.API(), id) })
	detailsReadStatus(job)
	busy, problem := ui.NewSignal(false), ui.NewSignal("")
	ui.Button("Cancel job").Disabled(func() bool { return busy.Get() || !detailsJobCanCancel(job.Get().value) }).OnClick(func() {
		busy.Set(true)
		problem.Set("")
		StartAction(model, func(ctx context.Context, service API) (api.Job, error) {
			return service.CancelJob(ctx, api.CancelJobRequest{JobID: id})
		}, func(_ api.Job, err error) {
			busy.Set(false)
			if err != nil {
				problem.Set(err.Error())
				return
			}
			refresh()
		})
	})
	detailsProblem(problem.Get)
	ui.Dynamic(func() {
		result := job.Get().value
		if result.ID == 0 {
			return
		}
		detailsText(detailsJobHeading(result))
		detailsText("Created: " + detailsLocalTime(result.CreatedAt))
		detailsText(fmt.Sprintf("Attempts: %d", result.Attempts))
		if result.CancelRequested {
			detailsText("Cancellation requested")
		}
		if result.Error != nil {
			detailsText(result.Error.Message)
		}
		if len(result.Result) == 0 {
			return
		}
		var batch api.BatchResult
		if result.Type == "target_batch" && json.Unmarshal(result.Result, &batch) == nil {
			if result.State == api.JobSucceeded || result.State == api.JobFailed || result.State == api.JobCancelled {
				detailsBatch(&batch)
			}
		} else {
			detailsText(string(result.Result))
		}
	})
}

func detailsJobHeading(job api.Job) string {
	return fmt.Sprintf("#%d %s · %s · %.0f%%", job.ID, job.Type, job.State, job.Progress*100)
}

func detailsJobCanCancel(job api.Job) bool {
	return job.ID != 0 && !job.CancelRequested && (job.State == api.JobQueued || job.State == api.JobRunning)
}

// Batch job items are paged independently of the counts. Fetch all terminal
// pages off the UI thread so failures after item 500 are not silently omitted.
func detailsGetJob(ctx context.Context, service API, id int64) (api.Job, error) {
	req := api.GetJobRequest{JobID: id}
	job, err := service.GetJob(ctx, req)
	if err != nil || job.Type != "target_batch" || detailsJobCanCancel(job) || job.State == api.JobRunning || job.State == api.JobQueued || len(job.Result) == 0 {
		return job, err
	}
	var batch api.BatchResult
	if err = json.Unmarshal(job.Result, &batch); err != nil {
		return job, err
	}
	size := len(batch.Items)
	for size == api.JobResultPageSize && len(batch.Items) < batch.Applied+batch.Skipped+batch.Failed {
		req.Offset = len(batch.Items)
		page, err := service.GetJob(ctx, req)
		if err != nil {
			return job, err
		}
		var next api.BatchResult
		if err = json.Unmarshal(page.Result, &next); err != nil {
			return job, err
		}
		batch.Items = slices.Concat(batch.Items, next.Items)
		size = len(next.Items)
	}
	job.Result, err = json.Marshal(batch)
	return job, err
}

func detailsBatch(batch *api.BatchResult) {
	detailsText(fmt.Sprintf("%d applied · %d skipped · %d failed", batch.Applied, batch.Skipped, batch.Failed))
	for _, item := range batch.Items {
		if item.Status != "applied" {
			detailsText(fmt.Sprintf("Photo #%d · %s: %s", item.PhotoID, item.Status, item.Reason))
		}
	}
}
