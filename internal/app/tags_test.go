package app

import (
	"slices"
	"testing"

	"github.com/sinkerine/yeuta/api"
)

func TestUpdateTagPreservesSmartMembership(t *testing.T) {
	l, p := operationsFixture(t, 3)
	ctx := t.Context()
	w := api.WriteRequest{ClientID: "ui"}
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
			w := api.WriteRequest{ClientID: "ui"}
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
				operationPhoto(t, p, 1, 0, "none", "none", 2, "")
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
				operationPhoto(t, p, 1, 0, "none", "none", 1, want)
			}
		})
	}
}
