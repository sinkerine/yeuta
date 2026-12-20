package api

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

type Flag string

const (
	FlagNone   Flag = "none"
	FlagPick   Flag = "pick"
	FlagReject Flag = "reject"
)

type ColorLabel string

const (
	ColorNone   ColorLabel = "none"
	ColorRed    ColorLabel = "red"
	ColorYellow ColorLabel = "yellow"
	ColorGreen  ColorLabel = "green"
	ColorBlue   ColorLabel = "blue"
	ColorPurple ColorLabel = "purple"
)

type WriteRequest struct {
	ClientName  string `json:"client_name"`
	ChangeID    string `json:"change_id,omitempty"`
	ClientID    string `json:"client_id,omitempty"`
	OperationID *int64 `json:"operation_id,omitempty"`
}

const MaxClientIDBytes = 128

// ValidateClientID is shared by write use cases, regardless of transport.
func (r WriteRequest) ValidateClientID() error {
	if len(r.ClientID) > MaxClientIDBytes {
		return Error{Code: InvalidArgument, Message: fmt.Sprintf("client_id must be at most %d bytes", MaxClientIDBytes)}
	}
	if strings.ContainsRune(r.ClientID, 0) {
		return Error{Code: InvalidArgument, Message: "client_id must not contain NUL"}
	}
	return nil
}

// ValidateWrite validates write metadata shared by all external write use cases.
func (r WriteRequest) ValidateWrite() error {
	if err := r.ValidateClientID(); err != nil {
		return err
	}
	if strings.TrimSpace(r.ClientName) == "" {
		return Error{Code: InvalidArgument, Message: "client_name must not be blank"}
	}
	if strings.ContainsRune(r.ClientName, 0) {
		return Error{Code: InvalidArgument, Message: "client_name must not contain NUL"}
	}
	return nil
}

type TargetWriteRequest struct {
	WriteRequest
	Target Target `json:"target"`
	DryRun bool   `json:"dry_run,omitempty"`
}

type SearchPhotosRequest struct {
	Filter Filter `json:"filter"`
	Sort   *Sort  `json:"sort,omitempty"`
	Offset int    `json:"offset,omitempty"`
	Limit  *int   `json:"limit,omitempty"`
}

type SearchPhotosResult struct {
	PhotoIDs []int64 `json:"photo_ids"`
	Total    int     `json:"total"`
}

type GetFilterValuesRequest struct {
	Filter Filter `json:"filter"`
	Field  string `json:"field"`
}

type FilterValue struct {
	Value any `json:"value"`
	Count int `json:"count"`
}

type GetFilterValuesResult struct {
	Values []FilterValue `json:"values"`
}

type GetPhotoRequest struct {
	PhotoID int64 `json:"photo_id"`
}

type PhotoMetadata struct {
	CapturedAt     *time.Time      `json:"captured_at,omitempty"`
	CapturedLocal  string          `json:"captured_local,omitempty"`
	CameraMake     string          `json:"camera_make,omitempty"`
	CameraModel    string          `json:"camera_model,omitempty"`
	LensName       string          `json:"lens_name,omitempty"`
	LensID         string          `json:"lens_id,omitempty"`
	ISO            int             `json:"iso,omitempty"`
	Aperture       float64         `json:"aperture,omitempty"`
	ShutterSeconds float64         `json:"shutter_seconds,omitempty"`
	FocalMM        float64         `json:"focal_mm,omitempty"`
	Orientation    string          `json:"orientation,omitempty"`
	Width          int             `json:"width,omitempty"`
	Height         int             `json:"height,omitempty"`
	EXIF           json.RawMessage `json:"exif,omitempty"`
}

type PhotoFile struct {
	ID        int64     `json:"id"`
	Root      string    `json:"root"`
	Computer  string    `json:"computer"`
	RelPath   string    `json:"rel_path"`
	FileName  string    `json:"file_name"`
	Size      int64     `json:"size"`
	MTime     time.Time `json:"mtime"`
	Available bool      `json:"available"`
}

type Photo struct {
	ID                  int64         `json:"id"`
	Revision            int64         `json:"revision"`
	Metadata            PhotoMetadata `json:"metadata"`
	Rating              int           `json:"rating"`
	Flag                Flag          `json:"flag"`
	ColorLabel          ColorLabel    `json:"color_label"`
	Tags                []string      `json:"tags"`
	Files               []PhotoFile   `json:"files"`
	CameraProfileID     string        `json:"camera_profile_id,omitempty"`
	LensProfileID       string        `json:"lens_profile_id,omitempty"`
	LensProfileOverride string        `json:"lens_profile_override,omitempty"`
	DevelopStatus       string        `json:"develop_status"`
	Error               string        `json:"error,omitempty"`
	ImportedAt          time.Time     `json:"imported_at"`
	EditedAt            *time.Time    `json:"edited_at,omitempty"`
}

type GetThumbnailRequest = GetPhotoRequest

type GetThumbnailResult struct {
	ContentType string `json:"content_type"`
	Data        []byte `json:"data"`
}

type UpdatePhotosRequest struct {
	TargetWriteRequest
	Rating     *int        `json:"rating,omitempty"`
	Flag       *Flag       `json:"flag,omitempty"`
	ColorLabel *ColorLabel `json:"color_label,omitempty"`
	AddTags    []string    `json:"add_tags,omitempty"`
	RemoveTags []string    `json:"remove_tags,omitempty"`
}

type SetLensProfileRequest struct {
	TargetWriteRequest
	ProfileID *string `json:"profile_id"` // nil clears the override.
}

const MaxPhotoSummaries = 256

type GetPhotoSummariesRequest struct {
	PhotoIDs []int64 `json:"photo_ids"`
}

// PhotoSummary is the lightweight grid record, with no EXIF, files or image bytes.
type PhotoSummary struct {
	PhotoID    int64      `json:"photo_id"`
	FileName   string     `json:"file_name"`
	Revision   int64      `json:"revision"`
	Rating     int        `json:"rating"`
	Flag       Flag       `json:"flag"`
	ColorLabel ColorLabel `json:"color_label"`
}

type GetPhotoSummariesResult struct {
	// Photos preserves requested order and omits absent or inactive photos.
	Photos []PhotoSummary `json:"photos"`
}
