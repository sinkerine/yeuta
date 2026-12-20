package library

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/client"
)

type detailsTestAPI struct{ fakeClient }

func (detailsTestAPI) GetPhoto(_ context.Context, req api.GetPhotoRequest) (api.Photo, error) {
	return api.Photo{ID: req.PhotoID, Metadata: api.PhotoMetadata{CameraModel: "Camera 276", CapturedLocal: "2026-12-18 15:16:23"},
		Files: []api.PhotoFile{{Computer: "Travel laptop", Root: "generated", RelPath: "trip/one.ARW"}}, DevelopStatus: "no_profile", Error: "No matching camera profile"}, nil
}
func (detailsTestAPI) ListEquipment(context.Context) (api.ListEquipmentResult, error) {
	return api.ListEquipmentResult{}, nil
}

func TestDetailsShowsRecordedCaptureAndMissingOriginal(t *testing.T) {
	queue := make(chan func(), 8)
	model := NewModel(t.Context(), detailsTestAPI{}, func(f func()) { queue <- f })
	model.SetSelection(map[int64]bool{41: true}, 41)
	view := ui.NewTester(func() { Details(model) }, 234, 950)
	defer view.Close()
	deadline := time.After(2 * time.Second)
	for !view.HasExactText("Captured: 2026-12-18 15:16:23") {
		select {
		case f := <-queue:
			f()
			view.Frame()
		case <-deadline:
			t.Fatalf("details not shown: %q", view.Texts())
		}
	}
	for _, want := range []string{"Photo #41", "Camera: Camera 276", "Missing original", "Travel laptop · generated/trip/one.ARW", "No matching camera profile"} {
		if !view.HasExactText(want) {
			t.Errorf("missing %q in %q", want, view.Texts())
		}
	}
}

type detailsTestWrites struct {
	detailsTestAPI
	lens func(api.SetLensProfileRequest, int) (client.ActionResult, error)
	job  func(api.GetJobRequest) (api.Job, error)
}

func (f detailsTestWrites) SetLensProfile(_ context.Context, request api.SetLensProfileRequest, offset int) (client.ActionResult, error) {
	return f.lens(request, offset)
}
func (f detailsTestWrites) GetJob(_ context.Context, request api.GetJobRequest) (api.Job, error) {
	return f.job(request)
}

// Mutation: use the active ID in place of selected IDs, reuse the mutable
// selection, drop a failure from another chunk, or lose the operation ID.
func TestDetailsLensExplicitSelectionAndResults(t *testing.T) {
	state := State{Loaded: true, ActiveID: 83, Selection: map[int64]bool{17: true, 91: true, 2: false}}
	if target := detailsLensTarget(state, false); !slices.Equal(target, []int64{83}) {
		t.Fatal(target)
	}
	captured := detailsLensTarget(state, true)
	state.Selection[116] = true
	if !slices.Equal(captured, []int64{17, 91}) {
		t.Fatal(captured)
	}
	ids := make([]int64, api.MaxExplicitTargetPhotos+1)
	for i := range ids {
		ids[i] = int64(231 + i)
	}
	request := api.SetLensProfileRequest{TargetWriteRequest: api.TargetWriteRequest{Target: api.Target{PhotoIDs: ids}}, ProfileID: new("synthetic-35")}
	called := 0
	service := detailsTestWrites{lens: func(req api.SetLensProfileRequest, offset int) (client.ActionResult, error) {
		called++
		if req.ProfileID == nil || *req.ProfileID != "synthetic-35" || offset != 0 || req.DryRun || req.Target.Folder != nil {
			t.Fatalf("chunk %d request: %+v", called, req)
		}
		if called == 1 {
			if req.OperationID != nil || !slices.Equal(req.Target.PhotoIDs, ids[:1000]) {
				t.Fatal("wrong first chunk")
			}
			return client.ActionResult{Batch: &api.BatchResult{OperationID: 39, Applied: 999, Failed: 1, Items: []api.BatchItem{{PhotoID: 421, Status: "failed", Reason: "lens mismatch"}}}}, nil
		}
		if req.OperationID == nil || *req.OperationID != 39 || !slices.Equal(req.Target.PhotoIDs, []int64{1231}) {
			t.Fatal("wrong follow-up chunk")
		}
		return client.ActionResult{Batch: &api.BatchResult{OperationID: 39, Skipped: 1, Items: []api.BatchItem{{PhotoID: 1231, Status: "skipped", Reason: "already set"}}}}, nil
	}}
	outcome, err := detailsSetLens(t.Context(), service, request)
	want := api.BatchResult{OperationID: 39, Applied: 999, Skipped: 1, Failed: 1, Items: []api.BatchItem{{PhotoID: 421, Status: "failed", Reason: "lens mismatch"}, {PhotoID: 1231, Status: "skipped", Reason: "already set"}}}
	if err != nil || called != 2 || !reflect.DeepEqual(outcome.batch, &want) {
		t.Fatalf("outcome %+v, error %v, calls %d", outcome.batch, err, called)
	}
}

// Mutation: clear to an empty ID rather than null, apply a dry run, or discard
// preview names, job IDs, photo counts or the server's failed-write message.
func TestDetailsLensPreviewQueueAndError(t *testing.T) {
	preview := api.TargetPreview{Count: 2, PhotoIDs: []int64{19, 86}, FileNames: []string{"north.ARW", "south.ARW"}}
	job := api.QueuedBatch{JobID: 75, OperationID: 9, Count: 2}
	request := api.SetLensProfileRequest{TargetWriteRequest: api.TargetWriteRequest{Target: api.Target{PhotoIDs: []int64{19, 86}}, DryRun: true}}
	failure := api.Error{Code: api.Conflict, Message: "profile edition changed"}
	calls := 0
	service := detailsTestWrites{lens: func(req api.SetLensProfileRequest, offset int) (client.ActionResult, error) {
		calls++
		if req.ProfileID != nil || !slices.Equal(req.Target.PhotoIDs, []int64{19, 86}) || req.DryRun != (calls == 1) || offset != 0 {
			t.Fatalf("request %+v", req)
		}
		switch calls {
		case 1:
			return client.ActionResult{Preview: &preview}, nil
		case 2:
			return client.ActionResult{Queued: &job}, nil
		default:
			return client.ActionResult{}, failure
		}
	}}
	outcome, err := detailsSetLens(t.Context(), service, request)
	if err != nil || outcome.preview == nil || outcome.preview.Count != 2 || !slices.Equal(outcome.preview.FileNames, preview.FileNames) {
		t.Fatalf("preview %+v, %v", outcome.preview, err)
	}
	request.DryRun = false
	outcome, err = detailsSetLens(t.Context(), service, request)
	if err != nil || !slices.Equal(outcome.jobs, []api.QueuedBatch{job}) {
		t.Fatalf("queue %+v, %v", outcome.jobs, err)
	}
	if outcome, err = detailsSetLens(t.Context(), service, request); err != failure || outcome.batch != nil || len(outcome.jobs) != 0 {
		t.Fatalf("failure %+v, %v", outcome, err)
	}
}

// Mutation: only show the first job result page or advance by a count other
// than the page size. The sole failure is at the start of the second page.
func TestDetailsJobFetchesFailureOnSecondPage(t *testing.T) {
	var offsets []int
	service := detailsTestWrites{job: func(req api.GetJobRequest) (api.Job, error) {
		if req.JobID != 713 {
			t.Fatal(req)
		}
		offsets = append(offsets, req.Offset)
		batch := api.BatchResult{OperationID: 41, Applied: 500, Failed: 1}
		switch req.Offset {
		case 0:
			for i := range 500 {
				batch.Items = append(batch.Items, api.BatchItem{PhotoID: int64(i + 1), Status: "applied"})
			}
		case 500:
			batch.Items = []api.BatchItem{{PhotoID: 905, Status: "failed", Reason: "profile retired"}}
		default:
			t.Fatal(req)
		}
		raw, err := json.Marshal(batch)
		return api.Job{ID: 713, Type: "target_batch", State: api.JobSucceeded, Progress: 1, Result: raw}, err
	}}
	job, err := detailsGetJob(t.Context(), service, 713)
	var batch api.BatchResult
	if err != nil || json.Unmarshal(job.Result, &batch) != nil || job.ID != 713 || job.Progress != 1 || !slices.Equal(offsets, []int{0, 500}) || len(batch.Items) != 501 || batch.Items[500] != (api.BatchItem{PhotoID: 905, Status: "failed", Reason: "profile retired"}) {
		t.Fatalf("job=%d offsets=%v items=%d error=%v", job.ID, offsets, len(batch.Items), err)
	}
}

type detailsTestViews struct {
	detailsTestAPI
	folders   func(api.ListLibraryFoldersRequest) (api.ListLibraryFoldersResult, error)
	equipment func() (api.ListEquipmentResult, error)
	reload    func() (api.ReloadEquipmentResult, error)
	jobs      func() (api.ListJobsResult, error)
	job       func(api.GetJobRequest) (api.Job, error)
	cancel    func(api.CancelJobRequest) (api.Job, error)
}

func (f detailsTestViews) ListLibraryFolders(_ context.Context, req api.ListLibraryFoldersRequest) (api.ListLibraryFoldersResult, error) {
	return f.folders(req)
}
func (f detailsTestViews) ListEquipment(context.Context) (api.ListEquipmentResult, error) {
	return f.equipment()
}
func (f detailsTestViews) ReloadEquipment(context.Context, api.ReloadEquipmentRequest) (api.ReloadEquipmentResult, error) {
	return f.reload()
}
func (f detailsTestViews) ListJobs(context.Context, api.ListJobsRequest) (api.ListJobsResult, error) {
	return f.jobs()
}
func (f detailsTestViews) GetJob(_ context.Context, req api.GetJobRequest) (api.Job, error) {
	return f.job(req)
}
func (f detailsTestViews) CancelJob(_ context.Context, req api.CancelJobRequest) (api.Job, error) {
	return f.cancel(req)
}

// Mutation: discard the sidebar folder, hide a problem code/reason, or
// optimistically replace the authoritative equipment errors on a failed reload.
func TestDetailsFolderAndEquipmentErrors(t *testing.T) {
	queue := make(chan func(), 16)
	ref := api.FolderRef{Root: "synthetic", Path: "north", Recursive: true}
	requested := make(chan api.ListLibraryFoldersRequest, 1)
	service := detailsTestViews{
		folders: func(req api.ListLibraryFoldersRequest) (api.ListLibraryFoldersResult, error) {
			requested <- req
			folder := api.LibraryFolder{Root: "synthetic", Path: "north", Computer: "workstation", PhotoCount: 29, Watched: true, LastError: "Watch rejected", Problems: []api.FolderProblem{{Path: "north/bad.ARW", Code: api.FolderProblemCorrupt, Reason: "bad strip offset"}}}
			return api.ListLibraryFoldersResult{Folders: []api.LibraryFolder{folder}}, nil
		},
		equipment: func() (api.ListEquipmentResult, error) {
			return api.ListEquipmentResult{Errors: []api.EquipmentIssue{{File: "lenses/test.toml", Message: "unknown key"}}}, nil
		},
		reload: func() (api.ReloadEquipmentResult, error) {
			return api.ReloadEquipmentResult{}, api.Error{Code: api.Unavailable, Message: "Cannot read profile directory"}
		},
	}
	model := NewModel(t.Context(), service, func(f func()) { queue <- f })
	nav := NewDetailsNavigation()
	nav.ShowFolder(ref)
	view := ui.NewTester(func() { DetailsWithNavigation(model, nav) }, 240, 750)
	defer view.Close()
	detailsTestWait(t, view, queue, "north/bad.ARW · corrupt: bad strip offset")
	if req := <-requested; req.Folder == nil || *req.Folder != ref {
		t.Fatalf("folder request %+v", req.Folder)
	}
	for _, want := range []string{"synthetic/north", "workstation · 29 photos · Watched", "Watch rejected"} {
		if !view.HasExactText(want) {
			t.Fatalf("missing %q in %v", want, view.Texts())
		}
	}
	nav.ShowEquipment()
	view.Frame()
	detailsTestWait(t, view, queue, "lenses/test.toml: unknown key")
	if err := view.Click("Reload equipment"); err != nil {
		t.Fatal(err)
	}
	detailsTestWait(t, view, queue, "unavailable: Cannot read profile directory")
	if !view.HasExactText("lenses/test.toml: unknown key") {
		t.Fatal(view.Texts())
	}
}

// Mutation: show fractional progress as a percent directly, cancel the list
// index instead of the job ID, or hide the server error after cancel.
func TestDetailsJobsProgressAndCancel(t *testing.T) {
	queue := make(chan func(), 16)
	job := api.Job{ID: 715, Type: "scan", State: api.JobRunning, Progress: .37, CreatedAt: time.Date(2026, 12, 18, 21, 14, 23, 0, time.FixedZone("Test", 7*3600)), Attempts: 2}
	requested := make(chan int64, 1)
	canceled := make(chan int64, 1)
	service := detailsTestViews{
		jobs: func() (api.ListJobsResult, error) { return api.ListJobsResult{Jobs: []api.Job{job}}, nil },
		job:  func(req api.GetJobRequest) (api.Job, error) { requested <- req.JobID; return job, nil },
		cancel: func(req api.CancelJobRequest) (api.Job, error) {
			canceled <- req.JobID
			return api.Job{}, api.Error{Code: api.Conflict, Message: "Job cannot be cancelled now"}
		},
	}
	model := NewModel(t.Context(), service, func(f func()) { queue <- f })
	nav := NewDetailsNavigation()
	nav.ShowJobs(0)
	view := ui.NewTester(func() { DetailsWithNavigation(model, nav) }, 325, 850)
	defer view.Close()
	heading := "#715 scan · running · 37%"
	detailsTestWait(t, view, queue, heading)
	if err := view.Click(heading); err != nil {
		t.Fatal(err)
	}
	detailsTestWait(t, view, queue, "Attempts: 2")
	if id := <-requested; id != 715 {
		t.Fatal(id)
	}
	if !view.HasExactText("Created: " + job.CreatedAt.Local().Format("2006-01-02 15:04:05 MST")) {
		t.Fatal(view.Texts())
	}
	if err := view.Click("Cancel job"); err != nil {
		t.Fatal(err)
	}
	detailsTestWait(t, view, queue, "conflict: Job cannot be cancelled now")
	if id := <-canceled; id != 715 || !view.HasExactText(heading) {
		t.Fatalf("cancelled %d; %v", id, view.Texts())
	}
}

func detailsTestWait(t *testing.T, view *ui.Tester, queue <-chan func(), label string) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for !view.HasExactText(label) {
		select {
		case f := <-queue:
			f()
			view.Frame()
		case <-deadline:
			t.Fatalf("missing %q: %v", label, view.Texts())
		}
	}
}

type detailsTestPhotoRead struct {
	detailsTestAPI
	photo func(context.Context, api.GetPhotoRequest) (api.Photo, error)
}

func (f detailsTestPhotoRead) GetPhoto(ctx context.Context, req api.GetPhotoRequest) (api.Photo, error) {
	return f.photo(ctx, req)
}

// Mutation: don't cancel on active photo change, or allow the old response
// to overwrite the newer one after cancellation.
func TestDetailsActivePhotoDropsLateReply(t *testing.T) {
	type read struct {
		ctx   context.Context
		id    int64
		reply chan api.Photo
	}
	reads := make(chan read, 8)
	queue := make(chan func(), 16)
	service := detailsTestPhotoRead{photo: func(ctx context.Context, req api.GetPhotoRequest) (api.Photo, error) {
		read := read{ctx, req.PhotoID, make(chan api.Photo, 1)}
		reads <- read
		select {
		case photo := <-read.reply:
			return photo, nil
		case <-t.Context().Done():
			return api.Photo{}, t.Context().Err()
		}
	}}
	model := NewModel(t.Context(), service, func(f func()) { queue <- f })
	model.SetSelection(map[int64]bool{137: true}, 137)
	view := ui.NewTester(func() { Details(model) }, 240, 730)
	defer view.Close()
	next := func() read {
		t.Helper()
		select {
		case call := <-reads:
			return call
		case <-time.After(2 * time.Second):
			t.Fatal("GetPhoto did not start")
		}
		return read{}
	}
	old := next()
	// With the photo response withheld, the only queued reply is equipment.
	select {
	case f := <-queue:
		f()
		view.Frame()
	case <-time.After(2 * time.Second):
		t.Fatal("equipment reply did not dispatch")
	}
	model.SetSelection(map[int64]bool{219: true}, 219)
	view.Frame()
	current := next()
	if old.id != 137 || current.id != 219 || old.ctx.Err() != context.Canceled {
		t.Fatalf("old=%d current=%d old context=%v", old.id, current.id, old.ctx.Err())
	}
	current.reply <- api.Photo{ID: 219, Metadata: api.PhotoMetadata{CameraModel: "Current camera"}}
	detailsTestWait(t, view, queue, "Camera: Current camera")
	old.reply <- api.Photo{ID: 137, Metadata: api.PhotoMetadata{CameraModel: "Stale camera"}}
	select {
	case f := <-queue:
		f()
		view.Frame()
	case <-time.After(2 * time.Second):
		t.Fatal("old photo reply did not dispatch")
	}
	if !view.HasExactText("Photo #219") || view.HasText("Stale camera") {
		t.Fatal(view.Texts())
	}
}

func TestDetailsLensRejectsUnusableQuery(t *testing.T) {
	for _, state := range []State{{}, {Searching: true}, {SearchError: "read failed"}} {
		state.ActiveID = 83
		state.Selection = map[int64]bool{17: true, 91: true}
		if len(detailsLensTarget(state, false)) != 0 || len(detailsLensTarget(state, true)) != 0 {
			t.Fatalf("unusable query yielded lens targets: %+v", state)
		}
	}
	for _, state := range []State{{Loaded: true, Searching: true}, {Loaded: true, SearchError: "read failed"}} {
		state.ActiveID = 83
		state.Selection = map[int64]bool{17: true, 91: true}
		if single, selection := detailsLensTarget(state, false), detailsLensTarget(state, true); !slices.Equal(single, []int64{83}) || !slices.Equal(selection, []int64{17, 91}) {
			t.Fatalf("loaded query yielded single=%v selection=%v: %+v", single, selection, state)
		}
	}
}

type detailsCalibrationAPI struct {
	fakeClient
	photos    map[int64]api.Photo
	equipment api.ListEquipmentResult
	lensCalls chan api.SetLensProfileRequest
}

func (a detailsCalibrationAPI) GetPhoto(_ context.Context, req api.GetPhotoRequest) (api.Photo, error) {
	return a.photos[req.PhotoID], nil
}

func (a detailsCalibrationAPI) ListEquipment(context.Context) (api.ListEquipmentResult, error) {
	return a.equipment, nil
}

func (a detailsCalibrationAPI) SetLensProfile(_ context.Context, req api.SetLensProfileRequest, _ int) (client.ActionResult, error) {
	a.lensCalls <- req
	if req.DryRun {
		return client.ActionResult{Preview: &api.TargetPreview{
			Count:     len(req.Target.PhotoIDs),
			PhotoIDs:  slices.Clone(req.Target.PhotoIDs),
			FileNames: []string{"p17.arw", "p41.arw", "p91.arw"},
		}}, nil
	}
	return client.ActionResult{Batch: &api.BatchResult{
		OperationID: 88,
		Applied:     len(req.Target.PhotoIDs),
	}}, nil
}

func TestDetailsCameraCalibrationAndUnmatchedProfileMessages(t *testing.T) {
	calFalse := false
	service := detailsCalibrationAPI{
		photos: map[int64]api.Photo{
			101: {
				ID:              101,
				Metadata:        api.PhotoMetadata{CameraModel: "Uncalibrated Cam"},
				CameraProfileID: "cam-uncal",
				DevelopStatus:   "ready",
			},
			102: {
				ID:            102,
				Metadata:      api.PhotoMetadata{CameraModel: "Unknown Cam"},
				DevelopStatus: "no_profile",
				Error:         "No matching camera profile",
			},
		},
		equipment: api.ListEquipmentResult{
			Profiles: []api.EquipmentProfile{
				{ID: "cam-uncal", Kind: "camera", Enabled: true, ColorCalibrationAvailable: &calFalse},
			},
		},
	}
	queue := make(chan func(), 16)
	model := NewModel(t.Context(), service, func(f func()) { queue <- f })
	model.SetSelection(map[int64]bool{101: true}, 101)
	view := ui.NewTester(func() { Details(model) }, 320, 950)
	defer view.Close()

	detailsTestWait(t, view, queue, "Camera profile: cam-uncal")
	detailsTestWait(t, view, queue, "Color calibration missing; using baseline color")
	if view.HasExactText("No matching camera profile") {
		t.Fatalf("uncalibrated matched photo showed unmatched message: %q", view.Texts())
	}
	if view.HasExactText("Color calibration available") {
		t.Fatalf("uncalibrated photo showed calibrated message: %q", view.Texts())
	}

	model.SetSelection(map[int64]bool{102: true}, 102)
	view.Frame()
	detailsTestWait(t, view, queue, "Photo #102")
	detailsTestWait(t, view, queue, "No matching camera profile")
	if view.HasExactText("Color calibration missing; using baseline color") {
		t.Fatalf("unmatched photo showed uncalibrated message: %q", view.Texts())
	}
	if view.HasExactText("Color calibration available") {
		t.Fatalf("unmatched photo showed calibrated message: %q", view.Texts())
	}
}

func TestDetailsMountedSelectionLensOverrideConfirmAndClear(t *testing.T) {
	service := detailsCalibrationAPI{
		photos: map[int64]api.Photo{
			41: {ID: 41, Metadata: api.PhotoMetadata{CameraModel: "Camera A"}, DevelopStatus: "ready"},
		},
		equipment: api.ListEquipmentResult{
			Profiles: []api.EquipmentProfile{
				{ID: "lens-35", Kind: "lens", Enabled: true},
			},
		},
		lensCalls: make(chan api.SetLensProfileRequest, 8),
	}
	queue := make(chan func(), 32)
	model := NewModel(t.Context(), service, func(f func()) { queue <- f })
	model.state.Set(State{
		Loaded:        true,
		QueryRevision: 3,
		ActiveID:      41,
		Selection:     map[int64]bool{17: true, 41: true, 91: true},
	})
	view := ui.NewTester(func() { Details(model) }, 360, 950)
	defer view.Close()

	detailsTestWait(t, view, queue, "Photo #41")
	// Wait until equipment profiles have also finished loading so the lens dropdown is populated.
	deadline := time.After(2 * time.Second)
	for view.HasExactText("Loading…") {
		select {
		case f := <-queue:
			f()
			view.Frame()
		case <-deadline:
			t.Fatalf("equipment did not finish loading: %q", view.Texts())
		}
	}
	click := func(label string) {
		t.Helper()
		if err := view.Click(label); err != nil {
			t.Fatalf("click %q: %v; texts=%q", label, err, view.Texts())
		}
		view.Frame()
	}
	nextLens := func() api.SetLensProfileRequest {
		t.Helper()
		select {
		case req := <-service.lensCalls:
			return req
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for SetLensProfile call")
			return api.SetLensProfileRequest{}
		}
	}
	wantIDs := []int64{17, 41, 91}

	click("Choose lens profile")
	click("lens-35")
	click("Apply to selection")

	previewSet := nextLens()
	if !previewSet.DryRun || previewSet.ProfileID == nil || *previewSet.ProfileID != "lens-35" || !slices.Equal(previewSet.Target.PhotoIDs, wantIDs) {
		t.Fatalf("set preview request = %+v, want dry-run lens-35 on %v", previewSet, wantIDs)
	}
	detailsTestWait(t, view, queue, "Set lens override for 3 photos?")
	click("Confirm lens change")

	applySet := nextLens()
	if applySet.DryRun || applySet.ProfileID == nil || *applySet.ProfileID != "lens-35" || !slices.Equal(applySet.Target.PhotoIDs, wantIDs) {
		t.Fatalf("set apply request = %+v, want apply lens-35 on %v", applySet, wantIDs)
	}
	detailsTestWait(t, view, queue, "3 applied · 0 skipped · 0 failed")

	click("Clear selection overrides")
	previewClear := nextLens()
	if !previewClear.DryRun || previewClear.ProfileID != nil || !slices.Equal(previewClear.Target.PhotoIDs, wantIDs) {
		t.Fatalf("clear preview request = %+v, want dry-run clear on %v", previewClear, wantIDs)
	}
	detailsTestWait(t, view, queue, "Clear lens override for 3 photos?")
	click("Confirm lens change")

	applyClear := nextLens()
	if applyClear.DryRun || applyClear.ProfileID != nil || !slices.Equal(applyClear.Target.PhotoIDs, wantIDs) {
		t.Fatalf("clear apply request = %+v, want apply clear on %v", applyClear, wantIDs)
	}
	detailsTestWait(t, view, queue, "3 applied · 0 skipped · 0 failed")
}

// Mutation: report "Not watched" for a subfolder covered by a watched parent,
// treat a similarly named sibling prefix as covered, or fail to resolve a
// watched ancestor when viewing a single subfolder.
func TestDetailsFolderWatchCoverage(t *testing.T) {
	all := []api.LibraryFolder{
		{Root: "photos", Path: ".", Computer: "server", PhotoCount: 10, Watched: true},
		{Root: "photos", Path: "2026", Computer: "server", PhotoCount: 4, Watched: false},
		{Root: "archive", Path: ".", Computer: "server", PhotoCount: 8, Watched: false},
		{Root: "archive", Path: "trip", Computer: "server", PhotoCount: 5, Watched: true},
		{Root: "archive", Path: "trip/day1", Computer: "server", PhotoCount: 2, Watched: false},
		{Root: "archive", Path: "trip-extra", Computer: "server", PhotoCount: 1, Watched: false},
		{Root: "archive", Path: "other", Computer: "server", PhotoCount: 2, Watched: false},
	}
	service := detailsTestViews{
		folders: func(req api.ListLibraryFoldersRequest) (api.ListLibraryFoldersResult, error) {
			if req.Folder == nil {
				return api.ListLibraryFoldersResult{Folders: all}, nil
			}
			var matched []api.LibraryFolder
			for _, f := range all {
				if f.Root != req.Folder.Root {
					continue
				}
				if f.Path == req.Folder.Path || (req.Folder.Recursive && (req.Folder.Path == "." || strings.HasPrefix(f.Path, req.Folder.Path+"/"))) {
					matched = append(matched, f)
				}
			}
			return api.ListLibraryFoldersResult{Folders: matched}, nil
		},
	}
	queue := make(chan func(), 32)
	model := NewModel(t.Context(), service, func(f func()) { queue <- f })
	nav := NewDetailsNavigation()
	nav.ShowFolders()
	view := ui.NewTester(func() { DetailsWithNavigation(model, nav) }, 320, 1200)
	defer view.Close()

	detailsTestWait(t, view, queue, "archive/other")
	for _, want := range []string{
		"server · 10 photos · Watched",
		"server · 4 photos · Covered by photos",
		"server · 8 photos · Not watched",
		"server · 5 photos · Watched",
		"server · 2 photos · Covered by archive/trip",
		"server · 1 photos · Not watched",
		"server · 2 photos · Not watched",
	} {
		if !view.HasExactText(want) {
			t.Fatalf("missing %q in %v", want, view.Texts())
		}
	}

	nav.ShowFolder(api.FolderRef{Root: "photos", Path: "2026"})
	view.Frame()
	detailsTestWait(t, view, queue, "server · 4 photos · Covered by photos")
}

type detailsEquipmentEventAPI struct {
	detailsTestAPI
	mu        sync.Mutex
	photo     api.Photo
	equipment api.ListEquipmentResult
}

func (a *detailsEquipmentEventAPI) GetPhoto(_ context.Context, _ api.GetPhotoRequest) (api.Photo, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.photo, nil
}

func (a *detailsEquipmentEventAPI) ListEquipment(context.Context) (api.ListEquipmentResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.equipment, nil
}

// Mutation: ignore api.ChangeEquipment in Model.HandleEvents or stop watching
// s.Invalidation in detailsPhoto / detailsEquipment.
func TestDetailsRefreshesProfilesAndStatusOnEquipmentEvent(t *testing.T) {
	calFalse, calTrue := false, true
	service := &detailsEquipmentEventAPI{
		photo: api.Photo{
			ID:              41,
			CameraProfileID: "cam-old",
			LensProfileID:   "lens-old",
			DevelopStatus:   "no_profile",
			Error:           "No matching camera profile",
			Files:           []api.PhotoFile{{Computer: "server", Root: "photos", RelPath: "a.arw", Available: true}},
		},
		equipment: api.ListEquipmentResult{
			Profiles: []api.EquipmentProfile{
				{ID: "cam-old", Kind: "camera", Version: 1, Enabled: false, ColorCalibrationAvailable: &calFalse},
			},
			Errors: []api.EquipmentIssue{{File: "bad.toml", Message: "invalid profile"}},
		},
	}

	queue := make(chan func(), 32)
	model := NewModel(t.Context(), service, func(f func()) { queue <- f })
	model.SetSelection(map[int64]bool{41: true}, 41)
	nav := NewDetailsNavigation()
	view := ui.NewTester(func() { DetailsWithNavigation(model, nav) }, 320, 1200)
	defer view.Close()

	// 1. Open Photo details shows initial profile names and status.
	detailsTestWait(t, view, queue, "Camera profile: cam-old")
	detailsTestWait(t, view, queue, "Color calibration missing; using baseline color")
	for _, want := range []string{
		"Lens profile: lens-old",
		"Develop: no profile",
		"Color calibration missing; using baseline color",
	} {
		if !view.HasExactText(want) {
			t.Fatalf("initial photo details missing %q in %q", want, view.Texts())
		}
	}

	// Simulate another client reloading equipment with updated profiles and status.
	service.mu.Lock()
	service.photo.CameraProfileID = "cam-new"
	service.photo.LensProfileID = "lens-new"
	service.photo.DevelopStatus = "ready"
	service.photo.Error = ""
	service.equipment = api.ListEquipmentResult{
		Profiles: []api.EquipmentProfile{
			{ID: "cam-new", Kind: "camera", Version: 2, Enabled: true, ColorCalibrationAvailable: &calTrue},
		},
	}
	service.mu.Unlock()

	model.HandleEvents(client.EventUpdate{
		State:  client.Connected,
		Remote: true,
		Kinds:  map[api.ChangeKind]bool{api.ChangeEquipment: true},
	})
	view.Frame()

	detailsTestWait(t, view, queue, "Camera profile: cam-new")
	detailsTestWait(t, view, queue, "Color calibration available")
	for _, want := range []string{
		"Camera profile: cam-new",
		"Lens profile: lens-new",
		"Develop: ready",
		"Color calibration available",
	} {
		if !view.HasExactText(want) {
			t.Fatalf("refreshed photo details missing %q in %q", want, view.Texts())
		}
	}

	// 2. Open Equipment details refreshes profile names, enabled state, and errors on another equipment event.
	nav.ShowEquipment()
	view.Frame()
	detailsTestWait(t, view, queue, "cam-new · camera · v2 · Enabled · Color calibration available")
	if !view.HasExactText("No equipment errors") {
		t.Fatalf("missing No equipment errors in %q", view.Texts())
	}

	service.mu.Lock()
	service.equipment = api.ListEquipmentResult{
		Profiles: []api.EquipmentProfile{
			{ID: "cam-v3", Kind: "camera", Version: 3, Enabled: false, ColorCalibrationAvailable: &calFalse},
		},
		Errors: []api.EquipmentIssue{{File: "broken.toml", Message: "missing field"}},
	}
	service.mu.Unlock()

	model.HandleEvents(client.EventUpdate{
		State:  client.Connected,
		Remote: true,
		Kinds:  map[api.ChangeKind]bool{api.ChangeEquipment: true},
	})
	view.Frame()

	detailsTestWait(t, view, queue, "cam-v3 · camera · v3 · Disabled · Color calibration missing; using baseline color")
	if !view.HasExactText("broken.toml: missing field") {
		t.Fatalf("missing updated equipment error in %q", view.Texts())
	}
}
