package api

import "time"

type Tag struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type ListTagsResult struct {
	Tags []Tag `json:"tags"`
}

type UpdateTagRequest struct {
	WriteRequest
	Action        string `json:"action"`
	TagID         int64  `json:"tag_id"`
	Name          string `json:"name,omitempty"`
	DestinationID *int64 `json:"destination_id,omitempty"`
	DryRun        bool   `json:"dry_run,omitempty"`
}

type UpdateTagResult struct {
	Count int `json:"count"`
}

type Collection struct {
	ID       int64   `json:"id"`
	Name     string  `json:"name"`
	Kind     string  `json:"kind"`
	Filter   *Filter `json:"filter,omitempty"`
	Revision int64   `json:"revision"`
}

type UpdateCollectionResult struct {
	Collection *Collection `json:"collection,omitempty"`
	Count      int         `json:"count"`
}

type ListCollectionsResult struct {
	Collections []Collection `json:"collections"`
}

type UpdateCollectionRequest struct {
	WriteRequest
	Action       string  `json:"action"`
	CollectionID *int64  `json:"collection_id,omitempty"`
	BaseRevision *int64  `json:"base_revision,omitempty"`
	Name         string  `json:"name,omitempty"`
	Kind         string  `json:"kind,omitempty"`
	Filter       *Filter `json:"filter,omitempty"`
	Target       *Target `json:"target,omitempty"`
	PhotoIDs     []int64 `json:"photo_ids,omitempty"`
	DryRun       bool    `json:"dry_run,omitempty"`
}

type Operation struct {
	ID         int64     `json:"id"`
	Type       string    `json:"type"`
	Source     string    `json:"source"`
	ClientID   string    `json:"client_id,omitempty"`
	ClientName string    `json:"client_name"`
	State      string    `json:"state"`
	CreatedAt  time.Time `json:"created_at"`
	Count      int       `json:"count"`
}

type ListOperationsResult struct {
	Operations []Operation `json:"operations"`
}

type UndoOperationRequest struct {
	WriteRequest
	UndoOperationID int64 `json:"id"`
	Redo            bool  `json:"redo,omitempty"`
}

type CreateUploadRequest struct {
	WriteRequest
	FileName string `json:"file_name"`
}

type CreateUploadResult struct {
	UploadURL string `json:"upload_url"`
}

// UploadResult identifies the stored original and its cataloged photo. Nil
// Duplicate means the advisory duplicate status could not be determined.
type UploadResult struct {
	PhotoID   int64  `json:"photo_id"`
	FileName  string `json:"file_name"`
	Duplicate *bool  `json:"duplicate"`
}

// Uploads owns one process's upload tokens and publishes into one configured root.
type FolderProblemCode string

const (
	FolderProblemIncomplete      FolderProblemCode = "incomplete"
	FolderProblemCorrupt         FolderProblemCode = "corrupt"
	FolderProblemIdentityPending FolderProblemCode = "identity_pending"
	FolderProblemUnreadable      FolderProblemCode = "unreadable"
	FolderProblemUnsupported     FolderProblemCode = "unsupported"
)

type FolderProblem struct {
	Path   string            `json:"path"`
	Code   FolderProblemCode `json:"code"`
	Reason string            `json:"reason"`
}

type LibraryFolder struct {
	Root       string          `json:"root"`
	Path       string          `json:"path"`
	Computer   string          `json:"computer"`
	PhotoCount int             `json:"photo_count"`
	Watched    bool            `json:"watched"`
	LastScanAt *time.Time      `json:"last_scan_at,omitempty"`
	LastError  string          `json:"last_error,omitempty"`
	Problems   []FolderProblem `json:"problems,omitempty"`
}

type ListLibraryFoldersRequest struct {
	Folder *FolderRef `json:"folder,omitempty"`
}

type ListLibraryFoldersResult struct {
	Folders []LibraryFolder `json:"folders"`
}

type UpdateLibraryFolderRequest struct {
	WriteRequest
	Folder FolderRef `json:"folder"`
	Action string    `json:"action"`
}

type UpdateLibraryFolderResult struct {
	Folder LibraryFolder `json:"folder"`
	JobID  *int64        `json:"job_id,omitempty"`
}

type EquipmentProfile struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Version int    `json:"version"`
	Enabled bool   `json:"enabled"`
	// ColorCalibrationAvailable is set only on validated camera profiles.
	ColorCalibrationAvailable *bool `json:"color_calibration_available,omitempty"`
}

type EquipmentIssue struct {
	File    string `json:"file"`
	Message string `json:"message"`
}

type ListEquipmentResult struct {
	Profiles []EquipmentProfile `json:"profiles"`
	Errors   []EquipmentIssue   `json:"errors"`
}

type ReloadEquipmentRequest = WriteRequest

type ReloadEquipmentResult = ListEquipmentResult

type ListEquipmentRequest struct{}

const (
	TagActionRename        = "rename"
	TagActionMerge         = "merge"
	TagActionDelete        = "delete"
	CollectionActionCreate = "create"
	CollectionActionRename = "rename"
	CollectionActionDelete = "delete"
	CollectionActionAdd    = "add"
	CollectionActionRemove = "remove"
	CollectionKindManual   = "manual"
	CollectionKindSmart    = "smart"
	FolderActionWatch      = "watch"
	FolderActionUnwatch    = "unwatch"
	FolderActionRescan     = "rescan"
)
