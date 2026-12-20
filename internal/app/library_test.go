package app

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/catalog"
	"github.com/sinkerine/yeuta/internal/equipment"
	"github.com/sinkerine/yeuta/internal/host"
	"github.com/sinkerine/yeuta/tests/fixtures"
	"github.com/sinkerine/yeuta/tests/originals"
	"github.com/sinkerine/yeuta/tests/testdb"
)

func TestLibraryUseCases(t *testing.T) {
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, testdb.Open(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(catalog.Migrate(ctx, pool))
	root := t.TempDir()
	profilesDir := t.TempDir()
	rootHandle, err := os.OpenRoot(root)
	must(err)
	defer func() { _ = rootHandle.Close() }()
	files, err := catalog.NewServerFiles(ctx, pool)
	must(err)
	must(files.SyncRoots(ctx, []catalog.RootConfig{{Name: "r", Path: root, UploadTarget: true}}))
	profiles, err := equipment.Reload(profilesDir, nil)
	must(err)
	raw, err := fixtures.SyntheticARW(1, fixtures.ValidARW)
	must(err)
	must(os.Mkdir(filepath.Join(root, "sub"), 0700))
	path := filepath.Join(root, "sub", "a.arw")
	must(os.WriteFile(path, raw, 0600))
	var id int64
	must(pool.QueryRow(ctx, `INSERT INTO photos(quick_key,camera_make) VALUES (decode(repeat('01',32),'hex'),'Sony') RETURNING id`).Scan(&id))
	st, err := os.Stat(path)
	must(err)
	_, err = pool.Exec(ctx, `INSERT INTO photo_files(photo_id,root_id,rel_path,file_name,size,mtime) SELECT $1,id,'sub/a.arw','a.arw',$2,$3 FROM library_roots`, id, st.Size(), st.ModTime())
	must(err)
	opens := 0
	app := NewLibrary(pool, map[string]string{"r": root}, profilesDir, t.TempDir(), equipment.NewActiveProfiles(profiles), func(key host.FileKey) (*os.File, error) { opens++; return rootHandle.Open(key.RelPath) }, nil)
	p, err := app.GetPhoto(ctx, api.GetPhotoRequest{PhotoID: id})
	must(err)
	if len(p.Files) != 1 || p.Metadata.CameraMake != "Sony" {
		t.Fatalf("photo: %+v", p)
	}
	thumbnail, err := func() (api.GetThumbnailResult, error) {
		defer originals.Protect(t, rootHandle.FS())()
		return app.GetThumbnail(ctx, api.GetThumbnailRequest{PhotoID: id})
	}()
	must(err)
	if len(thumbnail.Data) == 0 {
		t.Fatal("empty preview")
	}
	got, err := app.GetThumbnail(ctx, api.GetThumbnailRequest{PhotoID: id})
	must(err)
	if opens != 1 || !bytes.Equal(got.Data, thumbnail.Data) {
		t.Fatalf("pending cache hit: opens=%d", opens)
	}
	digest := sha256.Sum256(raw)
	_, err = pool.Exec(ctx, `UPDATE photos SET content_hash=$1 WHERE id=$2`, digest[:], id)
	must(err)
	got, err = app.GetThumbnail(ctx, api.GetThumbnailRequest{PhotoID: id})
	must(err)
	if opens != 1 || !bytes.Equal(got.Data, thumbnail.Data) {
		t.Fatalf("promotion opened the original: opens=%d", opens)
	}
	moved := filepath.Join(root, "sub", "moved.arw")
	must(os.Rename(path, moved))
	_, err = pool.Exec(ctx, `UPDATE photo_files SET rel_path='sub/moved.arw',file_name='moved.arw' WHERE photo_id=$1`, id)
	must(err)
	got, err = app.GetThumbnail(ctx, api.GetThumbnailRequest{PhotoID: id})
	must(err)
	if opens != 1 || !bytes.Equal(got.Data, thumbnail.Data) {
		t.Fatalf("moved original reopened: opens=%d", opens)
	}
	must(os.Remove(moved))
	_, err = pool.Exec(ctx, `UPDATE photo_files SET available=false WHERE photo_id=$1`, id)
	must(err)
	cached, err := app.GetThumbnail(ctx, api.GetThumbnailRequest{PhotoID: id})
	must(err)
	if opens != 1 || !bytes.Equal(cached.Data, thumbnail.Data) {
		t.Fatalf("missing original lost its preview: opens=%d", opens)
	}

	folders, err := app.ListLibraryFolders(ctx, api.ListLibraryFoldersRequest{})
	must(err)
	if len(folders.Folders) != 2 || folders.Folders[0].PhotoCount != 1 || folders.Folders[1].PhotoCount != 1 {
		t.Fatalf("folders: %+v", folders)
	}
	req := api.UpdateLibraryFolderRequest{WriteRequest: api.WriteRequest{ClientName: "test", ChangeID: "7e2897c3-0000-4000-a000-000000000001"}, Folder: api.FolderRef{Root: "r", Path: "sub"}, Action: "watch"}
	first, err := app.UpdateLibraryFolder(ctx, req)
	must(err)
	if !first.Folder.Watched {
		t.Fatal(first)
	}
	req.ChangeID = ""
	req.Action = "unwatch"
	latest, err := app.UpdateLibraryFolder(ctx, req)
	must(err)
	if latest.Folder.Watched || latest.Folder.PhotoCount != 1 {
		t.Fatal(latest)
	}
	req.ChangeID = "7e2897c3-0000-4000-a000-000000000001"
	_, err = app.UpdateLibraryFolder(ctx, req)
	var conflict api.Error
	if !errors.As(err, &conflict) || conflict.Code != api.Conflict {
		t.Fatalf("different folders request replayed: %v", err)
	}
	req.Action = "watch"

	replay, err := app.UpdateLibraryFolder(ctx, req)
	must(err)
	if !replay.Folder.Watched {
		t.Fatal(replay)
	}
	req.ChangeID = "7e2897c3-0000-4000-a000-000000000002"
	req.Action = "rescan"
	rescan, err := app.UpdateLibraryFolder(ctx, req)
	must(err)
	if rescan.JobID == nil {
		t.Fatal(rescan)
	}
	firstJobID := *rescan.JobID
	repeat, err := app.UpdateLibraryFolder(ctx, req)
	must(err)
	if repeat.JobID == nil || *repeat.JobID != firstJobID {
		t.Fatalf("rescan replay changed jobs: %+v", repeat)
	}
	req.ChangeID = ""
	req.Folder.Path = "../outside"
	_, err = app.UpdateLibraryFolder(ctx, req)
	var pathErr api.Error
	if !errors.As(err, &pathErr) || pathErr.Code != api.InvalidArgument {
		t.Fatalf("path escaped root: %v", err)
	}
	_, err = app.GetJob(ctx, api.GetJobRequest{JobID: firstJobID})
	must(err)
	_, err = app.CancelJob(ctx, api.CancelJobRequest{WriteRequest: api.WriteRequest{ClientName: "test"}, JobID: *rescan.JobID})
	must(err)
	cancel := api.CancelJobRequest{WriteRequest: api.WriteRequest{ClientName: "test", ChangeID: "7e2897c3-0000-4000-a000-000000000022"}, JobID: firstJobID}
	sameCancel, err := app.CancelJob(ctx, cancel)
	must(err)
	if sameCancel.ID != firstJobID || sameCancel.State != api.JobCancelled {
		t.Fatalf("cancel: %+v", sameCancel)
	}
	cancel.JobID++
	_, err = app.CancelJob(ctx, cancel)
	if !errors.As(err, &conflict) || conflict.Code != api.Conflict {
		t.Fatalf("different cancel replayed: %v", err)
	}

	state := api.JobCancelled
	listed, err := app.ListJobs(ctx, api.ListJobsRequest{State: &state})
	must(err)
	if len(listed.Jobs) != 1 {
		t.Fatal(listed)
	}
	_, err = app.ListEquipment(ctx, api.ListEquipmentRequest{})
	must(err)
	must(os.Mkdir(filepath.Join(profilesDir, "cameras"), 0700))
	profile := filepath.Join(profilesDir, "cameras", "example.toml")
	must(os.WriteFile(profile, []byte("id = \"example\"\nversion = 1\nenabled = true\nraw_extensions = [\"arw\"]\n[match]\nmake = \"SONY\"\nmodel = \"X1\"\n"), 0600))
	_, err = pool.Exec(ctx, `UPDATE photos SET camera_model='X1' WHERE id=$1`, id)
	must(err)
	reloaded, err := app.ReloadEquipment(ctx, api.ReloadEquipmentRequest{ClientName: "test", ChangeID: "7e2897c3-0000-4000-a000-000000000003"})
	must(err)
	if len(reloaded.Profiles) != 1 || len(reloaded.Errors) != 0 {
		t.Fatal(reloaded)
	}
	must(os.WriteFile(profile, []byte("broken profile"), 0600))
	replayProfiles, err := app.ReloadEquipment(ctx, api.ReloadEquipmentRequest{ClientName: "test", ChangeID: "7e2897c3-0000-4000-a000-000000000003"})
	must(err)
	if len(replayProfiles.Errors) != 0 {
		t.Fatal(replayProfiles)
	}
	invalidProfiles, err := app.ReloadEquipment(ctx, api.ReloadEquipmentRequest{ClientName: "test"})
	must(err)
	if len(invalidProfiles.Profiles) != 1 || len(invalidProfiles.Errors) != 1 {
		t.Fatal(invalidProfiles)
	}
	p, err = app.GetPhoto(ctx, api.GetPhotoRequest{PhotoID: id})
	must(err)
	if p.CameraProfileID != "example" || p.DevelopStatus != "ready" {
		t.Fatal(p)
	}
}

func TestListLibraryFoldersCountsDistinctPhotosAtCatalogScale(t *testing.T) {
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, testdb.Open(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := catalog.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if err := fixtures.LoadCatalog(ctx, pool, 29); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO photo_files(photo_id,root_id,rel_path,file_name,size,mtime)
  SELECT photo_id,root_id,'folder-00/nested/copy.arw','copy.arw',size,mtime FROM photo_files
  WHERE rel_path='folder-00/frame-000000.arw'`); err != nil {
		t.Fatal(err)
	}
	library := &Library{pool: pool}
	got, err := library.ListLibraryFolders(ctx, api.ListLibraryFoldersRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Folders) != 26 || got.Folders[0].PhotoCount != fixtures.CatalogPhotoCount || got.Folders[1].PhotoCount != 4167 || got.Folders[2].PhotoCount != 1 {
		t.Fatalf("wrong distinct ancestor counts: %+v", got.Folders)
	}
}
