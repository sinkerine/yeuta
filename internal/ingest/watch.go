package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/host"
)

const (
	ScanJob = "ingest_scan"
	HashJob = "ingest_hash"
)

// WatchQueue deduplicates equal work while it is queued or running, including after restart.
type WatchQueue interface {
	EnqueueOnce(ctx context.Context, jobType string, priority int, input json.RawMessage) (id int64, created bool, err error)
}

type WatchConfig struct {
	Roots          map[string]string
	Settle, Rescan time.Duration
	Now            func() time.Time
	OpenOriginal   OpenOriginal // defaults to a confined open under Roots
}

type Watcher struct {
	catalog  host.Catalog
	queue    WatchQueue
	profiles ProfileMatcher
	config   WatchConfig

	scanMu           sync.Mutex
	notify           *fsnotify.Watcher // attached by Run; used only under scanMu for subscription changes
	samples          map[host.FileKey]watchSample
	missing          map[host.FileKey]time.Time
	settleAt         atomic.Int64
	eventScanReadyAt atomic.Int64

	problemsMu sync.RWMutex
	problems   map[api.FolderRef][]api.FolderProblem
}

type watchSample struct {
	info        fs.FileInfo
	since       time.Time
	version     host.File
	quick       [32]byte
	unsupported string
}

type folderScan struct {
	folder   api.FolderRef
	files    map[host.FileKey]fs.FileInfo
	failed   []string
	problems []api.FolderProblem
	reason   string
}

func NewWatcher(catalog host.Catalog, queue WatchQueue, profiles ProfileMatcher, config WatchConfig) (*Watcher, error) {
	if catalog == nil || queue == nil || profiles == nil || config.Settle <= 0 || config.Rescan <= 0 {
		return nil, errors.New("watcher requires a catalog, queue, profiles, and positive settle and rescan intervals")
	}
	roots := make(map[string]string, len(config.Roots))
	for name, dir := range config.Roots {
		if name == "" || !filepath.IsAbs(dir) {
			return nil, errors.New("watch roots require a name and an absolute directory")
		}
		roots[name] = filepath.Clean(dir)
	}
	config.Roots = roots
	if config.Now == nil {
		config.Now = time.Now
	}
	return &Watcher{catalog: catalog, queue: queue, profiles: profiles, config: config, samples: make(map[host.FileKey]watchSample), missing: make(map[host.FileKey]time.Time)}, nil
}

// Problems returns a snapshot of the last scan's live folder problems.
func (w *Watcher) Problems(folder api.FolderRef) []api.FolderProblem {
	w.problemsMu.RLock()
	defer w.problemsMu.RUnlock()
	return slices.Clone(w.problems[watchFolder(folder)])
}

func watchFolder(folder api.FolderRef) api.FolderRef {
	if folder.Path == "" {
		folder.Path = "."
	}
	folder.Recursive = true // Registered watches include new descendants.
	return folder
}

// Run listens for directory changes until ctx is cancelled. A worker must
// dispatch the scan and hash jobs submitted to WatchQueue to HandleJob.
func (w *Watcher) Run(ctx context.Context) error {
	notify, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	defer func() { _ = notify.Close() }()
	w.scanMu.Lock()
	if w.notify != nil {
		w.scanMu.Unlock()
		return errors.New("watcher is already running")
	}
	w.notify = notify
	w.scanMu.Unlock()
	defer func() { w.scanMu.Lock(); w.notify = nil; w.scanMu.Unlock() }()
	rescans := time.NewTicker(w.config.Rescan)
	defer rescans.Stop()
	return w.runEvents(ctx, notify.Events, notify.Errors, rescans.C)
}

func (w *Watcher) runEvents(ctx context.Context, events <-chan fsnotify.Event, notifyErrors <-chan error, rescans <-chan time.Time) error {
	// Coalesce bursts; a busy source must not postpone its scan indefinitely.
	dispatch := time.NewTicker(min(100*time.Millisecond, w.config.Settle))
	defer dispatch.Stop()
	return w.dispatchScans(ctx, events, notifyErrors, rescans, dispatch.C)
}

func (w *Watcher) dispatchScans(ctx context.Context, events <-chan fsnotify.Event, notifyErrors <-chan error, rescans, dispatch <-chan time.Time) error {
	created, err := w.enqueueScan(ctx)
	if ctx.Err() != nil {
		return nil
	}
	request := err != nil || !created
	urgent := false
	var backoff time.Duration
	var retryAt time.Time
	for {
		select {
		case <-ctx.Done():
			return nil
		case e, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			if e.Has(fsnotify.Chmod) || e.Has(fsnotify.Create) || e.Has(fsnotify.Write) || e.Has(fsnotify.Remove) || e.Has(fsnotify.Rename) {
				request = true
			}
		case _, ok := <-notifyErrors:
			if !ok {
				notifyErrors = nil
				continue
			}
			// Overflow means individual paths are not reliable; rebuild from disk.
			urgent = true
		case _, ok := <-rescans:
			if !ok {
				rescans = nil
				continue
			}
			urgent = true
		case now := <-dispatch:
			due := w.settleAt.Load()
			if due != 0 && now.UnixNano() >= due && w.settleAt.CompareAndSwap(due, 0) {
				request = true
			}
			if now.Before(retryAt) || !urgent && (!request || now.UnixNano() < w.eventScanReadyAt.Load()) {
				continue
			}
			created, err := w.enqueueScan(ctx)
			if ctx.Err() != nil {
				return nil
			}
			if err != nil {
				backoff = min(4*time.Second, max(250*time.Millisecond, 2*backoff))
				retryAt = now.Add(backoff)
				continue // Keep requests pending through catalog outages.
			}
			backoff = 0
			retryAt = time.Time{}
			// A running scan may already have walked the changed directory. Retry
			// after it finishes instead of losing the event behind deduplication.
			if created {
				request, urgent = false, false
			}
		}
	}
}

func (w *Watcher) enqueueScan(ctx context.Context) (bool, error) {
	_, created, err := w.queue.EnqueueOnce(ctx, ScanJob, 0, json.RawMessage(`{}`))
	return created, err
}

// HandleJob runs one watcher job claimed by the host worker. Vanished or
// superseded versions are successful no-ops, not retryable hashing failures.
func (w *Watcher) HandleJob(ctx context.Context, kind string, input json.RawMessage) error {
	switch kind {
	case ScanJob:
		// The persisted empty object requests all configured watches, not a
		// request-side FolderRef. Keep it distinct from a named root's path.
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(input, &fields); err != nil {
			return fmt.Errorf("decode ingest scan job: %w", err)
		}
		if fields != nil && len(fields) == 0 {
			return w.Scan(ctx)
		}
		var folder api.FolderRef
		if err := json.Unmarshal(input, &folder); err != nil {
			return fmt.Errorf("decode ingest scan job: %w", err)
		}
		if _, ok := w.config.Roots[folder.Root]; !ok || !validWatchPath(folder.Path) {
			return errors.New("invalid ingest scan folder")
		}
		for {
			pending := false
			if err := w.scan(ctx, &folder, &pending); err != nil || !pending {
				return err
			}
			timer := time.NewTimer(w.config.Settle)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
	case HashJob:
		var version host.File
		if err := json.Unmarshal(input, &version); err != nil {
			return fmt.Errorf("decode ingest hash job: %w", err)
		}
		if version.ID <= 0 || version.PhotoID <= 0 || version.MTime.IsZero() || version.Size < 0 {
			return errors.New("invalid ingest hash version")
		}
		hash, err := hashCandidate(ctx, w.OpenOriginal, version)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrOriginalChanged) {
			return nil
		}
		if err != nil {
			return err
		}
		_, err = w.catalog.RecordContentHash(ctx, version, hash)
		if isConflict(err) {
			return nil
		}
		return err
	default:
		return fmt.Errorf("unknown ingest job %q", kind)
	}
}

// OpenOriginal opens a library original within its configured root.
func (w *Watcher) OpenOriginal(key host.FileKey) (*os.File, error) {
	if w.config.OpenOriginal != nil {
		return w.config.OpenOriginal(key)
	}
	dir, ok := w.config.Roots[key.Root]
	if !ok {
		return nil, fs.ErrNotExist
	}
	if key.RelPath == "." || !validWatchPath(key.RelPath) {
		return nil, fs.ErrInvalid
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return root.Open(key.RelPath)
}

func validWatchPath(name string) bool {
	return fs.ValidPath(name) && !strings.ContainsAny(name, "\\\x00")
}

// Scan examines arrivals across all registered watches before reconciling
// removals. It serializes scans, but never waits for ordinary full hash jobs.
func (w *Watcher) Scan(ctx context.Context) error { return w.scan(ctx, nil, nil) }

func (w *Watcher) scan(ctx context.Context, extra *api.FolderRef, pending *bool) error {
	w.scanMu.Lock()
	defer w.scanMu.Unlock()
	started := w.config.Now()
	defer func() {
		ended := w.config.Now()
		w.eventScanReadyAt.Store(ended.Add(max(w.config.Settle, ended.Sub(started))).UnixNano())
	}()
	watches, err := w.catalog.WatchedFolders(ctx)
	if err != nil {
		return err
	}
	now := w.config.Now()
	dirs := make(map[string]bool)
	observed := make(map[host.FileKey]host.File)
	disk := make(map[host.FileKey]fs.FileInfo)
	var keys []host.FileKey
	var scans []*folderScan
	for _, watch := range watches {
		explicit := extra != nil && watchFolder(watch.Folder) == watchFolder(*extra)
		if !watch.Enabled && !explicit {
			continue
		}
		folder := watchFolder(watch.Folder)
		files, err := w.catalog.ObservedFiles(ctx, folder)
		if err != nil {
			return err
		}
		for _, file := range files {
			observed[file.Key] = file
		}
		scanDirs := dirs
		if !watch.Enabled {
			scanDirs = nil
		}
		scan := w.walk(ctx, folder, scanDirs)
		scans = append(scans, scan)
		for key, info := range scan.files {
			if _, seen := disk[key]; !seen {
				keys = append(keys, key)
			}
			disk[key] = info
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	w.removeUnusedWatches(dirs)
	slices.SortFunc(keys, func(a, b host.FileKey) int {
		if c := strings.Compare(a.Root, b.Root); c != 0 {
			return c
		}
		return strings.Compare(a.RelPath, b.RelPath)
	})
	moveSources := make(map[[32]byte][]watchSample)
	for key, version := range observed {
		prior := w.samples[key]
		if disk[key] == nil && !version.HasContentHash && prior.info != nil && prior.version.ID == version.ID && prior.version.PhotoID == version.PhotoID && sameVersion(prior.info, version) {
			moveSources[prior.quick] = append(moveSources[prior.quick], prior)
		}
	}
	var settling bool
	explicitNeedsScan := false
	insideExplicit := func(key host.FileKey) bool {
		return extra != nil && key.Root == extra.Root && withinWatch(extra.Path, key.RelPath)
	}
	problems := make(map[host.FileKey]api.FolderProblem)
	var scanErrors []error
	for _, key := range keys {
		if err := ctx.Err(); err != nil {
			return err
		}
		info := disk[key]
		prior := w.samples[key]
		version := observed[key]
		// ObservedFiles returns available versions only. A persisted hash
		// makes same-size, same-mtime originals safe to skip after restart.
		if version.HasContentHash && sameVersion(info, version) && (prior.info == nil || sameSample(prior.info, info)) {
			w.samples[key] = watchSample{info: info, version: version, unsupported: prior.unsupported}
			if prior.unsupported != "" {
				problems[key] = problem(api.FolderProblemUnsupported, prior.unsupported)
			}
			continue
		}
		if prior.info == nil || !sameSample(prior.info, info) {
			prior = watchSample{info: info, since: now}
		}
		if now.Sub(prior.since) < w.config.Settle {
			settling = true
			explicitNeedsScan = explicitNeedsScan || insideExplicit(key)
			problems[key] = problem(api.FolderProblemIncomplete, "waiting for size and modification time to settle")
			w.samples[key] = prior
			continue
		}
		// Only reuse an observation we verified at this inode and version in this process.
		if prior.version.ID == 0 || prior.version.ID != version.ID || prior.version.PhotoID != version.PhotoID || !sameVersion(info, version) {
			version, err = w.observe(ctx, key, info, moveSources, &prior)
			if err != nil {
				problems[key] = watchProblem(err)
				if errors.Is(err, ErrOriginalChanged) || errors.Is(err, fs.ErrNotExist) {
					settling = true
					explicitNeedsScan = explicitNeedsScan || insideExplicit(key)
				}
				w.samples[key] = prior
				continue
			}
		}
		if prior.unsupported != "" {
			problems[key] = problem(api.FolderProblemUnsupported, prior.unsupported)
		}
		prior.version = version
		w.samples[key] = prior
		if !version.HasContentHash {
			version.MTime = version.MTime.UTC().Truncate(time.Microsecond)
			input, err := json.Marshal(version)
			if err == nil {
				_, _, err = w.queue.EnqueueOnce(ctx, HashJob, 0, input)
			}
			if err != nil {
				scanErrors = append(scanErrors, fmt.Errorf("enqueue hash for %s: %w", key.RelPath, err))
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// A newly discovered arrival may be the same inode at a new path. Start
	// timing a disappearance only after current arrivals have had time to settle.
	nextMissing := make(map[host.FileKey]time.Time)
	needsScan := settling
	for key, version := range observed {
		if disk[key] != nil || !confirmedAbsent(scans, key) {
			continue
		}
		since, tracked := w.missing[key]
		if !tracked {
			since = now
		}
		if settling || now.Sub(since) < w.config.Settle {
			if !settling || tracked {
				nextMissing[key] = since
			}
			needsScan = true
			explicitNeedsScan = explicitNeedsScan || insideExplicit(key)
			continue
		}
		if err := w.catalog.MarkMissing(ctx, version); err != nil && !isConflict(err) {
			scanErrors = append(scanErrors, err)
		}
	}
	for key := range w.samples {
		if disk[key] == nil {
			if _, pending := nextMissing[key]; !pending && (observed[key].ID == 0 || (!settling && confirmedAbsent(scans, key))) {
				delete(w.samples, key)
			}
		}
	}
	w.missing = nextMissing
	if pending != nil {
		*pending = explicitNeedsScan
	}
	if needsScan {
		w.settleAt.Store(w.config.Now().Add(w.config.Settle).UnixNano())
	} else {
		w.settleAt.Store(0)
	}
	live := make(map[api.FolderRef][]api.FolderProblem, len(scans))
	for _, scan := range scans {
		for key := range scan.files {
			if p, ok := problems[key]; ok {
				p.Path = relativeWatchPath(scan.folder.Path, key.RelPath)
				scan.problems = append(scan.problems, p)
			}
		}
		slices.SortFunc(scan.problems, func(a, b api.FolderProblem) int { return strings.Compare(a.Path, b.Path) })
		live[scan.folder] = scan.problems
		if err := w.catalog.RecordScan(ctx, scan.folder, w.config.Now(), scan.reason); err != nil {
			scanErrors = append(scanErrors, err)
		}
	}
	w.problemsMu.Lock()
	w.problems = live
	w.problemsMu.Unlock()
	return errors.Join(scanErrors...)
}

func sameSample(a, b fs.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}
func sameVersion(info fs.FileInfo, file host.File) bool {
	return file.ID != 0 && info.Size() == file.Size && info.ModTime().Truncate(time.Microsecond).Equal(file.MTime.Truncate(time.Microsecond))
}

func (w *Watcher) observe(ctx context.Context, key host.FileKey, info fs.FileInfo, sources map[[32]byte][]watchSample, sample *watchSample) (host.File, error) {
	file, err := w.OpenOriginal(key)
	if err != nil {
		return host.File{}, err
	}
	defer func() { _ = file.Close() }()
	current, err := file.Stat()
	if err != nil {
		return host.File{}, err
	}
	if !sameSample(info, current) {
		return host.File{}, ErrOriginalChanged
	}
	// Only structurally valid arrivals may resolve a previously unhashed photo.
	inspected, err := InspectARW(file, info.Size())
	if err != nil {
		return host.File{}, err
	}
	quick, err := QuickKey(file, info.Size())
	if err != nil {
		return host.File{}, err
	}
	if err := w.resolveMove(ctx, key, file, info, sources[quick]); err != nil {
		return host.File{}, err
	}
	profiles, release := AcquireProfiles(w.profiles)
	defer release()
	observation := describeARW(profiles, inspected, host.Observation{Key: key, Size: info.Size(), MTime: info.ModTime(), QuickKey: quick})
	version, err := identifyQuick(ctx, w.catalog, w.OpenOriginal, file, info, observation)
	if err == nil {
		sample.quick = quick
		if observation.DevelopStatus == "unsupported_raw" {
			sample.unsupported = observation.Error
		}
	}
	return version, err
}

func (w *Watcher) resolveMove(ctx context.Context, key host.FileKey, file *os.File, info fs.FileInfo, sources []watchSample) error {
	for _, source := range sources {
		if source.version.Key == key || !sameSample(source.info, info) {
			continue
		}
		if old, err := w.OpenOriginal(source.version.Key); err == nil {
			_ = old.Close()
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			continue
		}
		hash, err := ContentHash(ctx, file, info.Size())
		if err != nil {
			return err
		}
		if err := checkOriginal(w.OpenOriginal, key, info); err != nil {
			return err
		}
		if old, err := w.OpenOriginal(source.version.Key); err == nil {
			_ = old.Close()
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			continue
		}
		_, err = w.catalog.RecordContentHash(ctx, source.version, hash)
		if err != nil && !isConflict(err) {
			return err
		}
		break
	}
	return nil
}

func isConflict(err error) bool { var e api.Error; return errors.As(err, &e) && e.Code == api.Conflict }

func problem(code api.FolderProblemCode, reason string) api.FolderProblem {
	return api.FolderProblem{Code: code, Reason: reason}
}
func watchProblem(err error) api.FolderProblem {
	switch {
	case errors.Is(err, ErrIdentityPending):
		return problem(api.FolderProblemIdentityPending, "identity cannot be verified until a matching original is available")
	case errors.Is(err, ErrOriginalChanged) || errors.Is(err, fs.ErrNotExist):
		return problem(api.FolderProblemIncomplete, "original changed during scan")
	case errors.Is(err, errIncompleteTIFF) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
		return problem(api.FolderProblemIncomplete, err.Error())
	case errors.Is(err, errInvalidTIFF):
		return problem(api.FolderProblemCorrupt, err.Error())
	default:
		return problem(api.FolderProblemUnreadable, "could not read or catalog the original")
	}
}

func relativeWatchPath(folder, name string) string {
	if folder == name {
		return "."
	}
	if folder == "." {
		return name
	}
	return strings.TrimPrefix(name, folder+"/")
}
func withinWatch(folder, name string) bool {
	return folder == "." || name == folder || strings.HasPrefix(name, folder+"/")
}

func confirmedAbsent(scans []*folderScan, key host.FileKey) bool {
	for _, scan := range scans {
		if scan.folder.Root != key.Root || !withinWatch(scan.folder.Path, key.RelPath) {
			continue
		}
		if !slices.ContainsFunc(scan.failed, func(failed string) bool { return withinWatch(failed, key.RelPath) }) {
			return true
		}
	}
	return false
}

func (w *Watcher) walk(ctx context.Context, folder api.FolderRef, dirs map[string]bool) *folderScan {
	scan := &folderScan{folder: folder, files: make(map[host.FileKey]fs.FileInfo)}
	fail := func(name, reason string, preserve bool) {
		rel := relativeWatchPath(folder.Path, name)
		if scan.reason == "" {
			scan.reason = rel + ": " + reason
		}
		scan.problems = append(scan.problems, api.FolderProblem{Path: rel, Code: api.FolderProblemUnreadable, Reason: reason})
		if preserve {
			scan.failed = append(scan.failed, name)
		}
	}
	dir, ok := w.config.Roots[folder.Root]
	if !ok || !validWatchPath(folder.Path) {
		fail(folder.Path, "watch root or folder is not configured", true)
		return scan
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		fail(folder.Path, "watch root is unavailable", !errors.Is(err, fs.ErrNotExist))
		return scan
	}
	defer func() { _ = root.Close() }()
	err = fs.WalkDir(root.FS(), folder.Path, func(name string, entry fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			fail(name, "could not read watched path", !errors.Is(err, fs.ErrNotExist))
			return nil
		}
		if entry.IsDir() {
			if w.notify != nil && dirs != nil {
				absolute := filepath.Join(dir, filepath.FromSlash(name))
				if !dirs[absolute] {
					if err := w.notify.Add(absolute); err != nil {
						fail(name, "could not subscribe to directory changes", false)
					} else {
						dirs[absolute] = true
					}
				}
			}
			return nil
		}
		if name == folder.Path {
			fail(name, "watch path is not a directory", false)
			return nil
		}
		if !strings.EqualFold(path.Ext(name), ".arw") || !entry.Type().IsRegular() || !validWatchPath(name) {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			fail(name, "could not stat original", !errors.Is(err, fs.ErrNotExist))
			return nil
		}
		scan.files[host.FileKey{Root: folder.Root, RelPath: name}] = info
		return nil
	})
	if err != nil {
		fail(folder.Path, "could not walk watch folder", true)
	}
	return scan
}

func (w *Watcher) removeUnusedWatches(used map[string]bool) {
	if w.notify == nil {
		return
	}
	for _, dir := range w.notify.WatchList() {
		if !used[dir] {
			_ = w.notify.Remove(dir)
		}
	}
}
