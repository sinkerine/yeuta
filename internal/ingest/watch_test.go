package ingest

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/host"
	"github.com/sinkerine/yeuta/internal/host/hosttest"
	"github.com/sinkerine/yeuta/tests/fixtures"
)

type watchProfiles struct{ reject bool }

func (watchProfiles) Match(_, _, _ string) (string, string)  { return "sony", "" }
func (p watchProfiles) AcceptsRawExtension(_, _ string) bool { return !p.reject }

type notifyQueue chan string

func (q notifyQueue) EnqueueOnce(_ context.Context, kind string, _ int, _ json.RawMessage) (int64, bool, error) {
	q <- kind
	return 1, true, nil
}

type watchFixture struct {
	t         *testing.T
	dir       string
	now       time.Time
	catalog   *hosttest.Fake
	watcher   *Watcher
	folder    api.FolderRef
	files     map[host.FileKey]host.File
	lastError string
	jobs      notifyQueue
}

func newWatchFixture(t *testing.T) *watchFixture {
	t.Helper()
	f := &watchFixture{t: t, dir: t.TempDir(), now: time.Unix(1750000000, 0), folder: api.FolderRef{Root: "photos", Path: "."}, files: make(map[host.FileKey]host.File), jobs: make(notifyQueue, 16)}
	f.catalog = &hosttest.Fake{
		WatchedFoldersFunc: func(context.Context) ([]host.WatchedFolder, error) {
			return []host.WatchedFolder{{Folder: f.folder, Enabled: true}}, nil
		},
		RecordScanFunc: func(_ context.Context, _ api.FolderRef, _ time.Time, reason string) error {
			f.lastError = reason
			return nil
		},
		ObservedFilesFunc: func(context.Context, api.FolderRef) ([]host.File, error) {
			var files []host.File
			for _, file := range f.files {
				files = append(files, file)
			}
			return files, nil
		},
		ObserveFileFunc: func(_ context.Context, o host.Observation) (host.ObserveResult, error) {
			id := int64(len(f.files) + 1)
			file := host.File{ID: id, PhotoID: id, Key: o.Key, Size: o.Size, MTime: o.MTime, HasContentHash: true}
			f.files[o.Key] = file
			return host.ObserveResult{File: file}, nil
		},
		MarkMissingFunc: func(_ context.Context, file host.File) error { delete(f.files, file.Key); return nil },
	}
	var err error
	f.watcher, err = NewWatcher(f.catalog, f.jobs, watchProfiles{}, WatchConfig{Roots: map[string]string{"photos": f.dir}, Settle: time.Second, Rescan: time.Minute, Now: func() time.Time { return f.now }})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *watchFixture) write(name string, seed uint64, variant fixtures.ARWVariant) {
	f.t.Helper()
	data, err := fixtures.SyntheticARW(seed, variant)
	if err != nil {
		f.t.Fatal(err)
	}
	f.writeBytes(name, data)
}
func (f *watchFixture) writeBytes(name string, data []byte) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name), data, 0600); err != nil {
		f.t.Fatal(err)
	}
}
func (f *watchFixture) scan() {
	f.t.Helper()
	if err := f.watcher.Scan(f.t.Context()); err != nil {
		f.t.Fatal(err)
	}
}
func (f *watchFixture) settle() {
	f.t.Helper()
	f.scan()
	f.now = f.now.Add(time.Second)
	f.scan()
}
func (f *watchFixture) checkProblem(name string, code api.FolderProblemCode) {
	f.t.Helper()
	problems := f.watcher.Problems(f.folder)
	for _, p := range problems {
		if p.Path == name && p.Code == code && p.Reason != "" {
			return
		}
	}
	f.t.Fatalf("missing problem %s %s: %+v", name, code, problems)
}
func (f *watchFixture) countFiles(want int) {
	f.t.Helper()
	if len(f.files) != want {
		f.t.Fatalf("published %d files, want %d: %+v", len(f.files), want, f.files)
	}
}

func TestWatcherSettlingAndProblems(t *testing.T) {
	f := newWatchFixture(t)
	f.write("paused.ARW", 1, fixtures.TruncatedARW)
	f.write("interrupted.arw", 2, fixtures.TruncatedARW)
	f.write("empty-tail.arw", 3, fixtures.EmptyTailARW)
	data, err := fixtures.SyntheticARW(4, fixtures.ValidARW)
	if err != nil {
		t.Fatal(err)
	}
	// Give the fixture a preview but no RAW IFD by replacing its SubIFD tag.
	root := binary.LittleEndian.Uint32(data[4:8])
	entries := binary.LittleEndian.Uint16(data[root:])
	for i := range uint32(entries) {
		entry := data[root+2+i*12:]
		if binary.LittleEndian.Uint16(entry) == 330 {
			binary.LittleEndian.PutUint16(entry, 65000)
			break
		}
	}
	f.writeBytes("missing-raw.arw", data)
	f.write("bad.arw", 5, fixtures.CorruptARW)
	f.write("valid.arw", 6, fixtures.ValidARW)
	f.write("ignored.jpg", 7, fixtures.ValidARW)
	f.write(".yeuta-stage.tmp", 8, fixtures.ValidARW)
	f.scan()
	f.countFiles(0)
	f.checkProblem("valid.arw", api.FolderProblemIncomplete)
	f.now = f.now.Add(time.Second)
	f.scan()
	f.countFiles(1)
	for _, name := range []string{"paused.ARW", "interrupted.arw", "empty-tail.arw", "missing-raw.arw"} {
		f.checkProblem(name, api.FolderProblemIncomplete)
	}
	f.checkProblem("bad.arw", api.FolderProblemCorrupt)
	f.write("paused.ARW", 1, fixtures.ValidARW)
	f.scan()
	f.countFiles(1)
	f.now = f.now.Add(time.Second)
	f.scan()
	f.countFiles(2)
	if p := f.watcher.Problems(f.folder); len(p) != 4 {
		t.Fatalf("unexpected remaining problems: %+v", p)
	}
}

func TestWatcherPartialWalk(t *testing.T) {
	f := newWatchFixture(t)
	f.write("removed.arw", 1, fixtures.ValidARW)
	sub := filepath.Join(f.dir, "sub")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	f.write("sub/unreadable.arw", 2, fixtures.ValidARW)
	f.settle()
	f.countFiles(2)
	if err := os.Chmod(sub, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(sub, 0700) })
	if _, err := os.ReadDir(sub); !os.IsPermission(err) {
		t.Fatal("test needs an unprivileged user")
	}
	if err := os.Remove(filepath.Join(f.dir, "removed.arw")); err != nil {
		t.Fatal(err)
	}
	f.settle()
	f.countFiles(1)
	f.checkProblem("sub", api.FolderProblemUnreadable)
	if _, ok := f.files[host.FileKey{Root: "photos", RelPath: "sub/unreadable.arw"}]; !ok || f.lastError == "" {
		t.Fatalf("partial walk did not preserve unreachable file and record scan error: %+v, %q", f.files, f.lastError)
	}
	if err := os.Chmod(sub, 0700); err != nil {
		t.Fatal(err)
	}
	f.settle()
	if p := f.watcher.Problems(f.folder); len(p) != 0 || f.lastError != "" {
		t.Fatalf("walk error did not clear: %+v, %q", p, f.lastError)
	}
}

func TestWatcherUnsupportedProblem(t *testing.T) {
	f := newWatchFixture(t)
	f.watcher.profiles = watchProfiles{reject: true}
	f.write("unsupported.arw", 1, fixtures.ValidARW)
	f.settle()
	f.countFiles(1)
	f.checkProblem("unsupported.arw", api.FolderProblemUnsupported)
	f.scan()
	f.checkProblem("unsupported.arw", api.FolderProblemUnsupported)
}

func TestWatcherNewDirectoryNotifications(t *testing.T) {
	f := newWatchFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- f.watcher.Run(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	runScan := func() {
		t.Helper()
		expectScan(t, f.jobs)
		if err := f.watcher.HandleJob(ctx, ScanJob, json.RawMessage(`{}`)); err != nil {
			t.Fatal(err)
		}
	}
	runScan()
	if err := os.Mkdir(filepath.Join(f.dir, "new"), 0700); err != nil {
		t.Fatal(err)
	}
	f.write("new/pre-watch.arw", 1, fixtures.ValidARW)
	runScan()
	f.checkProblem("new/pre-watch.arw", api.FolderProblemIncomplete)
	f.write("new/post-watch.arw", 2, fixtures.ValidARW)
	runScan()
	f.checkProblem("new/post-watch.arw", api.FolderProblemIncomplete)
}

func TestWatcherOverflowAndRescanEnqueue(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	q := make(notifyQueue, 4)
	w := &Watcher{queue: q, config: WatchConfig{Settle: time.Millisecond}}
	events := make(chan fsnotify.Event)
	notifyErrors := make(chan error, 1)
	rescans := make(chan time.Time, 1)
	done := make(chan error, 1)
	go func() { done <- w.runEvents(ctx, events, notifyErrors, rescans) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	expectScan(t, q)
	notifyErrors <- fsnotify.ErrEventOverflow
	expectScan(t, q)
	rescans <- time.Now()
	expectScan(t, q)
}

func expectScan(t *testing.T, q notifyQueue) {
	t.Helper()
	select {
	case kind := <-q:
		if kind != ScanJob {
			t.Fatalf("unexpected job %q", kind)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("expected queued scan")
	}
}

func TestFreshWatcherDoesNotOpenUnchangedHashedOriginal(t *testing.T) {
	f := newWatchFixture(t)
	f.write("existing.arw", 42, fixtures.ValidARW)
	info, err := os.Stat(filepath.Join(f.dir, "existing.arw"))
	if err != nil {
		t.Fatal(err)
	}
	key := host.FileKey{Root: "photos", RelPath: "existing.arw"}
	f.files[key] = host.File{ID: 1, PhotoID: 1, Key: key, Size: info.Size(), MTime: info.ModTime(), HasContentHash: true}
	f.watcher.config.OpenOriginal = func(host.FileKey) (*os.File, error) { t.Fatal("opened an unchanged hashed original"); return nil, nil }
	for range 2 {
		if err := f.watcher.Scan(t.Context()); err != nil {
			t.Fatal(err)
		}
		f.now = f.now.Add(f.watcher.config.Settle)
	}
	if got := f.watcher.Problems(f.folder); len(got) != 0 {
		t.Fatalf("unchanged original yielded problems: %v", got)
	}
}

func TestWatchEventScanCooldown(t *testing.T) {
	f := newWatchFixture(t)
	f.catalog.WatchedFoldersFunc = func(context.Context) ([]host.WatchedFolder, error) {
		f.now = f.now.Add(3 * time.Second)
		return nil, nil
	}
	if err := f.watcher.Scan(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := f.watcher.eventScanReadyAt.Load(); got != f.now.Add(3*time.Second).UnixNano() {
		t.Fatalf("next event scan time = %d; want end + scan duration", got)
	}
}

func TestWatcherKeepsPendingEventAcrossCooldown(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	q := make(notifyQueue, 4)
	w := &Watcher{queue: q}
	events := make(chan fsnotify.Event)
	ticks := make(chan time.Time)
	overflow := make(chan error)
	periodic := make(chan time.Time)
	done := make(chan error, 1)
	go func() { done <- w.dispatchScans(ctx, events, overflow, periodic, ticks) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	expectScan(t, q)
	now := time.Now()
	coolUntil := now.Add(3 * time.Second)
	w.eventScanReadyAt.Store(coolUntil.UnixNano())
	events <- fsnotify.Event{Op: fsnotify.Write}
	ticks <- now
	// An unbuffered send guarantees the dispatcher has processed the prior tick.
	ticks <- now
	select {
	case <-q:
		t.Fatal("event triggered scan during cooldown")
	default:
	}
	ticks <- coolUntil
	expectScan(t, q)
	for _, request := range []func(){
		func() { overflow <- fsnotify.ErrEventOverflow },
		func() { periodic <- now },
	} {
		request()
		ticks <- now
		expectScan(t, q)
	}
}
