package library

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/client"
)

type batchAction func(context.Context, API, api.Target, bool, *int64) (client.ActionResult, error)

type batchOutcome struct {
	preview api.TargetPreview
	result  api.BatchResult
}

func batchHasTarget(s State, folderMode bool) bool {
	if folderMode && s.Filter.Source != nil && s.Filter.Source.Folder != nil {
		return true
	}
	if !s.CanTargetSelection() {
		return false
	}
	for _, selected := range s.Selection {
		if selected {
			return true
		}
	}
	return false
}

func batchFolderTarget(folder api.FolderRef, filter api.Filter, narrow bool) api.Target {
	limit := api.MaxFolderTargetPhotos
	target := api.Target{Folder: &folder, MaxPhotos: &limit}
	if narrow {
		filter.Source = nil
		target.Filter = &filter
	}
	return target
}

func batchPhotoAction(request api.UpdatePhotosRequest) batchAction {
	return func(ctx context.Context, service API, target api.Target, preview bool, operation *int64) (client.ActionResult, error) {
		request.Target, request.DryRun, request.OperationID = target, preview, operation
		return service.UpdatePhotos(ctx, request, 0)
	}
}

func batchCollectionAction(collection api.Collection, action string) batchAction {
	return func(ctx context.Context, service API, target api.Target, preview bool, operation *int64) (client.ActionResult, error) {
		revision := collection.Revision
		if operation != nil {
			current, err := service.ListCollections(ctx)
			if err != nil {
				return client.ActionResult{}, err
			}
			for _, item := range current.Collections {
				if item.ID == collection.ID {
					revision = item.Revision
					break
				}
			}
		}
		request := api.UpdateCollectionRequest{Action: action, CollectionID: &collection.ID, BaseRevision: &revision, DryRun: preview}
		request.OperationID = operation
		if action == api.CollectionActionRemove {
			if target.Folder != nil {
				return batchPreviewRemoval(ctx, service, target)
			}
			request.PhotoIDs = target.PhotoIDs
		} else {
			request.Target = &target
		}
		return service.UpdateCollection(ctx, request, 0)
	}
}

func batchExecute(ctx context.Context, service API, target api.Target, preview bool, action batchAction) (batchOutcome, error) {
	var out batchOutcome
	var operation *int64
	run := func(part api.Target) error {
		response, err := action(ctx, service, part, preview, operation)
		if err != nil {
			return err
		}
		if preview {
			if response.Preview == nil {
				return fmt.Errorf("server did not return an affected-photo preview")
			}
			out.preview.Count += response.Preview.Count
			out.preview.PhotoIDs = append(out.preview.PhotoIDs, response.Preview.PhotoIDs...)
			for _, name := range response.Preview.FileNames {
				if len(out.preview.FileNames) < api.TargetPreviewFileNames {
					out.preview.FileNames = append(out.preview.FileNames, name)
				}
			}
			return nil
		}
		result := response.Batch
		if response.Queued != nil {
			if out.result.OperationID == 0 {
				out.result.OperationID = response.Queued.OperationID
			}
			result, err = batchWait(ctx, service, response.Queued.JobID)
		}
		if result == nil {
			if err != nil {
				return err
			}
			return fmt.Errorf("server did not return a batch result")
		}
		if result.OperationID > 0 {
			id := result.OperationID
			operation = &id
			out.result.OperationID = id
		}
		out.result.Applied += result.Applied
		out.result.Skipped += result.Skipped
		out.result.Failed += result.Failed
		out.result.Items = append(out.result.Items, result.Items...)
		return err
	}
	var err error
	switch {
	case target.Folder != nil:
		err = run(target)
	case len(target.PhotoIDs) == 0:
		err = fmt.Errorf("no photos selected")
	default:
		for ids := range slices.Chunk(target.PhotoIDs, api.MaxExplicitTargetPhotos) {
			priorRows := len(out.result.Items)
			if chunkErr := run(api.Target{PhotoIDs: ids}); chunkErr != nil {
				if err == nil {
					err = chunkErr
				}
				if preview {
					break
				}
				reported := make(map[int64]bool)
				for _, item := range out.result.Items[priorRows:] {
					reported[item.PhotoID] = true
				}
				for _, id := range ids {
					if !reported[id] {
						out.result.Failed++
						out.result.Items = append(out.result.Items, api.BatchItem{PhotoID: id, Status: "failed", Reason: chunkErr.Error()})
					}
				}
			}
		}
	}
	return out, err
}

// Removal currently takes explicit IDs only. Read every dry-run page before
// confirmation, then remove exactly those IDs rather than re-reading the folder.
func batchPreviewRemoval(ctx context.Context, service API, target api.Target) (client.ActionResult, error) {
	rating := api.MinRating
	request := api.UpdatePhotosRequest{TargetWriteRequest: api.TargetWriteRequest{Target: target, DryRun: true}, Rating: &rating}
	var combined api.TargetPreview
	seen := map[int64]bool{}
	for offset := 0; ; offset = len(combined.PhotoIDs) {
		response, err := service.UpdatePhotos(ctx, request, offset)
		if err != nil {
			return client.ActionResult{}, err
		}
		p := response.Preview
		if p == nil || (offset > 0 && combined.Count != p.Count) {
			return client.ActionResult{}, fmt.Errorf("folder changed during preview; try again")
		}
		if offset == 0 {
			combined.Count, combined.FileNames = p.Count, p.FileNames
		}
		for _, id := range p.PhotoIDs {
			if seen[id] {
				return client.ActionResult{}, fmt.Errorf("folder changed during preview; try again")
			}
			seen[id] = true
			combined.PhotoIDs = append(combined.PhotoIDs, id)
		}
		if len(combined.PhotoIDs) == combined.Count {
			return client.ActionResult{Preview: &combined}, nil
		}
		if len(p.PhotoIDs) == 0 || len(combined.PhotoIDs) > combined.Count {
			return client.ActionResult{}, fmt.Errorf("incomplete folder preview")
		}
	}
}

func batchWait(ctx context.Context, service API, id int64) (*api.BatchResult, error) {
	for {
		job, err := detailsGetJob(ctx, service, id)
		if err != nil {
			return nil, err
		}
		if job.State != api.JobQueued && job.State != api.JobRunning {
			var result *api.BatchResult
			if len(job.Result) > 0 {
				if err := json.Unmarshal(job.Result, &result); err != nil {
					return nil, err
				}
			}
			if job.Error != nil {
				return result, job.Error
			}
			if job.State != api.JobSucceeded {
				return result, fmt.Errorf("job %d: %s", id, job.State)
			}
			return result, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func batchOutcomeView(model *Model, out batchOutcome, dismiss func()) {
	if out.result.OperationID == 0 && len(out.result.Items) == 0 {
		return
	}
	ui.Row().Style(style.Gap(5)).Children(func() {
		ui.Text(fmt.Sprintf("%d applied · %d skipped · %d failed", out.result.Applied, out.result.Skipped, out.result.Failed))
		ui.Button("Dismiss batch results").OnClick(dismiss)
	})
	if len(out.result.Items) == 0 {
		return
	}
	items := slices.Clone(out.result.Items)
	statusOrder := map[string]int{"failed": 0, "skipped": 1, "applied": 2}
	slices.SortStableFunc(items, func(a, b api.BatchItem) int { return statusOrder[a.Status] - statusOrder[b.Status] })
	ctx, cancel := context.WithCancel(model.Context())
	window := ui.Current()
	var stop func()
	ui.OnCleanup(func() {
		cancel()
		if stop != nil {
			stop()
		}
	})
	waiting := make(map[int64]*ui.Signal[string])
	ui.List(items, func(item api.BatchItem) int64 { return item.PhotoID }, func(item api.BatchItem, _ ui.ListRow) {
		id := item.PhotoID
		name := ui.NewSignal(fmt.Sprintf("Photo %d", id))
		waiting[id] = name
		ui.OnCleanup(func() { delete(waiting, id) })
		if stop == nil {
			stop = window.After(time.Millisecond, func() {
				stop = nil
				rows := waiting
				waiting = make(map[int64]*ui.Signal[string])
				ids := make([]int64, 0, len(rows))
				for id := range rows {
					ids = append(ids, id)
				}
				if len(ids) == 0 {
					return
				}
				go func() {
					for chunk := range slices.Chunk(ids, api.MaxPhotoSummaries) {
						result, err := model.API().GetPhotoSummaries(ctx, api.GetPhotoSummariesRequest{PhotoIDs: chunk})
						if err != nil {
							continue
						}
						model.dispatch(func() {
							if ctx.Err() == nil {
								for _, photo := range result.Photos {
									if label := rows[photo.PhotoID]; label != nil && photo.FileName != "" {
										label.Set(photo.FileName)
									}
								}
							}
						})
					}
				}()
			})
		}
		ui.Text(func() string {
			line := name.Get() + ": " + item.Status
			if item.Reason != "" {
				line += " — " + item.Reason
			}
			return line
		}).Style(style.NoWrap(true))
	}).RowHeight(23).Label("Batch photo results").Style(style.Height(min(110, float32(len(items)*23))), style.Width(style.Fill))
}

type batchConfirmation struct {
	action  batchAction
	target  api.Target
	query   uint64
	preview api.TargetPreview
	freeze  bool
}

// Batch mounts actions targeting the current query's selection or folder.
func Batch(model *Model) {
	busy, problem := ui.NewSignal(false), ui.NewSignal("")
	outcome := ui.NewSignalFunc(batchOutcome{}, func(batchOutcome, batchOutcome) bool { return false })
	pending := ui.NewSignal((*batchConfirmation)(nil))
	var redoOrder []int64
	var redoGeneration uint64
	historyOpen := ui.NewSignal(false)
	history := ui.NewSignalFunc([]api.Operation(nil), slices.Equal)
	historyProblem := ui.NewSignal("")
	var historyRead uint64
	loadHistory := func() {
		historyRead++
		request := historyRead
		historyProblem.Set("Loading recent operations…")
		StartAction(model, func(ctx context.Context, service API) (api.ListOperationsResult, error) {
			return service.ListOperations(ctx, 0, 20)
		}, func(result api.ListOperationsResult, err error) {
			if historyRead != request || !historyOpen.Peek() {
				return
			}
			historyProblem.Set("")
			if err != nil {
				historyProblem.Set(err.Error())
			}
			history.Set(result.Operations)
		})
	}
	expanded, folderMode, recursive, narrow := ui.NewSignal(false), ui.NewSignal(false), ui.NewSignal(false), ui.NewSignal(true)
	tag := ui.NewSignal("")
	run := func(action batchAction, target api.Target, preview bool, revision uint64, freeze bool) {
		busy.Set(true)
		problem.Set("")
		pending.Set(nil)
		outcome.Set(batchOutcome{})
		if !preview {
			model.editGeneration++
		}
		StartAction(model, func(ctx context.Context, service API) (batchOutcome, error) {
			return batchExecute(ctx, service, target, preview, action)
		}, func(out batchOutcome, err error) {
			busy.Set(false)
			if err != nil {
				problem.Set(err.Error())
			}
			if !preview {
				if historyOpen.Peek() {
					loadHistory()
				}
				outcome.Set(out)
				return
			}
			if err == nil && model.Snapshot().QueryRevision == revision {
				pending.Set(&batchConfirmation{action, target, revision, out.preview, freeze})
			}
		})
	}
	target := func(s State) api.Target {
		if folderMode.Get() && s.Filter.Source != nil && s.Filter.Source.Folder != nil {
			folder := *s.Filter.Source.Folder
			folder.Recursive = recursive.Get()
			return batchFolderTarget(folder, s.Filter, narrow.Get())
		}
		if s.CanTargetSelection() {
			return api.Target{PhotoIDs: detailsLensTarget(s, true)}
		}
		return api.Target{}
	}
	start := func(action batchAction, freeze bool) {
		if busy.Peek() {
			return
		}
		state := model.Snapshot()
		chosen := target(state)
		if chosen.Folder == nil && len(chosen.PhotoIDs) == 0 {
			return
		}
		run(action, chosen, chosen.Folder != nil || len(chosen.PhotoIDs) > api.MaxExplicitTargetPhotos, state.QueryRevision, freeze)
	}
	disabled := func() bool {
		return busy.Get() || !batchHasTarget(model.State(), folderMode.Get())
	}
	reverse := func(redo bool, operationID int64) {
		if busy.Peek() {
			return
		}
		busy.Set(true)
		pending.Set(nil)
		problem.Set("")
		outcome.Set(batchOutcome{})
		runReverse := func() {
			generation := model.editGeneration
			if redoGeneration != generation {
				redoOrder = nil
			}
			preferred := operationID
			if redo {
				if len(redoOrder) == 0 {
					problem.Set("no operations to redo")
					busy.Set(false)
					return
				}
				preferred = redoOrder[len(redoOrder)-1]
			}
			StartAction(model, func(ctx context.Context, service API) (batchOutcome, error) {
				return batchReverse(ctx, service, redo, preferred)
			}, func(out batchOutcome, err error) {
				if err == nil && out.result.OperationID != 0 && model.editGeneration == generation {
					redoGeneration = generation
					if redo {
						redoOrder = redoOrder[:len(redoOrder)-1]
					} else {
						redoOrder = append(redoOrder, out.result.OperationID)
					}
				}
				busy.Set(false)
				outcome.Set(out)
				if err != nil {
					problem.Set(err.Error())
				}
				if historyOpen.Peek() {
					loadHistory()
				}
			})
		}
		if c := model.culling; c != nil && len(c.queue) > 0 {
			c.afterWrites = runReverse
		} else {
			runReverse()
		}
	}

	ui.Row().Style(style.Wrap(true), style.Gap(5)).Hidden(func() bool {
		state := model.State()
		return !state.Loaded && !expanded.Get()
	}).Children(func() {
		ui.Button(func() string {
			if expanded.Get() {
				return "Hide batch actions"
			}
			return "Batch actions"
		}).OnClick(func() { expanded.Set(!expanded.Peek()) })
		ui.Text(func() string { return fmt.Sprintf("%d selected", len(model.State().Selection)) })
		ui.Button("Undo").Disabled(busy.Get).OnClick(func() { reverse(false, 0) })
		ui.Button("Redo").Disabled(busy.Get).OnClick(func() { reverse(true, 0) })
		ui.Button(func() string {
			if historyOpen.Get() {
				return "Hide recent operations"
			}
			return "Recent operations"
		}).OnClick(func() {
			historyOpen.Set(!historyOpen.Peek())
			if historyOpen.Peek() {
				loadHistory()
			}
		})
	})
	ui.Dynamic(func() {
		if !historyOpen.Get() {
			return
		}
		ui.Row().Style(style.Gap(5)).Children(func() {
			ui.Button("Refresh operations").OnClick(loadHistory)
			ui.Text(historyProblem.Get)
		})
		operations := history.Get()
		if len(operations) == 0 {
			return
		}
		ui.ScrollView().Style(style.Height(min(144, float32(len(operations)*50))), style.Width(style.Fill)).Children(func() {
			for _, op := range operations {
				ui.Row().Style(style.Gap(5), style.MinHeight(46), style.Align(style.Center)).Children(func() {
					who := op.Source
					if op.ClientName != "" {
						who += ": " + op.ClientName
					}
					ui.Text(fmt.Sprintf("%s · %s · %s · %d photos · %s", op.CreatedAt.Local().Format("Jan 2 15:04"), who, strings.ReplaceAll(op.Type, "_", " "), op.Count, op.State)).Style(style.Grow(1))
					if op.State == "applied" && op.Count > 0 && batchCanReverse(model.API(), op) {
						ui.Button(fmt.Sprintf("Undo operation %d", op.ID)).Disabled(busy.Get).OnClick(func() { reverse(false, op.ID) })
					}
				})
			}
		})
	})
	for _, mod := range []ui.Modifiers{ui.Cmd} {
		ui.Shortcut(mod, ui.KeyZ, func() { reverse(false, 0) })
		ui.Shortcut(mod|ui.Shift, ui.KeyZ, func() { reverse(true, 0) })
		ui.Shortcut(mod, ui.KeyY, func() { reverse(true, 0) })
	}
	ui.Dynamic(func() {
		if !expanded.Get() {
			return
		}
		batchControls(model, folderMode, recursive, narrow, tag, start, disabled)
	})
	ui.Dynamic(func() {
		p := pending.Get()
		state := model.State()
		if p == nil || p.query != state.QueryRevision {
			return
		}
		ui.Text(fmt.Sprintf("Affect %d photos?", p.preview.Count))
		if len(p.preview.FileNames) > 0 {
			ui.Text(strings.Join(p.preview.FileNames, ", "))
		}
		ui.Row().Style(style.Gap(5)).Children(func() {
			ui.Button("Apply batch").Disabled(func() bool {
				return p.preview.Count == 0 || (p.target.Folder == nil && !model.State().CanTargetSelection())
			}).OnClick(func() {
				current := model.Snapshot()
				if p != pending.Peek() || p.query != current.QueryRevision || (p.target.Folder == nil && !current.CanTargetSelection()) {
					return
				}
				chosen := p.target
				if chosen.Folder != nil {
					if p.freeze {
						chosen = api.Target{PhotoIDs: p.preview.PhotoIDs}
					} else {
						chosen.MaxPhotos = &p.preview.Count
					}
				}
				run(p.action, chosen, false, p.query, false)
			})
			ui.Button("Cancel batch").OnClick(func() { pending.Set(nil) })
		})
	})
	ui.Text(problem.Get).Hidden(func() bool { return problem.Get() == "" })
	ui.Dynamic(func() { batchOutcomeView(model, outcome.Get(), func() { outcome.Set(batchOutcome{}) }) })
}

func batchCanReverse(service API, operation api.Operation) bool {
	if operation.Source == "mcp" || operation.Source == "system" {
		return true
	}
	owner, ok := service.(interface{ Owns(api.ChangeEvent) bool })
	return ok && operation.ClientID != "" && owner.Owns(api.ChangeEvent{ClientID: operation.ClientID})
}

func batchReverse(ctx context.Context, service API, redo bool, preferred int64) (batchOutcome, error) {
	owner, ok := service.(interface{ Owns(api.ChangeEvent) bool })
	if !ok {
		return batchOutcome{}, fmt.Errorf("operation history is unavailable")
	}
	state := "applied"
	if redo {
		state = "undone"
	}
	const pageSize = 100
	reverse := func(id int64) (batchOutcome, error) {
		result, err := service.UndoOperation(ctx, api.UndoOperationRequest{UndoOperationID: id, Redo: redo})
		return batchOutcome{result: result}, err
	}
	if preferred != 0 {
		return reverse(preferred)
	}
	var before int64
	for {
		list, err := service.ListOperations(ctx, before, pageSize)
		if err != nil {
			return batchOutcome{}, err
		}
		for _, operation := range list.Operations {
			if operation.State != state || operation.ClientID == "" || !owner.Owns(api.ChangeEvent{ClientID: operation.ClientID}) {
				continue
			}
			return reverse(operation.ID)
		}
		if len(list.Operations) < pageSize {
			break
		}
		before = list.Operations[len(list.Operations)-1].ID
	}
	if redo {
		return batchOutcome{}, fmt.Errorf("no operations to redo")
	}
	return batchOutcome{}, fmt.Errorf("no operations to undo")
}
