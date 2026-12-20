package catalog_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/catalog"
	"github.com/sinkerine/yeuta/internal/host"
	"github.com/sinkerine/yeuta/internal/ingest"
	"github.com/sinkerine/yeuta/internal/storage"
	"github.com/sinkerine/yeuta/tests/originals"
	"github.com/sinkerine/yeuta/tests/testdb"
)

func setupFiles(t *testing.T) (context.Context, *pgxpool.Pool, *catalog.Files, string, ingest.OpenOriginal, fs.FS) {
	t.Helper()
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, testdb.Open(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := catalog.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	files, err := catalog.NewServerFiles(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := files.SyncRoots(ctx, []catalog.RootConfig{{Name: "incoming", Path: dir, UploadTarget: true}}); err != nil {
		t.Fatal(err)
	}
	root, err := storage.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	open := func(key host.FileKey) (*os.File, error) { return root.Open(key.RelPath) }
	return ctx, pool, files, dir, open, root.FS()
}

func TestFilesIdentity(t *testing.T) {
	ctx, pool, files, dir, open, libraryFS := setupFiles(t)
	write := func(name string, data []byte) host.FileKey {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
		return host.FileKey{Root: "incoming", RelPath: name}
	}
	observe := func(key host.FileKey, hash *[32]byte) (host.File, error) {
		defer originals.Protect(t, libraryFS)()
		return ingest.Identify(ctx, files, open, host.Observation{Key: key, ContentHash: hash})
	}
	require := func(key host.FileKey, hash *[32]byte) host.File {
		t.Helper()
		file, err := observe(key, hash)
		if err != nil {
			t.Fatal(err)
		}
		return file
	}
	checkHash := func(id int64, exists bool) {
		t.Helper()
		var got bool
		if err := pool.QueryRow(ctx, "SELECT content_hash IS NOT NULL FROM photos WHERE id=$1", id).Scan(&got); err != nil || got != exists {
			t.Fatalf("photo %d hash present=%v, %v; want %v", id, got, err, exists)
		}
	}
	dup := []byte("duplicate content")
	original := require(write("one.arw", dup), nil)
	checkHash(original.PhotoID, false)
	second := require(write("two.arw", dup), nil)
	checkHash(original.PhotoID, true)
	uploadedHash := shaTest(t, ctx, open, second.Key)
	if second.PhotoID != original.PhotoID || require(second.Key, &uploadedHash) != second || require(write("upload-again.arw", dup), &uploadedHash).PhotoID != original.PhotoID {
		t.Fatal("duplicate path or replay split identity")
	}
	if _, err := pool.Exec(ctx, "UPDATE photos SET rating=4 WHERE id=$1", original.PhotoID); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, "one.arw"), filepath.Join(dir, "moved.arw")); err != nil {
		t.Fatal(err)
	}
	if err := files.MarkMissing(ctx, original); err != nil {
		t.Fatal(err)
	}
	moved := require(host.FileKey{Root: "incoming", RelPath: "moved.arw"}, nil)
	var rating int
	if err := pool.QueryRow(ctx, "SELECT rating FROM photos WHERE id=$1", moved.PhotoID).Scan(&rating); err != nil || moved.PhotoID != original.PhotoID || rating != 4 {
		t.Fatalf("move: %+v rating=%d %v", moved, rating, err)
	}

	unknown := []byte("unknown content")
	offline := require(write("offline.arw", unknown), nil)
	if err := os.Remove(filepath.Join(dir, "offline.arw")); err != nil {
		t.Fatal(err)
	}
	if err := files.MarkMissing(ctx, offline); err != nil {
		t.Fatal(err)
	}
	incoming := write("pending.arw", unknown)
	if _, err := observe(incoming, nil); !errors.Is(err, ingest.ErrIdentityPending) {
		t.Fatalf("want pending, got %v", err)
	}
	var visible int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM photo_files WHERE rel_path='pending.arw'").Scan(&visible); err != nil || visible != 0 {
		t.Fatalf("pending arrival visible: %d %v", visible, err)
	}

	collision := make([]byte, (2<<20)+8)
	a := require(write("collision-a.arw", collision), nil)
	collision[1<<20]++
	b := require(write("collision-b.arw", collision), nil)
	if a.PhotoID == b.PhotoID {
		t.Fatal("quick-key collision merged different photos")
	}
	checkHash(a.PhotoID, true)
	checkHash(b.PhotoID, true)

	concurrent := []byte("simultaneous unique bytes")
	keys := []host.FileKey{write("arrive-a.arw", concurrent), write("arrive-b.arw", concurrent)}
	var wg sync.WaitGroup
	start := make(chan struct{})
	ids := make([]int64, len(keys))
	errs := make([]error, len(keys))
	for i, key := range keys {
		wg.Go(func() { <-start; f, err := observe(key, nil); ids[i], errs[i] = f.PhotoID, err })
	}
	close(start)
	wg.Wait()
	if errs[0] != nil || errs[1] != nil || ids[0] != ids[1] {
		t.Fatalf("concurrent arrivals: %v %v", ids, errs)
	}
}

func shaTest(t *testing.T, ctx context.Context, open ingest.OpenOriginal, key host.FileKey) [32]byte {
	t.Helper()
	f, err := open(key)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	stat, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	hash, err := ingest.ContentHash(ctx, f, stat.Size())
	if err != nil {
		t.Fatal(err)
	}
	return hash
}

func TestFilesStaleAndScope(t *testing.T) {
	ctx, pool, files, _, _, _ := setupFiles(t)
	o := host.Observation{Key: host.FileKey{Root: "incoming", RelPath: "a/b.arw"}, Size: 2, MTime: time.Now(), QuickKey: [32]byte{1}}
	first, err := files.ObserveFile(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	o.MTime = o.MTime.Add(time.Second)
	o.QuickKey = [32]byte{2}
	o.Metadata = api.PhotoMetadata{CameraModel: "test camera", CapturedLocal: "2026-01-01 10:00:00", Orientation: "portrait", Width: 96, Height: 128}
	second, err := files.ObserveFile(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := files.RecordContentHash(ctx, first.File, [32]byte{3}); err == nil {
		t.Fatal("stale hash succeeded")
	}
	if err := files.MarkMissing(ctx, first.File); err == nil {
		t.Fatal("stale missing succeeded")
	}
	for _, tc := range []struct {
		path      string
		recursive bool
		count     int
	}{{"", false, 0}, {"", true, 1}, {"a", false, 1}, {"ab", true, 0}} {
		records, err := files.ObservedFiles(ctx, api.FolderRef{Root: "incoming", Path: tc.path, Recursive: tc.recursive})
		if err != nil || len(records) != tc.count {
			t.Fatalf("scope %+v: %v %v", tc, records, err)
		}
	}
	local, err := files.LocalFiles(ctx, second.File.PhotoID)
	if err != nil || len(local) != 1 || local[0] != second.File {
		t.Fatalf("local: %v %v", local, err)
	}
	var orientation int
	if err := pool.QueryRow(ctx, "SELECT orientation FROM photos WHERE id=$1", second.File.PhotoID).Scan(&orientation); err != nil || orientation != 2 {
		t.Fatalf("orientation=%d %v", orientation, err)
	}
	if err := files.MarkMissing(ctx, second.File); err != nil {
		t.Fatal(err)
	}
	records, err := files.ObservedFiles(ctx, api.FolderRef{Root: "incoming", Path: "a"})
	if err != nil || len(records) != 0 {
		t.Fatalf("missing file in reconciliation: %v %v", records, err)
	}
	_, err = pool.Exec(ctx, `WITH remote AS (INSERT INTO computers(name,kind) VALUES ('fixture-desktop','desktop') RETURNING id),
 root AS (INSERT INTO library_roots(computer_id,name,path) SELECT id,'remote','/example' FROM remote RETURNING id)
 INSERT INTO photo_files(photo_id,root_id,rel_path,file_name,size,mtime) SELECT $1,id,'b.arw','b.arw',2,now() FROM root`, second.File.PhotoID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = files.LocalFiles(ctx, second.File.PhotoID)
	var unavailable api.Error
	if !errors.As(err, &unavailable) || unavailable.Code != api.Unavailable || unavailable.Details != "fixture-desktop" {
		t.Fatalf("remote availability: %v %#v", err, unavailable.Details)
	}
}

// Mutations CAT-09 (MarkMissing deletes photo_files row instead of marking available=false)
// and CAT-10 (HasOtherAvailableOriginal omits f.available check).
func TestMarkMissingPreservesOfflineRowAndHasOtherAvailableOriginal(t *testing.T) {
	ctx, pool, files, _, _, _ := setupFiles(t)
	stamp := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	hash := [32]byte{9, 8, 7}
	firstObs := host.Observation{
		Key:         host.FileKey{Root: "incoming", RelPath: "offline-copy.arw"},
		Size:        64,
		MTime:       stamp,
		QuickKey:    [32]byte{1, 2, 3},
		ContentHash: &hash,
	}
	first, err := files.ObserveFile(ctx, firstObs)
	if err != nil {
		t.Fatal(err)
	}

	if err := files.MarkMissing(ctx, first.File); err != nil {
		t.Fatal(err)
	}

	// CAT-09: row must remain in photo_files with available = false.
	var rowCount int
	var available bool
	if err := pool.QueryRow(ctx, `SELECT count(*), coalesce(bool_or(available), false) FROM photo_files WHERE id=$1`, first.File.ID).Scan(&rowCount, &available); err != nil {
		t.Fatal(err)
	}
	if rowCount != 1 || available {
		t.Fatalf("after MarkMissing: count=%d available=%v, want count=1 available=false", rowCount, available)
	}

	// CAT-10: observing a second copy while the first copy is offline must report HasOtherAvailableOriginal == false.
	secondObs := firstObs
	secondObs.Key = host.FileKey{Root: "incoming", RelPath: "reupload-copy.arw"}
	second, err := files.ObserveFile(ctx, secondObs)
	if err != nil {
		t.Fatal(err)
	}
	if second.File.PhotoID != first.File.PhotoID {
		t.Fatalf("second photo_id=%d, want %d", second.File.PhotoID, first.File.PhotoID)
	}
	hasOther, err := files.HasOtherAvailableOriginal(ctx, second.File.PhotoID, second.File.Key)
	if err != nil {
		t.Fatal(err)
	}
	if hasOther {
		t.Fatal("HasOtherAvailableOriginal = true when only other copy is offline, want false")
	}
}
