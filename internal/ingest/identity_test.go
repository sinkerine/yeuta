package ingest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sinkerine/yeuta/internal/host"
	"github.com/sinkerine/yeuta/tests/fixtures"
)

func TestQuickKeyAndContentHash(t *testing.T) {
	const sample = 1 << 20
	data := make([]byte, 2*sample+16)
	data[0], data[len(data)-1] = 1, 2
	input := binary.BigEndian.AppendUint64(nil, uint64(len(data)))
	input = append(input, data[:sample]...)
	input = append(input, data[len(data)-sample:]...)
	key, err := QuickKey(bytes.NewReader(data), int64(len(data)))
	if err != nil || key != sha256.Sum256(input) {
		t.Fatalf("quick key: %x, %v", key, err)
	}
	hash, err := ContentHash(context.Background(), bytes.NewReader(data), int64(len(data)))
	if err != nil || hash != sha256.Sum256(data) {
		t.Fatalf("content hash: %x, %v", hash, err)
	}
	data[sample+1]++
	changed, err := QuickKey(bytes.NewReader(data), int64(len(data)))
	if err != nil || changed != key {
		t.Fatalf("middle-only change should collide: %x, %v", changed, err)
	}
	hash2, err := ContentHash(context.Background(), bytes.NewReader(data), int64(len(data)))
	if err != nil || hash2 == hash {
		t.Fatalf("middle-only change should alter full hash: %x, %v", hash2, err)
	}
}

type stubCatalog struct {
	host.Catalog
	observeCalls int
}

func (s *stubCatalog) ObserveFile(context.Context, host.Observation) (host.ObserveResult, error) {
	s.observeCalls++
	return host.ObserveResult{}, nil
}

type stubMatcher struct{}

func (stubMatcher) Match(string, string, string) (string, string) { return "cam", "lens" }
func (stubMatcher) AcceptsRawExtension(string, string) bool       { return true }

// Mutation ING-02: skip size/mtime change guard between observation and IngestARW.
func TestIngestARWRejectsChangedSizeOrMTime(t *testing.T) {
	raw, err := fixtures.SyntheticARW(7, fixtures.ValidARW)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "shot.arw"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	open := func(key host.FileKey) (*os.File, error) { return root.Open(key.RelPath) }

	for _, tc := range []struct {
		name      string
		sizeDelta int64
		timeDelta time.Duration
	}{
		{name: "size_changed", sizeDelta: -1},
		{name: "mtime_changed", timeDelta: -time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := root.Open("shot.arw")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = f.Close() }()
			stat, err := f.Stat()
			if err != nil {
				t.Fatal(err)
			}
			cat := &stubCatalog{}
			obs := host.Observation{
				Key:   host.FileKey{Root: "photos", RelPath: "shot.arw"},
				Size:  stat.Size() + tc.sizeDelta,
				MTime: stat.ModTime().Add(tc.timeDelta),
			}
			_, _, err = IngestARW(t.Context(), cat, open, stubMatcher{}, f, obs)
			if !errors.Is(err, ErrOriginalChanged) {
				t.Fatalf("IngestARW(%s) err = %v, want ErrOriginalChanged", tc.name, err)
			}
			if cat.observeCalls != 0 {
				t.Fatalf("ObserveFile called %d times, want 0", cat.observeCalls)
			}
		})
	}
}

// Mutation ING-04: skip checkOriginal before publishing via catalog.ObserveFile.
func TestIdentifyRejectsReplacementBeforeObserve(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "shot.arw")
	if err := os.WriteFile(path, []byte("initial-bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	opens := 0
	open := func(key host.FileKey) (*os.File, error) {
		opens++
		if opens == 2 {
			// Mutate the file right when checkOriginal re-opens it before ObserveFile.
			if err := os.WriteFile(path, []byte("replaced-bytes-longer"), 0600); err != nil {
				return nil, err
			}
		}
		return root.Open(key.RelPath)
	}
	cat := &stubCatalog{}
	_, err = Identify(t.Context(), cat, open, host.Observation{
		Key: host.FileKey{Root: "photos", RelPath: "shot.arw"},
	})
	if !errors.Is(err, ErrOriginalChanged) {
		t.Fatalf("Identify err = %v, want ErrOriginalChanged", err)
	}
	if cat.observeCalls != 0 {
		t.Fatalf("ObserveFile called %d times, want 0", cat.observeCalls)
	}
}
