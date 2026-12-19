package app

import (
	"fmt"
	"github.com/sinkerine/yeuta/internal/equipment"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/sinkerine/yeuta/api"
)

func TestUpdatePhotosMetadataAndUndo(t *testing.T) {
	lib, pool := operationsFixture(t, 2)
	rating, flag, color := 4, api.FlagPick, api.ColorRed
	req := api.UpdatePhotosRequest{TargetWriteRequest: api.TargetWriteRequest{WriteRequest: api.WriteRequest{ClientName: "agent", ChangeID: "aaaa0000-0000-0000-0000-000000000001"}, Target: api.Target{PhotoIDs: []int64{1, 77}}}, Rating: &rating, Flag: &flag, ColorLabel: &color, AddTags: []string{" A ", "A", "new"}, RemoveTags: []string{"b"}}
	out, err := lib.UpdatePhotos(t.Context(), req, "mcp", 0)
	operationMust(t, err)
	if out.Batch == nil || out.Batch.Applied != 1 || out.Batch.Failed != 1 || out.Batch.Items[1].PhotoID != 77 || out.Batch.Items[1].Reason != "photo not found" {
		t.Fatalf("batch = %+v", out.Batch)
	}
	photo, err := lib.GetPhoto(t.Context(), api.GetPhotoRequest{PhotoID: 1})
	operationMust(t, err)
	if photo.Rating != 4 || photo.Flag != flag || photo.ColorLabel != color || len(photo.Tags) != 2 || photo.Tags[0] != "a" || photo.Tags[1] != "new" || photo.Revision != 1 {
		t.Fatalf("photo = %+v", photo)
	}
	_, err = lib.UndoOperation(t.Context(), api.WriteRequest{ClientID: "ui", ClientName: "UI"}, "web", out.Batch.OperationID, false, lib.OperationStore)
	operationMust(t, err)
	operationPhoto(t, pool, 1, 0, "none", "none", 2, "")
	replay, err := lib.UpdatePhotos(t.Context(), req, "mcp", 0)
	operationMust(t, err)
	if replay.Batch == nil || replay.Batch.OperationID != out.Batch.OperationID {
		t.Fatalf("replay = %+v", replay)
	}
	operationPhoto(t, pool, 1, 0, "none", "none", 2, "")
	rating = 5
	_, err = lib.UpdatePhotos(t.Context(), req, "mcp", 0)
	operationCode(t, err, api.Conflict)
	req.ChangeID = ""
	req.AddTags = []string{" "}
	_, err = lib.UpdatePhotos(t.Context(), req, "mcp", 0)
	operationCode(t, err, api.InvalidArgument)
}

func TestSetLensProfileApplyClearUndo(t *testing.T) {
	lib, pool := operationsFixture(t, 1)
	dir := t.TempDir()
	operationMust(t, os.Mkdir(filepath.Join(dir, "lenses"), 0700))
	for id, name := range map[string]string{"auto": "example 35mm", "override": "example 50mm"} {
		body := fmt.Sprintf("id=%q\nversion=1\nenabled=true\n[match]\nlens_name=%q\n", id, name)
		operationMust(t, os.WriteFile(filepath.Join(dir, "lenses", id+".toml"), []byte(body), 0600))
	}
	profiles, err := equipment.Reload(dir, nil)
	operationMust(t, err)
	lib.profiles = equipment.NewActiveProfiles(profiles)
	_, err = pool.Exec(t.Context(), `UPDATE photos SET lens_name='Example 35mm',lens_profile_id='auto' WHERE id=1`)
	operationMust(t, err)
	request := api.SetLensProfileRequest{TargetWriteRequest: api.TargetWriteRequest{WriteRequest: api.WriteRequest{ClientID: "ui", ClientName: "UI"}, Target: api.Target{PhotoIDs: []int64{1}}}}
	assertLens := func(override, effective string, rev int64) {
		t.Helper()
		p, err := lib.GetPhoto(t.Context(), api.GetPhotoRequest{PhotoID: 1})
		operationMust(t, err)
		if p.LensProfileOverride != override || p.LensProfileID != effective || p.Revision != rev {
			t.Fatalf("lens state: %+v", p)
		}
	}
	unknown := "unknown"
	request.ProfileID = &unknown
	_, err = lib.SetLensProfile(t.Context(), request, "web", 0)
	operationCode(t, err, api.NotFound)
	assertLens("", "auto", 0)
	override := "override"
	request.ProfileID = &override
	out, err := lib.SetLensProfile(t.Context(), request, "web", 0)
	operationMust(t, err)
	if out.Batch == nil || out.Batch.Applied != 1 {
		t.Fatalf("set: %+v", out.Batch)
	}
	assertLens("override", "override", 1)
	request.ProfileID = nil
	clear, err := lib.SetLensProfile(t.Context(), request, "web", 0)
	operationMust(t, err)
	if clear.Batch == nil || clear.Batch.Applied != 1 {
		t.Fatalf("clear: %+v", clear.Batch)
	}
	assertLens("", "auto", 2)
	for i, step := range []struct {
		id                  int64
		redo                bool
		override, effective string
	}{{clear.Batch.OperationID, false, "override", "override"}, {out.Batch.OperationID, false, "", "auto"}, {out.Batch.OperationID, true, "override", "override"}, {clear.Batch.OperationID, true, "", "auto"}} {
		got, err := lib.UndoOperation(t.Context(), request.WriteRequest, "web", step.id, step.redo, lib.OperationStore)
		operationMust(t, err)
		if got.Applied != 1 || got.Items[0].PhotoID != 1 {
			t.Fatalf("lens history: %+v", got)
		}
		assertLens(step.override, step.effective, int64(i)+3)
	}
	// Removed profiles are not valid new overrides, even if their version was seen before.
	operationMust(t, os.Remove(filepath.Join(dir, "lenses", "override.toml")))
	next, err := equipment.Reload(dir, profiles)
	operationMust(t, err)
	lib.profiles = equipment.NewActiveProfiles(next)
	request.ProfileID = &override
	_, err = lib.SetLensProfile(t.Context(), request, "web", 0)
	operationCode(t, err, api.NotFound)
	assertLens("", "auto", 6)
}

func TestUpdatePhotosTagsUseUnicodeCaseFold(t *testing.T) {
	lib, pool := operationsFixture(t, 1)
	req := api.UpdatePhotosRequest{TargetWriteRequest: api.TargetWriteRequest{WriteRequest: api.WriteRequest{ClientID: "ui", ClientName: "UI"}, Target: api.Target{PhotoIDs: []int64{1}}}, AddTags: []string{" Straße ", "STRASSE"}}
	out, err := lib.UpdatePhotos(t.Context(), req, "web", 0)
	operationMust(t, err)
	if out.Batch == nil || out.Batch.Applied != 1 {
		t.Fatal(out.Batch)
	}
	got, err := lib.GetPhoto(t.Context(), api.GetPhotoRequest{PhotoID: 1})
	operationMust(t, err)
	if len(got.Tags) != 1 || got.Tags[0] != "Straße" {
		t.Fatal(got.Tags)
	}
	filtered, err := lib.SearchPhotos(t.Context(), api.SearchPhotosRequest{Filter: api.Filter{Version: 1, Tag: []string{"STRASSE"}}})
	operationMust(t, err)
	if filtered.Total != 1 || len(filtered.PhotoIDs) != 1 || filtered.PhotoIDs[0] != 1 {
		t.Fatal(filtered)
	}
	req.AddTags = nil
	req.RemoveTags = []string{" strasse "}
	out, err = lib.UpdatePhotos(t.Context(), req, "web", 0)
	operationMust(t, err)
	if out.Batch == nil || out.Batch.Applied != 1 {
		t.Fatal(out.Batch)
	}
	operationPhoto(t, pool, 1, 0, "none", "none", 2, "")
	var count int
	operationMust(t, pool.QueryRow(t.Context(), `SELECT count(*) FROM tags WHERE name IN ('Straße','STRASSE')`).Scan(&count))
	if count != 1 {
		t.Fatal(count)
	}
}

func TestSearchPhotosFullAndPage(t *testing.T) {
	lib, _ := operationsFixture(t, 501)
	req := api.SearchPhotosRequest{Filter: api.Filter{Version: api.FilterVersion}}
	full, err := lib.SearchPhotoIDs(t.Context(), req.Filter, req.Sort)
	operationMust(t, err)
	page, err := lib.SearchPhotos(t.Context(), req)
	operationMust(t, err)
	if full.Total != 501 || len(full.PhotoIDs) != 501 || page.Total != 501 || len(page.PhotoIDs) != api.DefaultSearchPageSize || !slices.Equal(page.PhotoIDs, full.PhotoIDs[:api.DefaultSearchPageSize]) {
		t.Fatalf("full %d/%d, page %d/%d", len(full.PhotoIDs), full.Total, len(page.PhotoIDs), page.Total)
	}
	for i, id := range full.PhotoIDs {
		if id != int64(i+1) {
			t.Fatalf("full order at %d: %d", i, id)
		}
	}
}
