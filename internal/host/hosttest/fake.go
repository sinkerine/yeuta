// Package hosttest provides a programmable catalog port for tests of file work.
package hosttest

import (
	"context"
	"time"

	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/host"
)

// Fake delegates each call to its configured function. Unexpected calls panic.
type Fake struct {
	WatchedFoldersFunc    func(context.Context) ([]host.WatchedFolder, error)
	RecordScanFunc        func(context.Context, api.FolderRef, time.Time, string) error
	ObservedFilesFunc     func(context.Context, api.FolderRef) ([]host.File, error)
	ObserveFileFunc       func(context.Context, host.Observation) (host.ObserveResult, error)
	RecordContentHashFunc func(context.Context, host.File, [32]byte) (int64, error)
	MarkMissingFunc       func(context.Context, host.File) error
	LocalFilesFunc        func(context.Context, int64) ([]host.File, error)
}

var _ host.Catalog = (*Fake)(nil)

func (f *Fake) WatchedFolders(ctx context.Context) ([]host.WatchedFolder, error) {
	return f.WatchedFoldersFunc(ctx)
}

func (f *Fake) RecordScan(ctx context.Context, folder api.FolderRef, at time.Time, reason string) error {
	return f.RecordScanFunc(ctx, folder, at, reason)
}

func (f *Fake) ObservedFiles(ctx context.Context, folder api.FolderRef) ([]host.File, error) {
	return f.ObservedFilesFunc(ctx, folder)
}

func (f *Fake) ObserveFile(ctx context.Context, observation host.Observation) (host.ObserveResult, error) {
	return f.ObserveFileFunc(ctx, observation)
}

func (f *Fake) RecordContentHash(ctx context.Context, file host.File, digest [32]byte) (int64, error) {
	return f.RecordContentHashFunc(ctx, file, digest)
}

func (f *Fake) MarkMissing(ctx context.Context, file host.File) error {
	return f.MarkMissingFunc(ctx, file)
}

func (f *Fake) LocalFiles(ctx context.Context, photoID int64) ([]host.File, error) {
	return f.LocalFilesFunc(ctx, photoID)
}
