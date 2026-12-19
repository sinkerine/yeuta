// Package originals checks that integration tests leave original files intact.
package originals

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"testing"
	"time"
)

type fingerprint struct {
	digest   [sha256.Size]byte
	size     int64
	modified time.Time
}

type Snapshot struct {
	root      fs.FS
	files     map[string]fingerprint
	additions map[string]bool
}

// Guard captures root and registers a cleanup check. Paths in additions are
// relative files the test intentionally creates, not exemptions for existing files.
func Guard(t testing.TB, root fs.FS, additions ...string) *Snapshot {
	t.Helper()
	before, err := Capture(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range additions {
		before.AllowAddition(path)
	}
	t.Cleanup(func() {
		if err := before.Check(); err != nil {
			t.Error(err)
		}
	})
	return before
}

// Protect is a scoped guard for a test that intentionally changes the library
// between operations. Defer the returned check within the protected scope.
func Protect(t testing.TB, root fs.FS) func() {
	t.Helper()
	before, err := Capture(root)
	if err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := before.Check(); err != nil {
			t.Error(err)
		}
	}
}

func Capture(root fs.FS) (*Snapshot, error) {
	files, err := inventory(root, nil)
	if err != nil {
		return nil, err
	}
	return &Snapshot{root: root, files: files, additions: make(map[string]bool)}, nil
}

// AllowAddition declares an expected new file by slash-separated relative path.
func (s *Snapshot) AllowAddition(path string) {
	if _, exists := s.files[path]; !exists {
		s.additions[path] = true
	}
}

func (s *Snapshot) Check() error {
	after, err := inventory(s.root, s.additions)
	if err != nil {
		return err
	}
	var changed []error
	for name, old := range s.files {
		current, exists := after[name]
		if !exists {
			changed = append(changed, fmt.Errorf("original removed or renamed: %s", name))
			continue
		}
		if current.size != old.size || current.digest != old.digest || !current.modified.Equal(old.modified) {
			changed = append(changed, fmt.Errorf("original changed: %s", name))
		}
	}
	for name := range after {
		if _, exists := s.files[name]; !exists && !s.additions[name] {
			changed = append(changed, fmt.Errorf("undeclared original: %s", name))
		}
	}
	return errors.Join(changed...)
}

func inventory(root fs.FS, additions map[string]bool) (map[string]fingerprint, error) {
	result := make(map[string]fingerprint)
	err := fs.WalkDir(root, ".", func(path string, ent fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !ent.Type().IsRegular() {
			return nil
		}
		stat, err := ent.Info()
		if err != nil {
			return err
		}
		name := path
		if additions[name] {
			return nil
		}
		file, err := root.Open(path)
		if err != nil {
			return err
		}
		h := sha256.New()
		_, readErr := io.Copy(h, file)
		if err := errors.Join(readErr, file.Close()); err != nil {
			return err
		}
		result[name] = fingerprint{digest: [sha256.Size]byte(h.Sum(nil)), size: stat.Size(), modified: stat.ModTime()}
		return nil
	})
	return result, err
}
