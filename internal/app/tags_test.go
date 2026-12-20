package app

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/change"
)

func TestUpdateTagPreservesSmartMembership(t *testing.T) {
	l, p := operationsFixture(t, 3)
	ctx := t.Context()
	w := api.WriteRequest{ClientID: "ui", ClientName: "UI"}
	_, err := p.Exec(ctx, `INSERT INTO photo_tags VALUES(1,1),(1,2),(2,1),(3,2)`)
	operationMust(t, err)
	c, err := l.UpdateCollection(ctx, api.UpdateCollectionRequest{WriteRequest: w, Action: "create", Name: "saved", Kind: "smart", Filter: &api.Filter{Version: 1, Tag: []string{"A", "b"}}}, "web", 0)
	operationMust(t, err)
	id := c.Collection.ID
	search := func(ids ...int64) {
		t.Helper()
		got, err := l.SearchPhotoIDs(ctx, api.Filter{Version: 1, Source: &api.FilterSource{CollectionID: &id}}, nil)
		operationMust(t, err)
		if !slices.Equal(got.PhotoIDs, ids) {
			t.Fatalf("search: %v want %v", got, ids)
		}
	}
	search(1, 2, 3)
	req := api.UpdateTagRequest{WriteRequest: w, Action: "rename", TagID: 1, Name: " A ", DryRun: true}
	got, err := l.UpdateTag(ctx, req, "web")
	operationMust(t, err)
	if got.Count != 2 {
		t.Fatal(got)
	}
	list, err := l.ListTags(ctx)
	operationMust(t, err)
	if len(list.Tags) != 2 || list.Tags[0].Name != "a" || list.Tags[0].Count != 2 {
		t.Fatal(list)
	}
	req.DryRun = false
	req.Name = "B"
	_, err = l.UpdateTag(ctx, req, "web")
	operationCode(t, err, api.Conflict)
	req.Name = " A "
	_, err = l.UpdateTag(ctx, req, "web")
	operationMust(t, err)
	search(1, 2, 3)
	dst := int64(2)
	req.Action, req.Name, req.DestinationID = "merge", "", &dst
	req.DryRun = true
	preview, err := l.UpdateTag(ctx, req, "web")
	operationMust(t, err)
	if preview.Count != 2 {
		t.Fatal(preview)
	}
	list, err = l.ListTags(ctx)
	operationMust(t, err)
	if !slices.Equal(list.Tags, []api.Tag{{ID: 1, Name: "A", Count: 2}, {ID: 2, Name: "b", Count: 2}}) {
		t.Fatal(list)
	}
	req.DryRun = false

	got, err = l.UpdateTag(ctx, req, "web")
	operationMust(t, err)
	if got.Count != 2 {
		t.Fatal(got)
	}
	search(1, 2, 3)
	list, err = l.ListTags(ctx)
	operationMust(t, err)
	if !slices.Equal(list.Tags, []api.Tag{{ID: 2, Name: "b", Count: 3}}) {
		t.Fatal(list)
	}
	req.Action, req.DestinationID = "delete", nil
	req.TagID = 2
	req.DryRun = true
	preview, err = l.UpdateTag(ctx, req, "web")
	operationMust(t, err)
	if preview.Count != 3 {
		t.Fatal(preview)
	}
	search(1, 2, 3)
	req.DryRun = false

	got, err = l.UpdateTag(ctx, req, "web")
	operationMust(t, err)
	if got.Count != 3 {
		t.Fatal(got)
	}
	search()
}

func TestPhotoTagHistoryAfterTagAdministration(t *testing.T) {
	for _, action := range []string{"rename", "merge", "delete"} {
		t.Run(action, func(t *testing.T) {
			l, p := operationsFixture(t, 1)
			ctx := t.Context()
			w := api.WriteRequest{ClientID: "ui", ClientName: "UI"}
			got, err := l.UpdatePhotos(ctx, api.UpdatePhotosRequest{TargetWriteRequest: api.TargetWriteRequest{WriteRequest: w, Target: api.Target{PhotoIDs: []int64{1}}}, AddTags: []string{"a"}}, "web", 0)
			operationMust(t, err)
			if got.Batch.Applied != 1 {
				t.Fatal(got)
			}
			req := api.UpdateTagRequest{WriteRequest: w, Action: action, TagID: 1}
			dst := int64(2)
			switch action {
			case "rename":
				req.Name = "new"
			case "merge":
				req.DestinationID = &dst
			}
			result, err := l.UpdateTag(ctx, req, "web")
			operationMust(t, err)
			if result.Count != 1 {
				t.Fatal(result)
			}
			undone, err := l.UndoOperation(ctx, w, "web", got.Batch.OperationID, false, l.OperationStore)
			operationMust(t, err)
			if action == "rename" {
				if undone.Applied != 1 {
					t.Fatal(undone)
				}
				operationPhoto(t, p, 1, 0, "none", "none", 3, "")
				redo, err := l.UndoOperation(ctx, w, "web", got.Batch.OperationID, true, l.OperationStore)
				operationMust(t, err)
				if redo.Applied != 1 {
					t.Fatal(redo)
				}
				photo, err := l.GetPhoto(ctx, api.GetPhotoRequest{PhotoID: 1})
				operationMust(t, err)
				if !slices.Equal(photo.Tags, []string{"new"}) {
					t.Fatal(photo.Tags)
				}
			} else {
				if undone.Skipped != 1 || undone.Items[0].Reason != "changed elsewhere: tag:1" {
					t.Fatal(undone)
				}
				want := ""
				if action == "merge" {
					want = "2"
				}
				operationPhoto(t, p, 1, 0, "none", "none", 2, want)
			}
		})
	}
}

func TestTagAdministrationRevisionsAndEvents(t *testing.T) {
	l, p := operationsFixture(t, 3)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	_, err := p.Exec(ctx, `INSERT INTO photo_tags VALUES(1,1),(1,2),(2,1),(3,2)`)
	operationMust(t, err)
	w := api.WriteRequest{ClientID: "tag-admin", ClientName: "Tag Admin"}
	smart, err := l.UpdateCollection(ctx, api.UpdateCollectionRequest{WriteRequest: w, Action: "create", Name: "Saved", Kind: "smart", Filter: &api.Filter{Version: 1, Tag: []string{"a"}}}, "web", 0)
	operationMust(t, err)
	listener, err := p.Acquire(ctx)
	operationMust(t, err)
	defer listener.Release()
	_, err = listener.Exec(ctx, `LISTEN `+change.Channel)
	operationMust(t, err)
	dst := int64(2)
	id := smart.Collection.ID
	for i, tc := range []struct {
		action, name string
		id           int64
		dest         *int64
		ids, live    []int64
		stored       string
	}{
		{"rename", "Harbor", 1, nil, []int64{1, 2}, []int64{1, 2}, "Harbor"},
		{"merge", "", 1, &dst, []int64{1, 2}, []int64{1, 2, 3}, "b"},
		{"delete", "", 2, nil, []int64{1, 2, 3}, nil, "b"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			result, err := l.UpdateTag(ctx, api.UpdateTagRequest{WriteRequest: w, Action: tc.action, TagID: tc.id, Name: tc.name, DestinationID: tc.dest}, "web")
			operationMust(t, err)
			if result.Count != len(tc.ids) {
				t.Fatal(result)
			}
			rev := int64(min(i+1, 2))
			var stored string
			var revision int64
			operationMust(t, p.QueryRow(ctx, `SELECT filter->'tag'->>0,revision FROM collections WHERE id=$1`, id).Scan(&stored, &revision))
			if stored != tc.stored || revision != rev {
				t.Fatalf("stored tag %q, revision %d", stored, revision)
			}
			live, err := l.SearchPhotoIDs(ctx, api.Filter{Version: 1, Source: &api.FilterSource{CollectionID: &id}}, nil)
			operationMust(t, err)
			if !slices.Equal(live.PhotoIDs, tc.live) {
				t.Fatal(live)
			}
			for photo := int64(1); photo <= 3; photo++ {
				var got int64
				operationMust(t, p.QueryRow(ctx, `SELECT revision FROM photos WHERE id=$1`, photo).Scan(&got))
				want := int64(i + 1)
				if photo == 3 {
					want = 0
					if i == 2 {
						want = 1
					}
				}
				if got != want {
					t.Fatalf("photo %d revision %d, want %d", photo, got, want)
				}
			}
			eventCtx, stop := context.WithTimeout(ctx, time.Second)
			defer stop()
			events := map[api.ChangeKind]api.ChangeEvent{}
			wantEvents := 3
			if tc.action == "delete" {
				wantEvents = 2
			}
			for range wantEvents {
				n, err := listener.Conn().WaitForNotification(eventCtx)
				operationMust(t, err)
				var e api.ChangeEvent
				operationMust(t, json.Unmarshal([]byte(n.Payload), &e))
				events[e.Kind] = e
			}
			e := events[api.ChangePhoto]
			if e.ClientID != w.ClientID || !slices.Equal(e.IDs, tc.ids) || !slices.Equal(e.Fields, []string{"tags"}) {
				t.Fatal(e)
			}
			e = events[api.ChangeCollection]
			if i < 2 && (!slices.Equal(e.IDs, []int64{id}) || !slices.Equal(e.Fields, []string{"filter"}) || e.ClientID != w.ClientID) {
				t.Fatal(e)
			}
		})
	}
}

func TestTagMergeRacesPhotoBatchAndUndo(t *testing.T) {
	l, p := operationsFixture(t, 2)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	w := api.WriteRequest{ClientID: "batch", ClientName: "Batch"}
	target := api.Target{PhotoIDs: []int64{2, 1}}
	update := func(add string) (api.BatchResult, error) {
		out, err := l.UpdatePhotos(ctx, api.UpdatePhotosRequest{TargetWriteRequest: api.TargetWriteRequest{WriteRequest: w, Target: target}, AddTags: []string{add}}, "web", 0)
		if err != nil {
			return api.BatchResult{}, err
		}
		return *out.Batch, nil
	}
	before, err := update("a")
	operationMust(t, err)
	if before.Applied != 2 {
		t.Fatal(before)
	}
	lock, err := p.Begin(ctx)
	operationMust(t, err)
	defer func() { _ = lock.Rollback(ctx) }()
	_, err = lock.Exec(ctx, `SELECT id FROM photos WHERE id=1 FOR NO KEY UPDATE`)
	operationMust(t, err)
	done := make(chan error, 3)
	var merged api.UpdateTagResult
	var batch, undone api.BatchResult
	go func() {
		dst := int64(2)
		var err error
		merged, err = l.UpdateTag(ctx, api.UpdateTagRequest{WriteRequest: api.WriteRequest{ClientID: "admin", ClientName: "Admin"}, Action: "merge", TagID: 1, DestinationID: &dst}, "web")
		done <- err
	}()
	// Put merge first in the lock queue. It holds the tag locks while it waits
	// for the photo row, so both concurrent callers must wait without a cycle.
	blocker := lock.Conn().PgConn().PID()
	for {
		var blocked bool
		operationMust(t, p.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE $1::integer=ANY(pg_blocking_pids(pid)))`, blocker).Scan(&blocked))
		if blocked {
			break
		}
		time.Sleep(time.Millisecond)
	}
	go func() { var err error; batch, err = update("extra"); done <- err }()
	go func() {
		var err error
		undone, err = l.UndoOperation(ctx, w, "web", before.OperationID, false, l.OperationStore)
		done <- err
	}()
	for {
		var waiting int
		operationMust(t, p.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE cardinality(pg_blocking_pids(pid))>0`).Scan(&waiting))
		if waiting >= 3 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	operationMust(t, lock.Commit(ctx))
	for range 3 {
		operationMust(t, <-done)
	}
	if batch.Applied != 2 || merged.Count != 2 || undone.Applied != 0 || undone.Skipped != 2 {
		t.Fatalf("merge %+v batch %+v undo %+v", merged, batch, undone)
	}
	for i, item := range undone.Items {
		if item != (api.BatchItem{PhotoID: int64(i + 1), Status: "skipped", Reason: "changed elsewhere: tag:1"}) {
			t.Fatal(item)
		}
	}
	want := []string{"b", "extra"}
	for id := int64(1); id <= 2; id++ {
		photo, err := l.GetPhoto(ctx, api.GetPhotoRequest{PhotoID: id})
		operationMust(t, err)
		if photo.Revision != 3 || !slices.Equal(photo.Tags, want) {
			t.Fatal(photo)
		}
	}
}
