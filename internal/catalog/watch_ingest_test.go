package catalog_test

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/catalog"
	"github.com/sinkerine/yeuta/internal/host"
	"github.com/sinkerine/yeuta/internal/ingest"
	"github.com/sinkerine/yeuta/tests/fixtures"
	"github.com/sinkerine/yeuta/tests/originals"
	"github.com/sinkerine/yeuta/tests/testdb"
)

type watchProfiles struct{}

func (watchProfiles) Match(_, _, _ string) (string, string) { return "sony", "" }
func (watchProfiles) AcceptsRawExtension(_, _ string) bool  { return true }

type watchQueue struct {
	active map[string]json.RawMessage
}

func (q *watchQueue) EnqueueOnce(_ context.Context, kind string, _ int, input json.RawMessage) (int64, bool, error) {
	key := kind + " " + string(input)
	if _, ok := q.active[key]; ok {
		return 1, false, nil
	}
	q.active[key] = input
	return 1, true, nil
}

type watchFixture struct {
	libraryFS fs.FS
	originals *originals.Snapshot
	t         *testing.T
	pool      *pgxpool.Pool
	files     *catalog.Files
	root      string
	now       time.Time
	q         *watchQueue
	watcher   *ingest.Watcher
	folders   []api.FolderRef
}

func setupWatch(t *testing.T, paths ...string) *watchFixture {
	t.Helper()
	base := t.TempDir()
	f := &watchFixture{t: t, root: filepath.Join(base, "root"), now: time.Unix(1740000000, 0), q: &watchQueue{active: make(map[string]json.RawMessage)}}
	if err := os.Mkdir(f.root, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(filepath.Join(base, "root"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	f.libraryFS = root.FS()
	f.originals, err = originals.Capture(f.libraryFS)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := f.originals.Check(); err != nil {
			t.Error(err)
		}
	})
	f.pool, err = pgxpool.New(t.Context(), testdb.Open(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.pool.Close)
	if err := catalog.Migrate(t.Context(), f.pool); err != nil {
		t.Fatal(err)
	}
	f.files, err = catalog.NewServerFiles(t.Context(), f.pool)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.files.SyncRoots(t.Context(), []catalog.RootConfig{{Name: "photos", Path: f.root, UploadTarget: true}}); err != nil {
		t.Fatal(err)
	}
	for _, p := range paths {
		if err := os.MkdirAll(filepath.Join(f.root, p), 0700); err != nil {
			t.Fatal(err)
		}
		f.exec(`INSERT INTO watched_folders(root_id,rel_path,enabled) SELECT id,$1,true FROM library_roots ON CONFLICT DO NOTHING`, p)
		f.folders = append(f.folders, api.FolderRef{Root: "photos", Path: p, Recursive: true})
	}
	f.watcher = f.newWatcher()
	return f
}
func (f *watchFixture) newWatcher() *ingest.Watcher {
	f.t.Helper()
	w, err := ingest.NewWatcher(f.files, f.q, watchProfiles{}, ingest.WatchConfig{Roots: map[string]string{"photos": f.root}, Settle: time.Second, Rescan: time.Minute, Now: func() time.Time { return f.now }})
	if err != nil {
		f.t.Fatal(err)
	}
	return w
}
func (f *watchFixture) exec(sql string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.t.Context(), sql, args...); err != nil {
		f.t.Fatal(err)
	}
}
func (f *watchFixture) checkOriginals() {
	f.t.Helper()
	if err := f.originals.Check(); err != nil {
		f.t.Fatal(err)
	}
}

// Rebaseline only across deliberate, external changes made by the test.
func (f *watchFixture) externalChange(change func() error) {
	f.t.Helper()
	f.checkOriginals()
	if err := change(); err != nil {
		f.t.Fatal(err)
	}
	after, err := originals.Capture(f.libraryFS)
	if err != nil {
		f.t.Fatal(err)
	}
	f.originals = after
}

func (f *watchFixture) scan() {
	f.t.Helper()
	if _, err := os.ReadDir(f.root); err == nil {
		defer f.checkOriginals()
	}
	if err := f.watcher.Scan(f.t.Context()); err != nil {
		f.t.Fatal(err)
	}
}
func (f *watchFixture) settle() { f.t.Helper(); f.scan(); f.now = f.now.Add(time.Second); f.scan() }
func (f *watchFixture) write(name string, seed uint64, variant fixtures.ARWVariant) {
	f.t.Helper()
	data, err := fixtures.SyntheticARW(seed, variant)
	if err != nil {
		f.t.Fatal(err)
	}
	f.originals.AllowAddition(name)
	if err := os.WriteFile(filepath.Join(f.root, name), data, 0600); err != nil {
		f.t.Fatal(err)
	}
	if err := f.originals.RecordAdditions(name); err != nil {
		f.t.Fatal(err)
	}
	f.checkOriginals()
}
func (f *watchFixture) checkProblem(folder int, name string, code api.FolderProblemCode) {
	f.t.Helper()
	for _, p := range f.watcher.Problems(f.folders[folder]) {
		if p.Path == name && p.Code == code && p.Reason != "" {
			return
		}
	}
	f.t.Fatalf("missing problem %s %s: %#v", name, code, f.watcher.Problems(f.folders[folder]))
}
func (f *watchFixture) checkClear(folder int) {
	f.t.Helper()
	if p := f.watcher.Problems(f.folders[folder]); len(p) != 0 {
		f.t.Fatalf("problems: %+v", p)
	}
}
func (f *watchFixture) countPhotos(want int) {
	f.t.Helper()
	var got int
	if err := f.pool.QueryRow(f.t.Context(), `SELECT count(*) FROM photos`).Scan(&got); err != nil || got != want {
		f.t.Fatalf("photos=%d want %d: %v", got, want, err)
	}
}
func (f *watchFixture) observed(folder int) []host.File {
	f.t.Helper()
	files, err := f.files.ObservedFiles(f.t.Context(), f.folders[folder])
	if err != nil {
		f.t.Fatal(err)
	}
	return files
}
func (f *watchFixture) only(folder int, path string) host.File {
	f.t.Helper()
	files := f.observed(folder)
	if len(files) != 1 || files[0].Key.RelPath != path {
		f.t.Fatalf("files: %+v, want only %s", files, path)
	}
	return files[0]
}
func (f *watchFixture) rename(from, to string) {
	f.t.Helper()
	f.externalChange(func() error { return os.Rename(filepath.Join(f.root, from), filepath.Join(f.root, to)) })
}
func (f *watchFixture) hashJobs(want int) {
	defer f.checkOriginals()
	f.t.Helper()
	got := 0
	for key, input := range f.q.active {
		if strings.HasPrefix(key, ingest.HashJob+" ") {
			got++
			if err := f.watcher.HandleJob(f.t.Context(), ingest.HashJob, input); err != nil {
				f.t.Fatal(err)
			}
			delete(f.q.active, key)
		}
	}
	if got != want {
		f.t.Fatalf("hash jobs=%d want %d", got, want)
	}
}

func TestWatcherMovesAndRelinks(t *testing.T) {
	for _, tc := range []struct {
		name, dest           string
		hashed, missingFirst bool
	}{
		{"hashed-arrival-first", "a/new.arw", true, false}, {"hashed-missing-first", "b/new.arw", true, true},
		{"unhashed-within", "a/new.arw", false, false}, {"unhashed-between", "b/new.arw", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setupWatch(t, "a", "b")
			f.write("a/old.arw", 1, fixtures.ValidARW)
			f.settle()
			old := f.only(0, "a/old.arw")
			f.exec(`UPDATE photos SET rating=4 WHERE id=$1`, old.PhotoID)
			f.exec(`INSERT INTO tags(name) VALUES ('keep');`)
			f.exec(`INSERT INTO photo_tags(photo_id,tag_id) SELECT $1,id FROM tags WHERE name='keep'`, old.PhotoID)
			if tc.hashed {
				f.hashJobs(1)
			}
			if tc.missingFirst {
				hold := filepath.Join(t.TempDir(), "hold.arw")
				f.externalChange(func() error { return os.Rename(filepath.Join(f.root, "a/old.arw"), hold) })
				f.settle()
				if files := f.observed(0); len(files) != 0 {
					t.Fatalf("not missing: %+v", files)
				}
				f.externalChange(func() error { return os.Rename(hold, filepath.Join(f.root, tc.dest)) })
			} else {
				f.rename("a/old.arw", tc.dest)
			}
			f.settle()
			f.now = f.now.Add(time.Second)
			f.scan() // The old path gets its own disappearance grace period.
			index := 0
			if strings.HasPrefix(tc.dest, "b/") {
				index = 1
			}
			moved := f.only(index, tc.dest)
			if index == 1 && len(f.observed(0)) != 0 {
				t.Fatal("old path is still available")
			}
			if moved.PhotoID != old.PhotoID {
				t.Fatalf("changed identity: %d -> %d", old.PhotoID, moved.PhotoID)
			}
			f.countPhotos(1)
			var rating, tags int
			if err := f.pool.QueryRow(t.Context(), `SELECT rating,(SELECT count(*) FROM photo_tags WHERE photo_id=photos.id) FROM photos WHERE id=$1`, old.PhotoID).Scan(&rating, &tags); err != nil || rating != 4 || tags != 1 {
				t.Fatalf("rating=%d tags=%d err=%v", rating, tags, err)
			}
		})
	}
}

func TestWatcherHashRecoveryAndRewrite(t *testing.T) {
	f := setupWatch(t, ".")
	f.write("original.arw", 11, fixtures.ValidARW)
	f.settle()
	old := f.only(0, "original.arw")
	if old.HasContentHash {
		t.Fatal("publication waited for full hash")
	}
	f.watcher = f.newWatcher()
	f.settle()
	f.hashJobs(1)
	if !f.only(0, "original.arw").HasContentHash {
		t.Fatal("hash not recorded")
	}
	original := filepath.Join(f.root, "original.arw")
	before, err := os.Stat(original)
	if err != nil {
		t.Fatal(err)
	}
	data, err := fixtures.SyntheticARW(11, fixtures.ValidARW)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)-2] ^= 1 // Change one RAW sample without changing the file size.
	f.externalChange(func() error {
		if err := os.WriteFile(original, data, 0600); err != nil {
			return err
		}
		modified := before.ModTime().Add(time.Second)
		return os.Chtimes(original, modified, modified)
	})
	f.settle()
	replacement := f.only(0, "original.arw")
	if replacement.PhotoID == old.PhotoID || replacement.HasContentHash {
		t.Fatalf("rewrite not reidentified: %+v", replacement)
	}
	stale, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.watcher.HandleJob(t.Context(), ingest.HashJob, stale); err != nil {
		t.Fatal(err)
	}
	if f.only(0, "original.arw").HasContentHash {
		t.Fatal("stale job recorded a hash against the rewritten original")
	}
	f.hashJobs(1)
	f.countPhotos(2)
	// Simulate a crash before an unrecorded hash job was durably handed off.
	f.exec(`UPDATE photos SET content_hash=NULL WHERE id=$1`, replacement.PhotoID)
	f.watcher = f.newWatcher()
	f.settle()
	f.hashJobs(1)
}

func TestWatcherIdentityPendingAfterRestart(t *testing.T) {
	f := setupWatch(t, "a", "b")
	f.write("a/original.arw", 12, fixtures.ValidARW)
	f.settle()
	f.only(0, "a/original.arw")
	f.watcher = f.newWatcher()
	hold := filepath.Join(t.TempDir(), "original.arw")
	f.externalChange(func() error { return os.Rename(filepath.Join(f.root, "a/original.arw"), hold) })
	f.write("b/moved.arw", 12, fixtures.ValidARW)
	f.settle()
	f.checkProblem(1, "moved.arw", api.FolderProblemIdentityPending)
	f.countPhotos(1)
	f.externalChange(func() error { return os.Rename(hold, filepath.Join(f.root, "a/original.arw")) })
	f.settle()
	f.checkClear(0)
	f.checkClear(1)
	f.countPhotos(1)
}

func TestWatcherHardLink(t *testing.T) {
	f := setupWatch(t, ".")
	f.write("old.arw", 1, fixtures.ValidARW)
	f.settle()
	f.originals.AllowAddition("linked.arw")
	if err := os.Link(filepath.Join(f.root, "old.arw"), filepath.Join(f.root, "linked.arw")); err != nil {
		t.Fatal(err)
	}
	if err := f.originals.RecordAdditions("linked.arw"); err != nil {
		t.Fatal(err)
	}
	f.settle()
	f.countPhotos(1)
	files := f.observed(0)
	if len(files) != 2 || files[0].PhotoID != files[1].PhotoID {
		t.Fatalf("hard link should match via ordinary comparison: %+v", files)
	}
}

func TestWatcherUnmountAndMissedEvents(t *testing.T) {
	f := setupWatch(t, ".")
	f.write("original.arw", 1, fixtures.ValidARW)
	f.settle()
	f.hashJobs(1)
	old := f.only(0, "original.arw")
	away := filepath.Join(t.TempDir(), "away")
	if err := os.Rename(f.root, away); err != nil {
		t.Fatal(err)
	}
	f.settle()
	f.checkProblem(0, ".", api.FolderProblemUnreadable)
	if got := f.observed(0); len(got) != 0 {
		t.Fatalf("unmounted original still available: %+v", got)
	}
	if err := os.Rename(away, f.root); err != nil {
		t.Fatal(err)
	}
	f.settle()
	f.checkClear(0)
	if got := f.only(0, "original.arw"); got.PhotoID != old.PhotoID {
		t.Fatalf("relinked as new photo: %+v", got)
	}
	// No Run or fsnotify: periodic scan jobs must still discover nested files.
	if err := os.MkdirAll(filepath.Join(f.root, "new", "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	f.write("new/nested/missed.arw", 2, fixtures.ValidARW)
	f.scan()
	f.now = f.now.Add(time.Second)
	if err := f.watcher.HandleJob(t.Context(), ingest.ScanJob, json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	f.checkOriginals()
	f.countPhotos(2)
	if err := os.Chmod(f.root, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(f.root, 0700) })
	f.settle()
	f.checkProblem(0, ".", api.FolderProblemUnreadable)
	if _, err := os.ReadDir(f.root); !os.IsPermission(err) {
		t.Fatalf("expected unreadable root: %v", err)
	}
	if got := f.observed(0); len(got) != 2 {
		t.Fatalf("unreadable root marked unseen files missing: %+v", got)
	}
}
