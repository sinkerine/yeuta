package app

import (
	"context"
	"encoding/json"
	"github.com/sinkerine/yeuta/internal/jobs"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/sinkerine/yeuta/api"
)

func TestTargetFolderAndPreview(t *testing.T) {
	lib, pool := operationsFixture(t, 5)
	_, err := pool.Exec(t.Context(), `INSERT INTO library_roots(name,path,computer_id) SELECT 'photos','/generated',id FROM computers WHERE kind='server';
 INSERT INTO photo_files(photo_id,root_id,rel_path,file_name,size,mtime) VALUES
 (1,1,'Trip/a.raw','a.raw',1,now()),(1,1,'Trips/copy.raw','copy.raw',1,now()),(2,1,'Trip/sub/b.raw','b.raw',1,now()),
 (3,1,'Trips/c.raw','c.raw',1,now()),(4,1,'root.raw','root.raw',1,now()),(5,1,'Trip/d.raw','d.raw',1,now());
 UPDATE photos SET flag='pick' WHERE id=2; ALTER TABLE photos DROP CONSTRAINT photos_state_check; UPDATE photos SET state='removed' WHERE id=5`, pgx.QueryExecModeSimpleProtocol)
	operationMust(t, err)
	folder := api.FolderRef{Root: "photos", Path: "Trip"}
	for _, tc := range []struct {
		target api.Target
		ids    []int64
		names  []string
		code   api.ErrorCode
	}{
		{target: api.Target{}, code: api.InvalidArgument},
		{target: api.Target{PhotoIDs: []int64{}}, code: api.InvalidArgument},
		{target: api.Target{PhotoIDs: []int64{1}, Folder: &folder}, code: api.InvalidArgument},
		{target: api.Target{Folder: &api.FolderRef{Root: "photos", Path: "../Trip"}}, code: api.InvalidArgument},
		{target: api.Target{Folder: &api.FolderRef{Root: "photos", Path: "Trip*"}}, code: api.InvalidArgument},
		{target: api.Target{Folder: &api.FolderRef{Root: "photos", Path: "missing"}}, code: api.NotFound},
		{target: api.Target{Folder: &api.FolderRef{Root: "unknown"}}, code: api.NotFound},
		{target: api.Target{PhotoIDs: []int64{1, 1}}, code: api.InvalidArgument},
		{target: api.Target{PhotoIDs: []int64{0}}, code: api.InvalidArgument},
		{target: api.Target{PhotoIDs: []int64{1}, Filter: &api.Filter{Version: api.FilterVersion}}, code: api.InvalidArgument},
		{target: api.Target{Folder: &folder, Filter: &api.Filter{Version: api.FilterVersion, Source: &api.FilterSource{Folder: &folder}}}, code: api.InvalidArgument},
		{target: api.Target{Folder: &folder}, ids: []int64{1}, names: []string{"a.raw"}},
		{target: api.Target{Folder: &api.FolderRef{Root: "photos", Path: "Trip", Recursive: true}}, ids: []int64{1, 2}, names: []string{"a.raw", "b.raw"}},
		{target: api.Target{Folder: &api.FolderRef{Root: "photos", Path: "Trip", Recursive: true}, Filter: &api.Filter{Version: 1, Flag: []api.Flag{api.FlagPick}}}, ids: []int64{2}, names: []string{"b.raw"}},
		{target: api.Target{Folder: &api.FolderRef{Root: "photos"}}, ids: []int64{4}, names: []string{"root.raw"}},
	} {
		got, err := lib.PreviewTarget(t.Context(), tc.target, 0)
		if tc.code != "" {
			operationCode(t, err, tc.code)
			continue
		}
		operationMust(t, err)
		if !reflect.DeepEqual(got.PhotoIDs, tc.ids) || !reflect.DeepEqual(got.FileNames, tc.names) || got.Count != len(tc.ids) {
			t.Fatalf("target %+v: %+v", tc.target, got)
		}
	}
	max := 1
	_, err = lib.PreviewTarget(t.Context(), api.Target{Folder: &api.FolderRef{Root: "photos", Recursive: true}, MaxPhotos: &max}, 0)
	operationCode(t, err, api.TooMany)
	if !reflect.DeepEqual(err.(api.Error).Details, map[string]int{"count": 4}) {
		t.Fatal(err.(api.Error).Details)
	}
}

func TestTargetBatchJobResumesFixedSelectionAndUndoes(t *testing.T) {
	lib, pool := operationsFixture(t, 1003)
	ctx := t.Context()
	_, err := pool.Exec(ctx, `INSERT INTO library_roots(name,path,computer_id) SELECT 'photos','/generated',id FROM computers WHERE kind='server';
  INSERT INTO photo_files(photo_id,root_id,rel_path,file_name,size,mtime)
  SELECT id,1,'Trip/'||id||'.raw',id||'.raw',1,now() FROM photos WHERE id<=1001;
  INSERT INTO photo_files(photo_id,root_id,rel_path,file_name,size,mtime) VALUES(1,1,'Trip/copy.raw','copy.raw',1,now());`, pgx.QueryExecModeSimpleProtocol)
	operationMust(t, err)
	rating, limit := 3, 1001
	req := api.UpdatePhotosRequest{TargetWriteRequest: api.TargetWriteRequest{WriteRequest: api.WriteRequest{ClientID: "ui", ClientName: "UI", ChangeID: "aabb0000-0000-0000-0000-000000000001"}, Target: api.Target{Folder: &api.FolderRef{Root: "photos", Path: "Trip"}, MaxPhotos: &limit}, DryRun: true}, Rating: &rating, AddTags: []string{"new"}}
	preview, err := lib.UpdatePhotos(ctx, req, "web", 500)
	operationMust(t, err)
	if preview.Preview == nil || preview.Batch != nil || preview.Queued != nil || preview.Preview.Count != 1001 || len(preview.Preview.PhotoIDs) != 500 || preview.Preview.PhotoIDs[0] != 501 || preview.Preview.PhotoIDs[499] != 1000 || len(preview.Preview.FileNames) != 20 || preview.Preview.FileNames[0] != "1.raw" || preview.Preview.FileNames[19] != "20.raw" {
		t.Fatalf("preview: %+v", preview.Preview)
	}
	var unchanged bool
	operationMust(t, pool.QueryRow(ctx, `SELECT NOT EXISTS(SELECT 1 FROM photos WHERE revision<>0 OR rating<>0) AND NOT EXISTS(SELECT 1 FROM operations) AND NOT EXISTS(SELECT 1 FROM jobs) AND NOT EXISTS(SELECT 1 FROM applied_changes) AND NOT EXISTS(SELECT 1 FROM tags WHERE name='new')`).Scan(&unchanged))
	if !unchanged {
		t.Fatal("preview wrote to the catalog")
	}
	req.DryRun = false
	out, err := lib.UpdatePhotos(ctx, req, "web", 0)
	operationMust(t, err)
	if out.Queued == nil || out.Batch != nil || out.Queued.Count != 1001 || out.Queued.OperationID <= 0 {
		t.Fatalf("response: %+v", out)
	}
	queued := *out.Queued
	_, err = lib.UndoOperation(ctx, api.WriteRequest{ClientID: "ui", ClientName: "UI"}, "web", queued.OperationID, false, lib.OperationStore)
	operationCode(t, err, api.Conflict)
	_, err = pool.Exec(ctx, `INSERT INTO photo_files(photo_id,root_id,rel_path,file_name,size,mtime) VALUES (1002,1,'Trip/late.raw','late.raw',1,now()); DELETE FROM photos WHERE id=1001`, pgx.QueryExecModeSimpleProtocol)
	operationMust(t, err)
	replay, err := lib.UpdatePhotos(ctx, req, "web", 0)
	operationMust(t, err)
	if replay.Queued == nil || *replay.Queued != queued {
		t.Fatalf("replay: %+v", replay)
	}
	q := jobs.NewQueue(pool)
	claim, err := q.Claim(ctx, time.Minute)
	operationMust(t, err)
	if claim.Job.ID != queued.JobID {
		t.Fatal(claim)
	}
	block, err := pool.Begin(ctx)
	operationMust(t, err)
	defer func() { _ = block.Rollback(ctx) }()
	_, err = block.Exec(ctx, `SELECT id FROM photos WHERE id=201 FOR UPDATE`)
	operationMust(t, err)
	attempt, stop := context.WithCancel(ctx)
	defer stop()
	finished := make(chan error, 1)
	go func() { finished <- lib.runTargetJob(attempt, claim) }()
	partial := waitTargetJob(t, lib, queued.JobID, func(j api.Job) bool { return j.Progress > 0 })
	if partial.Progress != 200.0/1001.0 {
		t.Fatalf("progress: %+v", partial)
	}
	stop()
	if err := <-finished; err == nil {
		t.Fatal("interrupted worker returned success")
	}
	// Simulate the first process losing its lease; the replacement gets the same
	// durable checkpoint, even though the target now contains a new original.
	_, err = pool.Exec(ctx, `UPDATE jobs SET lease_until=clock_timestamp()-interval '1 second' WHERE id=$1`, queued.JobID)
	operationMust(t, err)
	worker, stopWorker := context.WithCancel(ctx)
	workerDone := make(chan error, 1)
	go func() { workerDone <- lib.WorkTargetBatches(worker, q, time.Minute) }()
	defer func() { stopWorker(); operationMust(t, <-workerDone) }()
	replacement := waitTargetJob(t, lib, queued.JobID, func(j api.Job) bool { return j.State == api.JobRunning && j.Attempts == 2 })
	if replacement.Progress != partial.Progress {
		t.Fatalf("reclaimed: %+v", replacement)
	}
	operationMust(t, block.Rollback(ctx))
	waitTargetJob(t, lib, queued.JobID, func(j api.Job) bool { return j.State == api.JobSucceeded })
	for _, offset := range []int{0, 500, 1000, 1500} {
		job, err := lib.GetJob(ctx, api.GetJobRequest{JobID: queued.JobID, Offset: offset})
		operationMust(t, err)
		var result api.BatchResult
		operationMust(t, json.Unmarshal(job.Result, &result))
		if job.State != api.JobSucceeded || job.Progress != 1 || result.OperationID != queued.OperationID || result.Applied != 1000 || result.Failed != 1 || result.Skipped != 0 || len(result.Items) != max(0, min(500, 1001-offset)) {
			t.Fatalf("page %d: job %s progress %f counts %d/%d/%d items %d", offset, job.State, job.Progress, result.Applied, result.Failed, result.Skipped, len(result.Items))
		}
		for i, item := range result.Items {
			want := api.BatchItem{PhotoID: int64(offset + i + 1), Status: "applied"}
			if want.PhotoID == 1001 {
				want.Status, want.Reason = "failed", "photo not found"
			}
			if item != want {
				t.Fatalf("page %d item %d: %+v want %+v", offset, i, item, want)
			}
		}
	}
	assertBulk := func(rating int, rev int64, tagged int) {
		t.Helper()
		var changed, tags int
		operationMust(t, pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM photos WHERE id<=1000 AND rating=$1 AND revision=$2),(SELECT count(*) FROM photo_tags)`, rating, rev).Scan(&changed, &tags))
		if changed != 1000 || tags != tagged {
			t.Fatalf("catalog: %d right revisions, %d tags", changed, tags)
		}
		operationPhoto(t, pool, 1002, 0, "none", "none", 0, "")
		operationPhoto(t, pool, 1003, 0, "none", "none", 0, "")
	}
	assertBulk(3, 1, 1000)
	undone, err := lib.UndoOperation(ctx, api.WriteRequest{ClientID: "ui", ClientName: "UI"}, "desktop", queued.OperationID, false, lib.OperationStore)
	operationMust(t, err)
	if undone.Applied != 1000 || undone.Failed != 0 || undone.Skipped != 0 {
		t.Fatalf("undo: %d/%d/%d", undone.Applied, undone.Failed, undone.Skipped)
	}
	assertBulk(0, 2, 0)
}

func waitTargetJob(t *testing.T, lib *Library, id int64, done func(api.Job) bool) api.Job {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		job, err := lib.GetJob(t.Context(), api.GetJobRequest{JobID: id})
		operationMust(t, err)
		if done(job) {
			return job
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("job %d did not reach expected state", id)
	return api.Job{}
}

func TestTargetBatchDirectLimitAndCancel(t *testing.T) {
	lib, pool := operationsFixture(t, 1001)
	ctx := t.Context()
	_, err := pool.Exec(ctx, `INSERT INTO library_roots(name,path,computer_id) SELECT 'photos','/generated',id FROM computers WHERE kind='server';
 INSERT INTO photo_files(photo_id,root_id,rel_path,file_name,size,mtime) SELECT id,1,
 CASE WHEN id<=1000 THEN 'direct/' ELSE '' END||id||'.raw',id||'.raw',1,now() FROM photos`, pgx.QueryExecModeSimpleProtocol)
	operationMust(t, err)
	rating := 1
	req := api.UpdatePhotosRequest{TargetWriteRequest: api.TargetWriteRequest{WriteRequest: api.WriteRequest{ClientID: "ui", ClientName: "UI"}, Target: api.Target{Folder: &api.FolderRef{Root: "photos", Path: "direct"}}}, Rating: &rating}
	direct, err := lib.UpdatePhotos(ctx, req, "desktop", 0)
	operationMust(t, err)
	if direct.Queued != nil || direct.Batch == nil || direct.Batch.Applied != 1000 || len(direct.Batch.Items) != 1000 {
		t.Fatalf("direct result: %+v", direct)
	}
	for i, item := range direct.Batch.Items {
		if item != (api.BatchItem{PhotoID: int64(i + 1), Status: "applied"}) {
			t.Fatalf("item %d: %+v", i, item)
		}
	}
	req.Target = api.Target{PhotoIDs: make([]int64, 1001)}
	for i := range req.Target.PhotoIDs {
		req.Target.PhotoIDs[i] = int64(i + 1)
	}
	_, err = lib.UpdatePhotos(ctx, req, "desktop", 0)
	operationCode(t, err, api.TooMany)
	req.Target = api.Target{Folder: &api.FolderRef{Root: "photos", Recursive: true}}
	_, err = lib.UpdatePhotos(ctx, req, "desktop", 0)
	operationCode(t, err, api.TooMany)
	limit := 1001
	req.Target.MaxPhotos = &limit
	rating = 5
	for _, running := range []bool{false, true} {
		out, err := lib.UpdatePhotos(ctx, req, "desktop", 0)
		operationMust(t, err)
		if out.Queued == nil {
			t.Fatal("expected queued response")
		}
		id := out.Queued.JobID
		q := jobs.NewQueue(pool)
		var claim jobs.Claim
		if running {
			claim, err = q.Claim(ctx, time.Minute)
			operationMust(t, err)
			if claim.Job.ID != id {
				t.Fatal(claim)
			}
		}
		cancelled, err := lib.CancelJob(ctx, api.CancelJobRequest{WriteRequest: api.WriteRequest{ClientName: "UI"}, JobID: id})
		operationMust(t, err)
		if !cancelled.CancelRequested {
			t.Fatal(cancelled)
		}
		if running {
			operationMust(t, lib.runTargetJob(ctx, claim))
			operationMust(t, q.Complete(ctx, claim, nil))
		}
		job, err := lib.GetJob(ctx, api.GetJobRequest{JobID: id})
		operationMust(t, err)
		var result api.BatchResult
		operationMust(t, json.Unmarshal(job.Result, &result))
		if job.State != api.JobCancelled || job.Progress != 0 || result.Failed != 1001 || result.Items[0].Reason == "" {
			t.Fatalf("cancelled job %s, %f, %d failed", job.State, job.Progress, result.Failed)
		}
		undone, err := lib.UndoOperation(ctx, api.WriteRequest{ClientID: "ui", ClientName: "UI"}, "desktop", out.Queued.OperationID, false, lib.OperationStore)
		operationMust(t, err)
		if undone.Applied != 0 || len(undone.Items) != 0 {
			t.Fatal(undone)
		}
	}
	var rightCount int
	operationMust(t, pool.QueryRow(ctx, `SELECT count(*) FROM photos WHERE id<=1000 AND rating=1 AND revision=1`).Scan(&rightCount))
	if rightCount != 1000 {
		t.Fatal(rightCount)
	}
	operationPhoto(t, pool, 1001, 0, "none", "none", 0, "")
}
