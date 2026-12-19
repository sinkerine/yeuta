package ingest

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"time"

	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/host"
)

const quickSample = 1 << 20

// QuickKey hashes the big-endian byte length and the first and last 1 MiB.
// Files shorter than 1 MiB contribute their complete contents to both samples.
func QuickKey(source io.ReaderAt, size int64) ([32]byte, error) {
	if size < 0 {
		return [32]byte{}, errors.New("negative original size")
	}
	h := sha256.New()
	_, _ = h.Write(binary.BigEndian.AppendUint64(nil, uint64(size)))
	sampleSize := min(size, quickSample)
	for _, offset := range []int64{0, size - sampleSize} {
		if _, err := io.CopyN(h, io.NewSectionReader(source, offset, sampleSize), sampleSize); err != nil {
			return [32]byte{}, err
		}
	}
	return [32]byte(h.Sum(nil)), nil
}

// ContentHash computes SHA-256 over an entire file version, checking for cancellation between reads.
func ContentHash(ctx context.Context, source io.ReaderAt, size int64) ([32]byte, error) {
	if size < 0 {
		return [32]byte{}, errors.New("negative original size")
	}
	h := sha256.New()
	r := io.NewSectionReader(source, 0, size)
	var buf [128 << 10]byte
	for remaining := size; remaining > 0; {
		if err := ctx.Err(); err != nil {
			return [32]byte{}, err
		}
		n, err := io.ReadFull(r, buf[:min(int64(len(buf)), remaining)])
		if err != nil {
			return [32]byte{}, err
		}
		_, _ = h.Write(buf[:n])
		remaining -= int64(n)
	}
	if err := ctx.Err(); err != nil {
		return [32]byte{}, err
	}
	return [32]byte(h.Sum(nil)), nil
}

// OpenOriginal opens a read-only original through its confined, configured root.
type OpenOriginal func(host.FileKey) (*os.File, error)

// ErrIdentityPending means no available original could establish the incoming file's identity.
var ErrIdentityPending = errors.New("photo identity pending")

// ErrOriginalChanged means the file no longer matches the version being inspected.
var ErrOriginalChanged = errors.New("original changed during ingest")

// Identify publishes an already validated observation, filling its quick key
// and resolving full hashes only if needed. A zero observation MTime means
// the caller has not supplied a prior size/mtime; otherwise both must match.
func Identify(ctx context.Context, catalog host.Catalog, open OpenOriginal, observation host.Observation) (host.File, error) {
	original, err := open(observation.Key)
	if err != nil {
		return host.File{}, err
	}
	defer func() { _ = original.Close() }()
	return identifyOpened(ctx, catalog, open, original, observation)
}

func identifyOpened(ctx context.Context, catalog host.Catalog, open OpenOriginal, original *os.File, observation host.Observation) (host.File, error) {
	stat, err := original.Stat()
	if err != nil {
		return host.File{}, err
	}
	if !stat.Mode().IsRegular() {
		return host.File{}, errors.New("original is not a regular file")
	}
	if !observation.MTime.IsZero() && (observation.Size != stat.Size() || !observation.MTime.Equal(stat.ModTime())) {
		return host.File{}, ErrOriginalChanged
	}
	observation.Size, observation.MTime = stat.Size(), stat.ModTime()
	observation.QuickKey, err = QuickKey(original, observation.Size)
	if err != nil {
		return host.File{}, err
	}
	return identifyQuick(ctx, catalog, open, original, stat, observation)
}

// identifyQuick requires an observation and fingerprint from the supplied open version.
func identifyQuick(ctx context.Context, catalog host.Catalog, open OpenOriginal, original *os.File, stat fs.FileInfo, observation host.Observation) (host.File, error) {
	attempted := make(map[int64]bool)
	for {
		if err := checkOriginal(open, observation.Key, stat); err != nil {
			return host.File{}, err
		}
		result, err := catalog.ObserveFile(ctx, observation)
		if err != nil {
			return host.File{}, err
		}
		if len(result.Compare) == 0 {
			return result.File, nil
		}
		if observation.ContentHash == nil {
			hash, err := ContentHash(ctx, original, observation.Size)
			if err != nil {
				return host.File{}, err
			}
			observation.ContentHash = &hash
			// A hash may have become known while the incoming file was being read.
			// Try a known match before opening any candidate original.
			continue
		}
		var retry bool
		for _, candidate := range result.Compare {
			if candidate.ContentHash != nil || attempted[candidate.PhotoID] {
				continue
			}
			attempted[candidate.PhotoID] = true
			resolved, err := resolveCandidate(ctx, catalog, open, candidate.PhotoID)
			if err != nil {
				return host.File{}, err
			}
			if resolved {
				retry = true
				break
			}
		}
		if !retry {
			return host.File{}, ErrIdentityPending
		}
	}
}

func resolveCandidate(ctx context.Context, catalog host.Catalog, open OpenOriginal, photoID int64) (bool, error) {
	files, err := catalog.LocalFiles(ctx, photoID)
	var apiErr api.Error
	if errors.As(err, &apiErr) && apiErr.Code == api.Unavailable {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, version := range files {
		hash, err := hashCandidate(ctx, open, version)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) || errors.Is(err, ErrOriginalChanged) {
			continue
		}
		if err != nil {
			return false, err
		}
		_, err = catalog.RecordContentHash(ctx, version, hash)
		if errors.As(err, &apiErr) && apiErr.Code == api.Conflict {
			continue
		}
		if err != nil {
			return false, err
		}
		return true, nil
	}
	return false, nil
}

func hashCandidate(ctx context.Context, open OpenOriginal, version host.File) ([32]byte, error) {
	f, err := open(version.Key)
	if err != nil {
		return [32]byte{}, err
	}
	defer func() { _ = f.Close() }()
	stat, err := f.Stat()
	if err != nil {
		return [32]byte{}, err
	}
	if !stat.Mode().IsRegular() || stat.Size() != version.Size || !stat.ModTime().Truncate(time.Microsecond).Equal(version.MTime.Truncate(time.Microsecond)) {
		return [32]byte{}, ErrOriginalChanged
	}
	hash, err := ContentHash(ctx, f, version.Size)
	if err != nil {
		return [32]byte{}, err
	}
	if err := checkOriginal(open, version.Key, stat); err != nil {
		return [32]byte{}, err
	}
	return hash, nil
}

func checkOriginal(open OpenOriginal, key host.FileKey, before fs.FileInfo) error {
	current, err := open(key)
	if err != nil {
		return fmt.Errorf("reopen original: %w", err)
	}
	defer func() { _ = current.Close() }()
	after, err := current.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return ErrOriginalChanged
	}
	return nil
}
