package app

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/jobs"
)

func TestCollectionMembershipAndRevision(t *testing.T) {
	l, p := operationsFixture(t, 3)
	ctx := t.Context()
	w := api.WriteRequest{ClientID: "ui", ClientName: "UI"}
	rev := int64(0)
	created, err := l.UpdateCollection(ctx, api.UpdateCollectionRequest{WriteRequest: w, Action: "create", Kind: "manual", Name: " Set "}, "web", 0)
	operationMust(t, err)
	if created.Collection == nil || created.Collection.Name != "Set" || created.Collection.Revision != 0 {
		t.Fatal(created)
	}
	id := created.Collection.ID
	req := api.UpdateCollectionRequest{WriteRequest: w, Action: "add", CollectionID: &id, BaseRevision: &rev, Target: &api.Target{PhotoIDs: []int64{2, 1}}}
	added, err := l.UpdateCollection(ctx, req, "web", 0)
	operationMust(t, err)
	if added.Target.Batch == nil || added.Target.Batch.Applied != 2 {
		t.Fatal(added)
	}
	_, err = l.UpdateCollection(ctx, req, "web", 0)
	operationCode(t, err, api.Conflict)
	order := func(want string) {
		t.Helper()
		var got string
		operationMust(t, p.QueryRow(ctx, `SELECT coalesce(string_agg(photo_id::text,',' ORDER BY position,photo_id),'') FROM collection_photos WHERE collection_id=$1`, id).Scan(&got))
		if got != want {
			t.Fatalf("order %q, want %q", got, want)
		}
	}
	order("1,2")
	rev = 1
	repeat, err := l.UpdateCollection(ctx, req, "web", 0)
	operationMust(t, err)
	if repeat.Target.Batch.Skipped != 2 {
		t.Fatal(repeat)
	}
	req.Action = "remove"
	req.Target = nil
	req.PhotoIDs = []int64{1}
	removed, err := l.UpdateCollection(ctx, req, "web", 0)
	operationMust(t, err)
	if removed.Target.Batch.Applied != 1 {
		t.Fatal(removed)
	}
	order("2")
	_, err = l.UndoOperation(ctx, w, "web", removed.Target.Batch.OperationID, false, l.OperationStore)
	operationMust(t, err)
	order("1,2")
	rev = 3
	req.Action = "delete"
	req.PhotoIDs = nil
	deleted, err := l.UpdateCollection(ctx, req, "web", 0)
	operationMust(t, err)
	if deleted.Count != 2 {
		t.Fatal(deleted)
	}
	order("")
	undone, err := l.UndoOperation(ctx, w, "web", added.Target.Batch.OperationID, false, l.OperationStore)
	operationMust(t, err)
	if undone.Skipped != 2 || undone.Items[0].Reason != "collection not found" || undone.Items[1].Reason != "collection not found" {
		t.Fatal(undone)
	}
	for id := int64(1); id <= 3; id++ {
		operationPhoto(t, p, id, 0, "none", "none", 0, "")
	}
}

func TestSmartCollectionIsLiveAndRejectsMembershipChanges(t *testing.T) {
	l, _ := operationsFixture(t, 2)
	ctx := t.Context()
	w := api.WriteRequest{ClientID: "ui", ClientName: "UI"}
	filter := &api.Filter{Version: 1, Rating: &api.RatingFilter{Op: api.RatingGTE, Value: 3}}
	req := api.UpdateCollectionRequest{WriteRequest: w, Action: "create", Name: "Picks", Kind: "smart", Filter: filter}
	smart, err := l.UpdateCollection(ctx, req, "web", 0)
	operationMust(t, err)
	id := smart.Collection.ID
	source := &api.FilterSource{CollectionID: &id}
	got, err := l.SearchPhotoIDs(ctx, api.Filter{Version: 1, Source: source}, nil)
	operationMust(t, err)
	if got.Total != 0 {
		t.Fatal(got)
	}
	rating := 4
	batch, err := l.UpdatePhotos(ctx, api.UpdatePhotosRequest{TargetWriteRequest: api.TargetWriteRequest{WriteRequest: w, Target: api.Target{PhotoIDs: []int64{2}}}, Rating: &rating}, "web", 0)
	operationMust(t, err)
	if batch.Batch.Applied != 1 {
		t.Fatal(batch)
	}
	got, err = l.SearchPhotoIDs(ctx, api.Filter{Version: 1, Source: source}, nil)
	operationMust(t, err)
	if got.Total != 1 || !slices.Equal(got.PhotoIDs, []int64{2}) {
		t.Fatal(got)
	}
	req.Name = "nested"
	req.Filter = &api.Filter{Version: 1, Source: source}
	_, err = l.UpdateCollection(ctx, req, "web", 0)
	operationCode(t, err, api.InvalidArgument)
	rev := int64(0)
	req = api.UpdateCollectionRequest{WriteRequest: w, Action: "add", CollectionID: &id, BaseRevision: &rev, Target: &api.Target{PhotoIDs: []int64{1}}}
	_, err = l.UpdateCollection(ctx, req, "web", 0)
	operationCode(t, err, api.InvalidArgument)
	req.DryRun = true
	_, err = l.UpdateCollection(ctx, req, "web", 0)
	operationCode(t, err, api.InvalidArgument)
	req.Action, req.Target, req.PhotoIDs, req.DryRun = "remove", nil, []int64{2}, false
	_, err = l.UpdateCollection(ctx, req, "web", 0)
	operationCode(t, err, api.InvalidArgument)
	req.Action, req.PhotoIDs, req.Name, req.DryRun = "rename", nil, "Changed", true
	preview, err := l.UpdateCollection(ctx, req, "web", 0)
	operationMust(t, err)
	if preview.Count != 1 || preview.Collection != nil {
		t.Fatal(preview)
	}
	list, err := l.ListCollections(ctx)
	operationMust(t, err)
	if len(list.Collections) != 1 || !reflect.DeepEqual(list.Collections[0], *smart.Collection) {
		t.Fatal(list)
	}
	req.DryRun = false
	renamed, err := l.UpdateCollection(ctx, req, "web", 0)
	operationMust(t, err)
	if renamed.Collection.Name != "Changed" || renamed.Collection.Revision != 1 || renamed.Count != 1 {
		t.Fatal(renamed)
	}
}

func TestCollectionTargetJobUsesFrozenIDsAndOneUndo(t *testing.T) {
	l, p := operationsFixture(t, 1002)
	ctx := t.Context()
	_, err := p.Exec(ctx, `INSERT INTO library_roots(name,path,computer_id) SELECT 'photos','/generated',id FROM computers WHERE kind='server';
 INSERT INTO photo_files(photo_id,root_id,rel_path,file_name,size,mtime) SELECT id,1,'trip/'||id||'.arw',id||'.arw',1,now() FROM photos WHERE id<=1001`)
	operationMust(t, err)
	w := api.WriteRequest{ClientID: "ui", ClientName: "UI"}
	manual, err := l.UpdateCollection(ctx, api.UpdateCollectionRequest{WriteRequest: w, Action: "create", Name: "Trip", Kind: "manual"}, "web", 0)
	operationMust(t, err)
	id, rev, limit := manual.Collection.ID, int64(0), 1001
	add := api.UpdateCollectionRequest{WriteRequest: w, Action: "add", CollectionID: &id, BaseRevision: &rev, Target: &api.Target{Folder: &api.FolderRef{Root: "photos", Path: "trip"}, MaxPhotos: &limit}, DryRun: true}
	preview, err := l.UpdateCollection(ctx, add, "web", 1000)
	operationMust(t, err)
	if preview.Target.Preview.Count != 1001 || !slices.Equal(preview.Target.Preview.PhotoIDs, []int64{1001}) || len(preview.Target.Preview.FileNames) != 20 {
		t.Fatal(preview.Target.Preview)
	}
	add.DryRun = false
	queued, err := l.UpdateCollection(ctx, add, "web", 0)
	operationMust(t, err)
	job := queued.Target.Queued
	if job == nil || job.Count != 1001 {
		t.Fatal(queued)
	}
	_, err = p.Exec(ctx, `INSERT INTO photo_files(photo_id,root_id,rel_path,file_name,size,mtime) VALUES(1002,1,'trip/late.arw','late.arw',1,now())`)
	operationMust(t, err)
	q := jobs.NewQueue(p)
	claim, err := q.Claim(ctx, time.Minute)
	operationMust(t, err)
	if claim.Job.ID != job.JobID {
		t.Fatal(claim.Job)
	}
	operationMust(t, l.runTargetJob(ctx, claim))
	operationMust(t, q.Complete(ctx, claim, nil))
	finished, err := l.GetJob(ctx, api.GetJobRequest{JobID: job.JobID, Offset: 1000})
	operationMust(t, err)
	var result api.BatchResult
	operationMust(t, json.Unmarshal(finished.Result, &result))
	if finished.State != api.JobSucceeded || finished.Progress != 1 || result.OperationID != job.OperationID || result.Applied != 1001 || !slices.Equal(result.Items, []api.BatchItem{{PhotoID: 1001, Status: "applied"}}) {
		t.Fatal(finished, result)
	}
	var count, mismatch int
	operationMust(t, p.QueryRow(ctx, `SELECT count(*),count(*) FILTER(WHERE position<>photo_id-1 OR photo_id>1001) FROM collection_photos WHERE collection_id=$1`, id).Scan(&count, &mismatch))
	if count != 1001 || mismatch != 0 {
		t.Fatal(count, mismatch)
	}
	undone, err := l.UndoOperation(ctx, w, "web", job.OperationID, false, l.OperationStore)
	operationMust(t, err)
	if undone.Applied != 1001 || undone.Failed != 0 {
		t.Fatal(undone.Applied, undone.Failed)
	}
	operationMust(t, p.QueryRow(ctx, `SELECT count(*) FROM collection_photos WHERE collection_id=$1`, id).Scan(&count))
	if count != 0 {
		t.Fatal(count)
	}
}
