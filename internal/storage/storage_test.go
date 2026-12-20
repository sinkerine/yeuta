package storage

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestRootConfinement(t *testing.T) {
	base := t.TempDir()
	library := filepath.Join(base, "library")
	if err := os.Mkdir(library, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, base, "outside.raw", "untouched")
	writeFile(t, library, "inside.raw", "original")
	symlink(t, "inside.raw", filepath.Join(library, "inside-link"))
	symlink(t, "../outside.raw", filepath.Join(library, "outside-link"))
	symlink(t, "..", filepath.Join(library, "outside-dir"))
	root := openRoot(t, library)

	for _, name := range []string{"inside.raw", "inside-link"} {
		f, err := root.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(f)
		if closeErr := f.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		if err != nil || string(content) != "original" {
			t.Fatalf("Open(%q) = %q, %v", name, content, err)
		}
	}
	for _, name := range []string{"../outside.raw", filepath.Join(base, "outside.raw"), "outside-link", "outside-dir/outside.raw"} {
		t.Run(name, func(t *testing.T) {
			if f, err := root.Open(name); err == nil {
				_ = f.Close()
				t.Fatal("opened an outside path")
			}
			if _, err := root.Stat(name); err == nil {
				t.Fatal("stat followed an outside path")
			}
			if _, err := fs.ReadFile(root.FS(), name); err == nil {
				t.Fatal("FS read an outside path")
			}
			if err := root.CreateAtomic(t.Context(), name, strings.NewReader("changed")); err == nil {
				t.Fatal("created a file at an outside path")
			}
		})
	}
	if err := root.CreateAtomic(t.Context(), "outside-dir/new.raw", strings.NewReader("new")); err == nil {
		t.Fatal("created a new file through an escaping directory symlink")
	}
	assertFile(t, base, "outside.raw", "untouched")
	assertEntries(t, base, "library", "outside.raw")
	assertEntries(t, library, "inside-link", "inside.raw", "outside-dir", "outside-link")
}

func TestCreateAtomic(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "uploads"), 0o700); err != nil {
		t.Fatal(err)
	}
	symlink(t, "uploads", filepath.Join(dir, "alias"))
	root := openRoot(t, dir)
	uploads := filepath.Join(dir, "uploads")
	var step int
	src := readFunc(func(p []byte) (int, error) {
		step++
		switch step {
		case 1:
			return copy(p, "first "), nil
		case 2:
			if _, err := os.Stat(filepath.Join(uploads, "photo.raw")); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("destination visible before publication: %v", err)
			}
			entries, err := os.ReadDir(uploads)
			if err != nil || len(entries) != 1 || entries[0].Name() == "photo.raw" {
				t.Fatalf("expected one same-directory temporary file, got %v, %v", entries, err)
			}
			assertFile(t, uploads, entries[0].Name(), "first ")
			return copy(p, "second"), io.EOF
		default:
			t.Fatal("unexpected read after EOF")
			return 0, io.EOF
		}
	})
	if err := root.CreateAtomic(t.Context(), "alias/photo.raw", src); err != nil {
		t.Fatal(err)
	}
	assertEntries(t, uploads, "photo.raw")
	assertFile(t, uploads, "photo.raw", "first second")

	err := root.CreateAtomic(t.Context(), "uploads/photo.raw", strings.NewReader("replacement"))
	if !errors.Is(err, fs.ErrExist) {
		t.Fatalf("existing original: got %v, want fs.ErrExist", err)
	}
	assertEntries(t, uploads, "photo.raw")
	assertFile(t, uploads, "photo.raw", "first second")
}

func TestCreateAtomicFailuresCleanUp(t *testing.T) {
	readFailure := errors.New("interrupted stream")
	for _, tc := range []struct {
		name    string
		readErr error
		wantErr error
		cancel  bool
	}{
		{name: "source error", readErr: readFailure, wantErr: readFailure},
		{name: "full disk", readErr: &os.PathError{Op: "write", Path: "temporary file", Err: syscall.ENOSPC}, wantErr: ErrStorageFull},
		{name: "cancelled during stream", readErr: io.EOF, wantErr: context.Canceled, cancel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			root := openRoot(t, dir)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			first := true
			src := readFunc(func(p []byte) (int, error) {
				if first {
					first = false
					return copy(p, "partial"), nil
				}
				if tc.cancel {
					cancel()
				}
				return 0, tc.readErr
			})
			err := root.CreateAtomic(ctx, "photo.raw", src)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("got %v, want %v", err, tc.wantErr)
			}
			if tc.wantErr == ErrStorageFull && !errors.Is(err, syscall.ENOSPC) {
				t.Fatalf("lost ENOSPC cause: %v", err)
			}
			assertEntries(t, dir)
		})
	}
}

func TestCreateAtomicCancelledBeforeStart(t *testing.T) {
	dir := t.TempDir()
	root := openRoot(t, dir)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	src := readFunc(func([]byte) (int, error) {
		t.Fatal("read a cancelled stream")
		return 0, io.EOF
	})
	if err := root.CreateAtomic(ctx, "photo.raw", src); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
	assertEntries(t, dir)
}

func TestCreateAtomicParentSymlinkSwap(t *testing.T) {
	base := t.TempDir()
	library := filepath.Join(base, "library")
	uploads := filepath.Join(library, "uploads")
	if err := os.MkdirAll(uploads, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, base, "photo.raw", "outside original")
	root := openRoot(t, library)
	held := filepath.Join(library, "held")
	src := readFunc(func(p []byte) (int, error) {
		if err := os.Rename(uploads, held); err != nil {
			t.Fatal(err)
		}
		symlink(t, "..", uploads)
		return copy(p, "inside upload"), io.EOF
	})
	if err := root.CreateAtomic(t.Context(), "uploads/photo.raw", src); err != nil {
		t.Fatal(err)
	}
	assertFile(t, held, "photo.raw", "inside upload")
	assertEntries(t, held, "photo.raw")
	assertFile(t, base, "photo.raw", "outside original")
	assertEntries(t, base, "library", "photo.raw")
}

type readFunc func([]byte) (int, error)

func (f readFunc) Read(p []byte) (int, error) { return f(p) }

func openRoot(t *testing.T, dir string) *Root {
	t.Helper()
	root, err := OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	})
	return root
}

func symlink(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, dir, name, contents string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertFile(t *testing.T, dir, name, want string) {
	t.Helper()
	file, err := openRoot(t, dir).Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			t.Error(err)
		}
	}()
	got, err := io.ReadAll(file)
	if err != nil || string(got) != want {
		t.Fatalf("read %q = %q, %v; want %q", name, got, err, want)
	}
}

func assertEntries(t *testing.T, dir string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if strings.Join(names, " ") != strings.Join(want, " ") {
		t.Fatalf("directory entries = %v; want %v", names, want)
	}
}

func TestCreateAtomicPermissions(t *testing.T) {
	dir := t.TempDir()
	root := openRoot(t, dir)
	if err := os.WriteFile(filepath.Join(dir, "reference.raw"), nil, 0o666); err != nil {
		t.Fatal(err)
	}
	if err := root.CreateAtomic(t.Context(), "upload.raw", strings.NewReader("upload")); err != nil {
		t.Fatal(err)
	}
	reference, err := root.Stat("reference.raw")
	if err != nil {
		t.Fatal(err)
	}
	upload, err := root.Stat("upload.raw")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := upload.Mode().Perm(), reference.Mode().Perm(); got != want {
		t.Errorf("upload permissions = %o, want %o", got, want)
	}
}

func TestCreateAtomicDirectorySyncFailure(t *testing.T) {
	dir := t.TempDir()
	root := openRoot(t, dir)
	if err := os.Mkdir(filepath.Join(dir, "uploads"), 0o700); err != nil {
		t.Fatal(err)
	}
	uploads, err := root.Stat("uploads")
	if err != nil {
		t.Fatal(err)
	}
	syncErr := errors.New("directory sync failed")
	err = root.createAtomic(t.Context(), "uploads/upload.raw", strings.NewReader("upload"), func(parent *os.File) error {
		info, err := parent.Stat()
		if err != nil {
			t.Fatal(err)
		}
		if !os.SameFile(info, uploads) {
			t.Fatalf("synced directory %s instead of uploads", info.Name())
		}
		assertFile(t, dir, "uploads/upload.raw", "upload")
		return syncErr
	})
	if !errors.Is(err, syncErr) {
		t.Fatalf("CreateAtomic error = %v, want %v", err, syncErr)
	}
	assertFile(t, dir, "uploads/upload.raw", "upload")
	assertEntries(t, filepath.Join(dir, "uploads"), "upload.raw")
}

func TestCreateAtomicValidated(t *testing.T) {
	dir := t.TempDir()
	root := openRoot(t, dir)
	if err := root.CreateAtomic(t.Context(), "photo.arw", strings.NewReader("original")); err != nil {
		t.Fatal(err)
	}
	rejected := errors.New("invalid staged file")
	for _, tc := range []struct {
		name           string
		reject, cancel bool
		wantErr        error
	}{
		{name: "invalid", reject: true, wantErr: rejected},
		{name: "cancelled after validation", cancel: true, wantErr: context.Canceled},
		{name: "collision fallback"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			validations := 0
			name, err := root.CreateAtomicValidated(ctx, "photo.arw", "other.arw", strings.NewReader("staged"), func(r io.ReaderAt, info fs.FileInfo) error {
				validations++
				data := make([]byte, 6)
				if _, err := r.ReadAt(data, 0); err != nil || string(data) != "staged" || info.Size() != 6 {
					t.Fatalf("data=%q size=%d err=%v", data, info.Size(), err)
				}
				assertFile(t, dir, "photo.arw", "original")
				if _, err := root.Stat("other.arw"); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("staging exposed final name: %v", err)
				}
				if tc.cancel {
					cancel()
				}
				if tc.reject {
					return rejected
				}
				return nil
			})
			if !errors.Is(err, tc.wantErr) || validations != 1 {
				t.Fatalf("name=%q err=%v validations=%d", name, err, validations)
			}
			if tc.wantErr != nil {
				if name != "" {
					t.Fatalf("unexpected publication %q", name)
				}
				assertEntries(t, dir, "photo.arw")
			} else {
				if name != "other.arw" {
					t.Fatalf("published %q", name)
				}
				assertFile(t, dir, name, "staged")
				assertEntries(t, dir, "other.arw", "photo.arw")
			}
		})
	}
}

func TestIsAtomicTempName(t *testing.T) {
	generated := atomicTempName()
	if !IsAtomicTempName(generated) {
		t.Fatalf("IsAtomicTempName(%q) = false, want true", generated)
	}
	for _, valid := range []string{
		".yeuta-ABCDEFGHIJKLMNOPQRSTUVWXYZ.tmp",
		".yeuta-23456723456723456723456723.tmp",
		".yeuta-ABCDEFGHIJKLMNOPQRSTUVWXYZ234567.tmp",
	} {
		if !IsAtomicTempName(valid) {
			t.Errorf("IsAtomicTempName(%q) = false, want true", valid)
		}
	}
	for _, invalid := range []string{
		".yeuta-.tmp",
		".yeuta-stage.tmp",
		".yeuta-ABCDEFGHIJKLMNOPQRSTUVWXY.tmp",  // 25 chars (too short)
		".yeuta-abcdefghijklmnopqrstuvwxyz.tmp", // lowercase
		".yeuta-0189AAAAAAAAAAAAAAAAAAAAAA.tmp", // 0, 1, 8, 9 not in RFC 4648 base32
		".yeuta-AAAA-AAAAAAAAAAAAAAAAAAAAA.tmp", // hyphen
		"yeuta-ABCDEFGHIJKLMNOPQRSTUVWXYZ.tmp",  // missing leading dot
		".yeuta-ABCDEFGHIJKLMNOPQRSTUVWXYZ.tmp.bak",
		".yeuta-ABCDEFGHIJKLMNOPQRSTUVWXYZ.arw",
		"photo.arw",
	} {
		if IsAtomicTempName(invalid) {
			t.Errorf("IsAtomicTempName(%q) = true, want false", invalid)
		}
	}
}

func TestCleanAtomicTemps(t *testing.T) {
	dir := t.TempDir()
	outsideDir := t.TempDir()
	outside := filepath.Join(outsideDir, "outside-target.arw")
	if err := os.WriteFile(outside, []byte("precious"), 0o600); err != nil {
		t.Fatal(err)
	}

	matchingFile := ".yeuta-ABCDEFGHIJKLMNOPQRSTUVWXYZ.tmp"
	matchingLink := ".yeuta-23456723456723456723456723.tmp"
	matchingDir := ".yeuta-BBBBBBBBBBBBBBBBBBBBBBBBBB.tmp"
	similarFile := ".yeuta-stage.tmp"
	lowerFile := ".yeuta-abcdefghijklmnopqrstuvwxyz.tmp"
	normalFile := "photo.arw"
	nestedFile := filepath.Join("sub", ".yeuta-CCCCCCCCCCCCCCCCCCCCCCCCCC.tmp")

	for _, name := range []string{matchingFile, similarFile, lowerFile, normalFile} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(dir, matchingLink)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, matchingDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, nestedFile), []byte("nested"), 0o600); err != nil {
		t.Fatal(err)
	}

	root := openRoot(t, dir)
	if errs := root.CleanAtomicTemps(); len(errs) != 0 {
		t.Fatalf("CleanAtomicTemps errors = %v, want none", errs)
	}

	assertEntries(t, dir, matchingLink, matchingDir, lowerFile, similarFile, normalFile, "sub")
	assertEntries(t, filepath.Join(dir, "sub"), ".yeuta-CCCCCCCCCCCCCCCCCCCCCCCCCC.tmp")
	assertFile(t, outsideDir, "outside-target.arw", "precious")

	// Failed removal: read-only directory prevents unlink; error must omit host path.
	unremovable := ".yeuta-DDDDDDDDDDDDDDDDDDDDDDDDDD.tmp"
	if err := os.WriteFile(filepath.Join(dir, unremovable), []byte("stuck"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	errs := root.CleanAtomicTemps()
	if len(errs) != 1 {
		t.Fatalf("CleanAtomicTemps on read-only dir: got %d errors (%v), want 1", len(errs), errs)
	}
	if strings.Contains(errs[0].Error(), dir) {
		t.Fatalf("cleanup error leaked host path %q: %v", dir, errs[0])
	}
	if !strings.Contains(errs[0].Error(), unremovable) {
		t.Fatalf("cleanup error missing file name %q: %v", unremovable, errs[0])
	}
}
