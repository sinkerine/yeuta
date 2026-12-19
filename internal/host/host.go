// Package host is the catalog port for work on originals on the current computer.
package host

import (
	"context"
	"time"

	"github.com/sinkerine/yeuta/api"
)

type Catalog interface {
	// WatchedFolders lists this computer's registered folders, including disabled watches.
	WatchedFolders(context.Context) ([]WatchedFolder, error)
	// RecordScan records the completion of a scan for a registered folder.
	RecordScan(context.Context, api.FolderRef, time.Time, string) error
	// ObservedFiles lists prior observations in the scan scope for reconciliation.
	ObservedFiles(context.Context, api.FolderRef) ([]File, error)
	// ObserveFile records a complete file or returns the candidates that must be
	// compared first, without making the incoming file or photo visible.
	// The catalog implementation must hold a transaction advisory lock on the
	// quick key from candidate lookup through any publication. A retry must
	// recheck the current candidates under the lock; hashing can happen outside it.
	ObserveFile(context.Context, Observation) (ObserveResult, error)
	// RecordContentHash associates a hash with the observed file version and returns
	// its photo ID. A stale observation must not update a newer file. This is not
	// a late merge of photos: deduplication happens before publication.
	RecordContentHash(context.Context, File, [32]byte) (int64, error)
	// MarkMissing marks the observed file version unavailable, not the photo deleted.
	MarkMissing(context.Context, File) error
	// LocalFiles returns available originals on this computer only. If originals
	// exist only elsewhere, return unavailable and identify the other computer.
	LocalFiles(context.Context, int64) ([]File, error)
}

type WatchedFolder struct {
	Folder     api.FolderRef
	Enabled    bool
	LastScanAt *time.Time
	LastError  string
}

// FileKey identifies a path under a configured root, never an absolute path.
type FileKey struct {
	Root    string
	RelPath string
}

type File struct {
	Key            FileKey
	ID             int64
	PhotoID        int64
	Size           int64
	MTime          time.Time
	HasContentHash bool
}

// ObserveResult contains either a recorded File or a nonempty Compare list.
// When Compare is returned, provide the incoming full hash on retry and resolve
// any candidate hashes needed to determine identity. Do not publish a new photo
// while a candidate with unknown content still prevents that determination.
type ObserveResult struct {
	File    File
	Compare []HashCandidate
}

type HashCandidate struct {
	PhotoID int64
	// ContentHash is nil if not yet recorded. Use LocalFiles and RecordContentHash
	// to resolve it. If there is no available original, leave the observation
	// pending unless identity can already be established by a known hash match.
	ContentHash *[32]byte
}

type Observation struct {
	Key             FileKey
	Size            int64
	MTime           time.Time
	QuickKey        [32]byte
	ContentHash     *[32]byte // nil until the full hash is known
	Metadata        api.PhotoMetadata
	CameraProfileID string
	LensProfileID   string
	DevelopStatus   string
	Error           string
}
