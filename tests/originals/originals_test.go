package originals

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSnapshotDetectsChangedOriginal(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "original.arw")
	if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	before, err := Capture(os.DirFS(root))
	if err != nil {
		t.Fatal(err)
	}
	rewriteOriginalPreservingStat(t, path)
	if err := before.Check(); err == nil {
		t.Fatal("changed original passed")
	}
}

func TestSnapshotDetectsListAndTimestampChanges(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(string) error
		want   string
	}{
		{"rename", func(path string) error { return os.Rename(path, path+".moved") }, "removed or renamed"},
		{"delete", os.Remove, "removed or renamed"},
		{"mtime", func(path string) error { return os.Chtimes(path, time.Unix(1, 0), time.Unix(1, 0)) }, "original changed"},
		{"undeclared addition", func(path string) error { return os.WriteFile(path+".extra", nil, 0600) }, "undeclared original"},
		{"declared addition", func(path string) error { return os.WriteFile(path+".allowed", nil, 0600) }, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "original.arw")
			if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			before, err := Capture(os.DirFS(root))
			if err != nil {
				t.Fatal(err)
			}
			before.AllowAddition("original.arw.allowed")
			if err := test.change(path); err != nil {
				t.Fatal(err)
			}
			err = before.Check()
			if test.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("check = %v, want %q", err, test.want)
			}
		})
	}
}

func rewriteOriginalPreservingStat(t *testing.T, path string) {
	t.Helper()
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("after!"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("rewrite did not preserve size and exact mtime")
	}
}

type recordingTB struct {
	testing.TB
	cleanup func()
	errors  []string
}

func (t *recordingTB) Cleanup(fn func()) { t.cleanup = fn }
func (t *recordingTB) Error(args ...any) { t.errors = append(t.errors, fmt.Sprint(args...)) }

func TestGuardReportsChangedOriginalAtCleanup(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "original.arw")
	if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	recorder := &recordingTB{TB: t}
	Guard(recorder, os.DirFS(root))
	rewriteOriginalPreservingStat(t, path)
	if len(recorder.errors) != 0 || recorder.cleanup == nil {
		t.Fatal("guard did not defer its check")
	}
	recorder.cleanup()
	if len(recorder.errors) != 1 || !strings.Contains(recorder.errors[0], "original changed: original.arw") {
		t.Fatalf("cleanup reports: %v", recorder.errors)
	}
}

func TestGuardProtectsCompletedAddition(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "new.arw")
	recorder := &recordingTB{TB: t}
	guard := Guard(recorder, os.DirFS(root), "new.arw")
	if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := guard.RecordAdditions("new.arw"); err != nil {
		t.Fatal(err)
	}
	if err := guard.Check(); err != nil {
		t.Fatal(err)
	}
	rewriteOriginalPreservingStat(t, path)
	recorder.cleanup()
	if len(recorder.errors) != 1 || !strings.Contains(recorder.errors[0], "original changed: new.arw") {
		t.Fatalf("cleanup reports: %v", recorder.errors)
	}
}
