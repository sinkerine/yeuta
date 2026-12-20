package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/host"
	"github.com/sinkerine/yeuta/internal/ingest"
)

const (
	thumbnailEdge      = 1024
	maxCachedThumbnail = 8 << 20
)

type thumbnailOriginal interface {
	io.ReaderAt
	Stat() (fs.FileInfo, error)
	Close() error
}

type thumbnailVersion struct {
	Root, Path string
	Size       int64
	MTime      time.Time
	ID         int64
}

type thumbnailSource struct {
	thumbnailVersion
	Available bool
}

type thumbnailFlight struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	result  api.GetThumbnailResult
	err     error
}

// GetThumbnail returns NotFound when no embedded preview is usable. Clients
// display a placeholder in that case; missing originals can use cached JPEGs.
func (l *Library) GetThumbnail(ctx context.Context, req api.GetThumbnailRequest) (api.GetThumbnailResult, error) {
	if req.PhotoID <= 0 {
		return api.GetThumbnailResult{}, invalid("photo_id must be positive")
	}
	var hash []byte
	var sources []thumbnailSource
	err := l.pool.QueryRow(ctx, `SELECT p.content_hash,coalesce((SELECT jsonb_agg(jsonb_build_object(
  'Root',r.name,'Path',f.rel_path,'Size',f.size,'MTime',f.mtime,'ID',f.id,'Available',f.available) ORDER BY f.id)
  FROM photo_files f JOIN library_roots r ON r.id=f.root_id JOIN computers c ON c.id=r.computer_id
  WHERE f.photo_id=p.id AND c.kind='server'),'[]') FROM photos p WHERE p.id=$1`, req.PhotoID).Scan(&hash, &sources)
	if errors.Is(err, pgx.ErrNoRows) {
		return api.GetThumbnailResult{}, notFound("photo not found")
	}
	if err != nil {
		return api.GetThumbnailResult{}, err
	}
	// Paths and availability are not part of a recorded content identity.
	hashKey := ""
	if len(hash) > 0 {
		hashKey = "content-" + hex.EncodeToString(hash)
	}
	versions := make([]string, len(sources))
	for i, source := range sources {
		version, err := json.Marshal(source.thumbnailVersion)
		if err != nil {
			return api.GetThumbnailResult{}, err
		}
		versions[i] = fmt.Sprintf("%d-version-%x", req.PhotoID, sha256.Sum256(version))
	}
	if hashKey == "" && len(versions) == 0 {
		return api.GetThumbnailResult{}, noThumbnail()
	}
	key := hashKey
	if key == "" {
		// The pending flight represents this exact set of recorded versions.
		set, err := json.Marshal(versions)
		if err != nil {
			return api.GetThumbnailResult{}, err
		}
		key = fmt.Sprintf("pending-%x", sha256.Sum256(set))
	}
	return l.shareThumbnail(ctx, key, func(ctx context.Context) (api.GetThumbnailResult, error) {
		return l.loadThumbnail(ctx, hashKey, versions, sources)
	})
}

func (l *Library) shareThumbnail(ctx context.Context, key string, load func(context.Context) (api.GetThumbnailResult, error)) (api.GetThumbnailResult, error) {
	if err := ctx.Err(); err != nil {
		return api.GetThumbnailResult{}, err
	}
	l.thumbnailMu.Lock()
	flight := l.thumbnailFlights[key]
	if flight == nil {
		work, cancel := context.WithCancel(context.WithoutCancel(ctx))
		flight = &thumbnailFlight{done: make(chan struct{}), cancel: cancel}
		l.thumbnailFlights[key] = flight
		go func() {
			defer cancel()
			flight.result, flight.err = load(work)
			l.thumbnailMu.Lock()
			if l.thumbnailFlights[key] == flight {
				delete(l.thumbnailFlights, key)
			}
			close(flight.done)
			l.thumbnailMu.Unlock()
		}()
	}
	flight.waiters++
	l.thumbnailMu.Unlock()
	select {
	case <-ctx.Done():
		l.thumbnailMu.Lock()
		flight.waiters--
		if flight.waiters == 0 && l.thumbnailFlights[key] == flight {
			delete(l.thumbnailFlights, key)
			flight.cancel()
		}
		l.thumbnailMu.Unlock()
		return api.GetThumbnailResult{}, ctx.Err()
	case <-flight.done:
		return flight.result, flight.err
	}
}

func (l *Library) loadThumbnail(ctx context.Context, hashKey string, versions []string, sources []thumbnailSource) (api.GetThumbnailResult, error) {
	dir := filepath.Join(l.cacheDir, "thumbnails-v2")
	if hashKey != "" {
		if data := readThumbnail(dir, hashKey); data != nil {
			return jpegResult(data), nil
		}
	}
	for _, version := range versions {
		if data := readThumbnail(dir, version); data != nil {
			if hashKey != "" {
				cacheThumbnail(dir, hashKey, data)
			}
			return jpegResult(data), nil
		}
	}
	select {
	case l.thumbnailSlots <- struct{}{}:
	case <-ctx.Done():
		return api.GetThumbnailResult{}, ctx.Err()
	}
	defer func() { <-l.thumbnailSlots }()
	for i, source := range sources {
		if err := ctx.Err(); err != nil {
			return api.GetThumbnailResult{}, err
		}
		if !source.Available {
			continue
		}
		original, err := l.openThumbnailOriginal(host.FileKey{Root: source.Root, RelPath: source.Path})
		if err != nil {
			continue
		}
		result, err := thumbnailFromOriginal(original, source.thumbnailVersion)
		_ = original.Close()
		if err := ctx.Err(); err != nil {
			return api.GetThumbnailResult{}, err
		}
		if err != nil {
			continue
		}
		key := hashKey
		if key == "" {
			key = versions[i]
		}
		cacheThumbnail(dir, key, result.Data)
		return result, nil
	}
	return api.GetThumbnailResult{}, noThumbnail()
}

func noThumbnail() error { return notFound("no usable embedded preview; display a placeholder") }

func jpegResult(data []byte) api.GetThumbnailResult {
	return api.GetThumbnailResult{ContentType: "image/jpeg", Data: data}
}

func thumbnailFromOriginal(original thumbnailOriginal, source thumbnailVersion) (api.GetThumbnailResult, error) {
	initial, err := original.Stat()
	if err != nil {
		return api.GetThumbnailResult{}, err
	}
	if !initial.Mode().IsRegular() || initial.Size() != source.Size || !initial.ModTime().Truncate(time.Microsecond).Equal(source.MTime) {
		return api.GetThumbnailResult{}, ingest.ErrOriginalChanged
	}
	info, err := ingest.InspectARWPreviews(original, source.Size)
	if err != nil {
		return api.GetThumbnailResult{}, err
	}
	var out bytes.Buffer
	if err := ingest.WriteThumbnail(&out, original, info, thumbnailEdge); err != nil {
		return api.GetThumbnailResult{}, err
	}
	after, err := original.Stat()
	if err != nil {
		return api.GetThumbnailResult{}, err
	}
	if after.Size() != initial.Size() || !after.ModTime().Equal(initial.ModTime()) {
		return api.GetThumbnailResult{}, ingest.ErrOriginalChanged
	}
	return jpegResult(out.Bytes()), nil
}

// The footer protects the cached JPEG itself, not the original. Checking it
// avoids decoding even a cached thumbnail just to detect truncation or damage.
func readThumbnail(dir, key string) []byte {
	file, err := os.Open(filepath.Join(dir, key+".cache"))
	if err != nil {
		return nil
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, maxCachedThumbnail+1))
	if err != nil || len(raw) <= sha256.Size || len(raw) > maxCachedThumbnail {
		return nil
	}
	data, digest := raw[:len(raw)-sha256.Size], raw[len(raw)-sha256.Size:]
	actual := sha256.Sum256(data)
	if !bytes.Equal(digest, actual[:]) {
		return nil
	}
	return data
}

func cacheThumbnail(dir, key string, data []byte) {
	if err := storeThumbnail(dir, key, data); err != nil {
		slog.Warn("could not cache thumbnail", "error", err)
	}
}

func storeThumbnail(dir, key string, data []byte) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, ".thumbnail-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temp.Name()) }()
	digest := sha256.Sum256(data)
	_, err = temp.Write(data)
	if err == nil {
		_, err = temp.Write(digest[:])
	}
	if err := errors.Join(err, temp.Close()); err != nil {
		return err
	}
	return os.Rename(temp.Name(), filepath.Join(dir, key+".cache"))
}
