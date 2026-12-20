package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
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

type thumbnailFixture struct {
	library *Library
	files   *catalog.Files
	root    *os.Root
	dir     string
}

func newThumbnailFixture(t *testing.T) thumbnailFixture {
	t.Helper()
	pool, err := pgxpool.New(t.Context(), testdb.Open(t))
	thumbnailMust(t, err)
	t.Cleanup(pool.Close)
	thumbnailMust(t, catalog.Migrate(t.Context(), pool))
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	thumbnailMust(t, err)
	t.Cleanup(func() { _ = root.Close() })
	files, err := catalog.NewServerFiles(t.Context(), pool)
	thumbnailMust(t, err)
	thumbnailMust(t, files.SyncRoots(t.Context(), []catalog.RootConfig{{Name: "photos", Path: dir, UploadTarget: true}}))
	library := NewLibrary(pool, map[string]string{"photos": dir}, "", t.TempDir(), nil, func(key host.FileKey) (*os.File, error) { return root.Open(key.RelPath) }, nil)
	return thumbnailFixture{library: library, files: files, root: root, dir: dir}
}

func thumbnailMust(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (f thumbnailFixture) observe(t *testing.T, name string, hash *[32]byte) host.File {
	t.Helper()
	key := host.FileKey{Root: "photos", RelPath: name}
	file, err := f.root.Open(name)
	thumbnailMust(t, err)
	defer func() { _ = file.Close() }()
	st, err := file.Stat()
	thumbnailMust(t, err)
	quick, err := ingest.QuickKey(file, st.Size())
	thumbnailMust(t, err)
	result, err := f.files.ObserveFile(t.Context(), host.Observation{Key: key, Size: st.Size(), MTime: st.ModTime(), QuickKey: quick, ContentHash: hash})
	thumbnailMust(t, err)
	if result.File.PhotoID == 0 {
		t.Fatalf("not cataloged: %+v", result)
	}
	return result.File
}

type countedThumbnailOriginal struct {
	*os.File
	bytesRead *atomic.Int64
}

func (file countedThumbnailOriginal) ReadAt(dst []byte, offset int64) (int, error) {
	n, err := file.File.ReadAt(dst, offset)
	file.bytesRead.Add(int64(n))
	return n, err
}

func TestGetThumbnailPublicARWReadBudget(t *testing.T) {
	f := newThumbnailFixture(t)
	uncompressed, err := os.Open("../../tests/fixtures/files/ilce-7cm2-uncompressed.arw")
	thumbnailMust(t, err)
	defer func() { _ = uncompressed.Close() }()
	lossless, err := os.Open("../../tests/fixtures/files/ilce-7cm2-lossless-l.arw")
	thumbnailMust(t, err)
	defer func() { _ = lossless.Close() }()
	for _, tc := range []struct {
		name string
		file *os.File
	}{
		{"uncompressed.arw", uncompressed}, {"lossless.arw", lossless},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dst, err := os.Create(filepath.Join(f.dir, tc.name))
			thumbnailMust(t, err)
			digest := sha256.New()
			size, err := io.Copy(io.MultiWriter(dst, digest), tc.file)
			closeErr := dst.Close()
			thumbnailMust(t, errors.Join(err, closeErr))
			hash := [32]byte(digest.Sum(nil))
			version := f.observe(t, tc.name, &hash)
			originals.Guard(t, f.root.FS())
			var bytesRead, opens atomic.Int64
			f.library.openThumbnailOriginal = func(key host.FileKey) (thumbnailOriginal, error) {
				opens.Add(1)
				file, err := f.root.Open(key.RelPath)
				if err != nil {
					return nil, err
				}
				return countedThumbnailOriginal{File: file, bytesRead: &bytesRead}, nil
			}
			req := api.GetThumbnailRequest{PhotoID: version.PhotoID}
			fetch := func(label string) api.GetThumbnailResult {
				t.Helper()
				beforeBytes, beforeOpens := bytesRead.Load(), opens.Load()
				start := time.Now()
				got, err := f.library.GetThumbnail(t.Context(), req)
				elapsed := time.Since(start)
				thumbnailMust(t, err)
				t.Logf("%s: %v; %d original bytes; %d opens; original size %d bytes", label, elapsed, bytesRead.Load()-beforeBytes, opens.Load()-beforeOpens, size)
				return got
			}
			miss := fetch("miss")
			missBytes := bytesRead.Load()
			if opens.Load() != 1 || missBytes <= 0 || missBytes > size/20 {
				t.Fatalf("miss read %d of %d bytes in %d opens", missBytes, size, opens.Load())
			}
			// A hash-key cache hit must work even when every decoder slot is occupied.
			for range cap(f.library.thumbnailSlots) {
				f.library.thumbnailSlots <- struct{}{}
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			start := time.Now()
			hit, err := f.library.GetThumbnail(ctx, req)
			elapsed := time.Since(start)
			cancel()
			for range cap(f.library.thumbnailSlots) {
				<-f.library.thumbnailSlots
			}
			thumbnailMust(t, err)
			t.Logf("hit: %v; %d original bytes; %d opens", elapsed, bytesRead.Load()-missBytes, opens.Load()-1)
			if opens.Load() != 1 || bytesRead.Load() != missBytes || !bytes.Equal(hit.Data, miss.Data) {
				t.Fatal("recorded hash cache hit touched the original or returned different data")
			}
			if tc.name == "uncompressed.arw" {
				cache := filepath.Join(f.library.cacheDir, "thumbnails-v2", "content-"+hex.EncodeToString(hash[:])+".cache")
				for _, damage := range []string{"truncated", "corrupt"} {
					digest := sha256.Sum256(miss.Data)
					payload := append(bytes.Clone(miss.Data), digest[:]...)
					if damage == "truncated" {
						payload = payload[:len(payload)/2]
					} else {
						payload[len(miss.Data)/2] ^= 1
					}
					thumbnailMust(t, os.WriteFile(cache, payload, 0600))
					startOpens := opens.Load()
					repaired := fetch(damage + " cache")
					if opens.Load() != startOpens+1 || !bytes.Equal(repaired.Data, miss.Data) {
						t.Fatalf("%s cache entry was not rendered again", damage)
					}
				}
			}
		})
	}
}

func TestGetThumbnailAfterOriginalRewrite(t *testing.T) {
	f := newThumbnailFixture(t)
	const name = "rewrite.arw"
	path := filepath.Join(f.dir, name)
	raw, err := fixtures.SyntheticARW(13, fixtures.ValidARW)
	thumbnailMust(t, err)
	thumbnailMust(t, os.WriteFile(path, raw, 0600))
	oldHash := sha256.Sum256(raw)
	old := f.observe(t, name, &oldHash)
	preview := func(photoID int64) []byte {
		t.Helper()
		defer originals.Protect(t, f.root.FS())()
		result, err := f.library.GetThumbnail(t.Context(), api.GetThumbnailRequest{PhotoID: photoID})
		thumbnailMust(t, err)
		return result.Data
	}
	before := preview(old.PhotoID)
	changed, err := fixtures.SyntheticARW(14, fixtures.ValidARW)
	thumbnailMust(t, err)
	thumbnailMust(t, os.WriteFile(path, changed, 0600))
	later := old.MTime.Add(time.Second)
	thumbnailMust(t, os.Chtimes(path, later, later))
	// Before the watcher publishes the new identity, a cache hit still serves
	// the old photo, but a cache miss must reject the changed file stats.
	if after := preview(old.PhotoID); !bytes.Equal(before, after) {
		t.Fatal("old hash returned the rewritten image")
	}
	cachedDir := f.library.cacheDir
	f.library.cacheDir = t.TempDir()
	_, err = f.library.GetThumbnail(t.Context(), api.GetThumbnailRequest{PhotoID: old.PhotoID})
	f.library.cacheDir = cachedDir
	var missing api.Error
	if !errors.As(err, &missing) || missing.Code != api.NotFound {
		t.Fatalf("changed original filled the old uncached key: %v", err)
	}
	newHash := sha256.Sum256(changed)
	current := f.observe(t, name, &newHash)
	if old.PhotoID == current.PhotoID {
		t.Fatal("rewrite reused the old identity")
	}
	if after := preview(current.PhotoID); bytes.Equal(before, after) {
		t.Fatal("new photo was served the old thumbnail")
	}
	if after := preview(old.PhotoID); !bytes.Equal(before, after) {
		t.Fatal("old cached photo was overwritten by the new thumbnail")
	}
}

func TestGetThumbnailOneCancellationDoesNotInterruptAnotherWaiter(t *testing.T) {
	f := newThumbnailFixture(t)
	const name = "shared.arw"
	raw, err := fixtures.SyntheticARW(1, fixtures.ValidARW)
	thumbnailMust(t, err)
	thumbnailMust(t, os.WriteFile(filepath.Join(f.dir, name), raw, 0600))
	hash := sha256.Sum256(raw)
	file := f.observe(t, name, &hash)
	originals.Guard(t, f.root.FS())
	started, release := make(chan struct{}), make(chan struct{})
	var opens atomic.Int64
	f.library.openThumbnailOriginal = func(key host.FileKey) (thumbnailOriginal, error) {
		if opens.Add(1) == 1 {
			close(started)
			<-release
		}
		return f.root.Open(key.RelPath)
	}
	unblock := func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}
	defer unblock()
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	first, cancel := context.WithCancel(ctx)
	defer cancel()
	req := api.GetThumbnailRequest{PhotoID: file.PhotoID}
	firstDone, secondDone := make(chan error, 1), make(chan error, 1)
	go func() { _, err := f.library.GetThumbnail(first, req); firstDone <- err }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("first render did not start")
	}
	go func() { _, err := f.library.GetThumbnail(ctx, req); secondDone <- err }()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		f.library.thumbnailMu.Lock()
		flight := f.library.thumbnailFlights["content-"+hex.EncodeToString(hash[:])]
		joined := flight != nil && flight.waiters == 2
		f.library.thumbnailMu.Unlock()
		if joined {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("second request did not join render")
		case <-ticker.C:
		}
	}
	cancel()
	select {
	case err := <-firstDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("first request: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("canceled request did not return promptly")
	}
	unblock()
	select {
	case err := <-secondDone:
		thumbnailMust(t, err)
	case <-ctx.Done():
		t.Fatal("remaining request did not finish")
	}
	if opens.Load() != 1 {
		t.Fatalf("render opened original %d times", opens.Load())
	}
}

type changingStatOriginal struct {
	*os.File
	calls int
}

type shiftedFileInfo struct {
	os.FileInfo
	sizeDelta int64
	timeDelta time.Duration
}

func (s shiftedFileInfo) Size() int64        { return s.FileInfo.Size() + s.sizeDelta }
func (s shiftedFileInfo) ModTime() time.Time { return s.FileInfo.ModTime().Add(s.timeDelta) }

func (c *changingStatOriginal) Stat() (os.FileInfo, error) {
	st, err := c.File.Stat()
	if err != nil {
		return nil, err
	}
	c.calls++
	if c.calls >= 2 {
		return shiftedFileInfo{FileInfo: st, timeDelta: time.Second}, nil
	}
	return st, nil
}

// Mutation APP-14: skip post-read stat verification that original did not change during preview extraction.
func TestThumbnailFromOriginalRejectsPostReadChange(t *testing.T) {
	raw, err := fixtures.SyntheticARW(19, fixtures.ValidARW)
	thumbnailMust(t, err)
	dir := t.TempDir()
	thumbnailMust(t, os.WriteFile(filepath.Join(dir, "shot.arw"), raw, 0600))
	root, err := os.OpenRoot(dir)
	thumbnailMust(t, err)
	t.Cleanup(func() { _ = root.Close() })
	f, err := root.Open("shot.arw")
	thumbnailMust(t, err)
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	thumbnailMust(t, err)

	wrapped := &changingStatOriginal{File: f}
	source := thumbnailVersion{Size: st.Size(), MTime: st.ModTime().Truncate(time.Microsecond)}
	_, err = thumbnailFromOriginal(wrapped, source)
	if !errors.Is(err, ingest.ErrOriginalChanged) {
		t.Fatalf("thumbnailFromOriginal err = %v, want ErrOriginalChanged", err)
	}
}
