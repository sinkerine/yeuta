package originals

import (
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
	if err := os.WriteFile(path, []byte("after!"), 0600); err != nil {
		t.Fatal(err)
	}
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
