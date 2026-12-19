// Package storage confines server and desktop file access to configured roots.
package storage

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// ErrStorageFull identifies an operation that ran out of disk space.
var ErrStorageFull = errors.New("storage full")

// Root exposes confined reads and creation, but no operations that change existing files.
type Root struct {
	dir *os.Root
}

// OpenRoot opens a trusted directory from configuration. The caller must close it.
func OpenRoot(path string) (*Root, error) {
	dir, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	return &Root{dir: dir}, nil
}

func (r *Root) Close() error { return r.dir.Close() }

// Open opens a root-relative path for reading.
func (r *Root) Open(name string) (*os.File, error) { return r.dir.Open(name) }

// Stat reports file information for a root-relative path.
func (r *Root) Stat(name string) (fs.FileInfo, error) { return r.dir.Stat(name) }

// FS exposes read-only traversal of the root.
func (r *Root) FS() fs.FS { return r.dir.FS() }

// CheckCapacity estimates whether size bytes fit on the root's filesystem.
// Concurrent writes and quotas can still make a later write fail.
func (r *Root) CheckCapacity(size int64) error {
	dir, err := r.dir.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	var stat unix.Statfs_t
	if err := unix.Fstatfs(int(dir.Fd()), &stat); err != nil {
		return err
	}
	// Round up to blocks without overflowing for large declared lengths.
	if stat.Bsize > 0 && size > 0 && uint64((size-1)/int64(stat.Bsize))+1 > stat.Bavail {
		return ErrStorageFull
	}
	return nil
}

// CreateAtomic streams src into a new file in an existing directory. It syncs the
// data before publishing and the parent directory afterwards. If the directory
// sync fails, it returns an error and leaves the published file in place. It
// uses permissions 0666 subject to the umask and returns fs.ErrExist if the
// destination already exists (including a symlink). Call it only for configured
// writable destinations.
// Cancellation is checked between reads and before publication; a blocked Read
// must be interrupted by the caller or by src itself.
func (r *Root) CreateAtomic(ctx context.Context, name string, src io.Reader) error {
	return r.createAtomic(ctx, name, src, (*os.File).Sync)
}

func (r *Root) createAtomic(ctx context.Context, name string, src io.Reader, syncDirectory func(*os.File) error) error {
	_, err := r.createAtomicFile(ctx, name, "", src, nil, syncDirectory)
	return err
}

// CreateAtomicValidated runs validate on the synced staged file before publication.
// On a name conflict it tries alternate in the same directory without copying again.
// A nonempty returned path means the file was published, even if sync fails.
func (r *Root) CreateAtomicValidated(ctx context.Context, name, alternate string, src io.Reader, validate func(io.ReaderAt, fs.FileInfo) error) (string, error) {
	return r.createAtomicFile(ctx, name, alternate, src, validate, (*os.File).Sync)
}

func (r *Root) createAtomicFile(ctx context.Context, name, alternate string, src io.Reader, validate func(io.ReaderAt, fs.FileInfo) error, syncDirectory func(*os.File) error) (published string, err error) {
	defer func() {
		if errors.Is(err, unix.ENOSPC) || errors.Is(err, unix.EDQUOT) {
			err = fmt.Errorf("%w: %w", ErrStorageFull, err)
		}
	}()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	parentPath, leaf := filepath.Split(name)
	alternateParent, alternateLeaf := filepath.Split(alternate)
	if !validDestination(name, leaf) || (alternate != "" && (alternateParent != parentPath || !validDestination(alternate, alternateLeaf))) {
		return "", &fs.PathError{Op: "create atomic", Path: name, Err: fs.ErrInvalid}
	}
	if parentPath == "" {
		parentPath = "."
	}

	// Hold the resolved parent so a directory symlink swap cannot redirect
	// publication or cleanup after the temporary file has been created.
	parent, err := r.dir.OpenRoot(parentPath)
	if err != nil {
		return "", err
	}
	defer func() { _ = parent.Close() }()
	dir, err := parent.Open(".")
	if err != nil {
		return "", err
	}
	defer func() { _ = dir.Close() }()

	tempName := ".yeuta-" + rand.Text() + ".tmp"
	temp, err := parent.OpenFile(tempName, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		return "", err
	}
	defer func() {
		if published == "" {
			if removeErr := parent.Remove(tempName); removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
				err = errors.Join(err, removeErr)
			}
		}
	}()

	_, copyErr := io.Copy(temp, contextReader{ctx: ctx, src: src})
	if copyErr == nil {
		copyErr = ctx.Err()
	}
	if copyErr == nil {
		copyErr = temp.Sync()
	}
	if copyErr == nil && validate != nil {
		var info fs.FileInfo
		info, copyErr = temp.Stat()
		if copyErr == nil {
			copyErr = validate(temp, info)
		}
	}
	if err := errors.Join(copyErr, temp.Close()); err != nil {
		return "", err
	}

	// Both names are single components of the held directory. NOREPLACE
	// protects originals even when another writer races to create the name.
	fd := int(dir.Fd())
	if err := ctx.Err(); err != nil {
		return "", err
	}
	err = unix.Renameat2(fd, tempName, fd, leaf, unix.RENAME_NOREPLACE)
	if errors.Is(err, fs.ErrExist) && alternate != "" {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		name = alternate
		err = unix.Renameat2(fd, tempName, fd, alternateLeaf, unix.RENAME_NOREPLACE)
	}
	if err != nil {
		return "", &os.LinkError{Op: "rename without replacement", Old: tempName, New: name, Err: err}
	}
	return name, syncDirectory(dir)
}

func validDestination(name, leaf string) bool {
	return filepath.IsLocal(name) && leaf != "" && leaf != "." && leaf != ".."
}

type contextReader struct {
	ctx context.Context
	src io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.src.Read(p)
}
