package api

import (
	json "encoding/json/v2"
	"fmt"
)

const FilterVersion = 1

type Filter struct {
	Version        int                   `json:"version"`
	Source         *FilterSource         `json:"source,omitempty"`
	Text           *TextFilter           `json:"text,omitempty"`
	Rating         *RatingFilter         `json:"rating,omitempty"`
	Flag           []Flag                `json:"flag,omitempty"`
	ColorLabel     []ColorLabel          `json:"color_label,omitempty"`
	Edited         *bool                 `json:"edited,omitempty"`
	Captured       *CaptureDateRange     `json:"captured,omitempty"`
	Camera         []string              `json:"camera,omitempty"`
	Lens           []string              `json:"lens,omitempty"`
	ISO            *NumberRange[int]     `json:"iso,omitempty"`
	Aperture       *NumberRange[float64] `json:"aperture,omitempty"`
	ShutterSeconds *NumberRange[float64] `json:"shutter_seconds,omitempty"`
	FocalMM        *NumberRange[float64] `json:"focal_mm,omitempty"`
	Orientation    []string              `json:"orientation,omitempty"`
	Tag            []string              `json:"tag,omitempty"`
	Location       *LocationFilter       `json:"location,omitempty"`
}

func (f *Filter) UnmarshalJSON(data []byte) error {
	type wireFilter Filter
	var value wireFilter
	if err := json.Unmarshal(data, &value, json.RejectUnknownMembers(true)); err != nil {
		return err
	}
	if value.Version != FilterVersion {
		return fmt.Errorf("filter.version must be %d", FilterVersion)
	}
	if source := value.Source; source != nil && (source.Folder == nil) == (source.CollectionID == nil) {
		return fmt.Errorf("filter.source must specify exactly one of folder and collection_id")
	}
	*f = Filter(value)
	return nil
}

type FilterSource struct {
	Folder       *FolderRef `json:"folder,omitempty"`
	CollectionID *int64     `json:"collection_id,omitempty"`
}

type FolderRef struct {
	Root      string `json:"root"`
	Path      string `json:"path"`
	Recursive bool   `json:"recursive,omitempty"`
}

func (f *FolderRef) UnmarshalJSON(data []byte) error {
	var value struct {
		Root      string  `json:"root"`
		Path      *string `json:"path"`
		Recursive bool    `json:"recursive,omitempty"`
	}
	if err := json.Unmarshal(data, &value, json.RejectUnknownMembers(true)); err != nil {
		return err
	}
	if value.Path == nil {
		return fmt.Errorf("folder.path is required; use an empty string for the root")
	}
	*f = FolderRef{Root: value.Root, Path: *value.Path, Recursive: value.Recursive}
	return nil
}

type TextField string

const (
	TextFileName TextField = "file_name"
	TextFolder   TextField = "folder"
	TextTag      TextField = "tag"
	TextCamera   TextField = "camera"
	TextLens     TextField = "lens"
)

type TextFilter struct {
	Query string      `json:"query"`
	In    []TextField `json:"in"`
}

type RatingOp string

const (
	RatingGTE RatingOp = "gte"
	RatingEQ  RatingOp = "eq"
	RatingLTE RatingOp = "lte"
)

type RatingFilter struct {
	Op    RatingOp `json:"op"`
	Value int      `json:"value"`
}

type CaptureDateRange struct {
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
}

type NumberRange[T int | float64] struct {
	Min *T `json:"min,omitempty"`
	Max *T `json:"max,omitempty"`
}

type LocationFilter struct {
	On    []string `json:"on,omitempty"`
	NotOn []string `json:"not_on,omitempty"`
}

type SortField string

const (
	SortCaptured SortField = "captured"
	SortImported SortField = "imported"
	SortEdited   SortField = "edited"
	SortRating   SortField = "rating"
	SortFileName SortField = "file_name"
	SortCustom   SortField = "custom"
)

type Sort struct {
	By   SortField `json:"by"`
	Desc bool      `json:"desc"`
}

const (
	FacetRating          = "rating"
	FacetFlag            = "flag"
	FacetColorLabel      = "color_label"
	FacetEdited          = "edited"
	FacetCaptured        = "captured"
	FacetCamera          = "camera"
	FacetLens            = "lens"
	FacetISO             = "iso"
	FacetAperture        = "aperture"
	FacetShutterSeconds  = "shutter_seconds"
	FacetFocalMM         = "focal_mm"
	FacetOrientation     = "orientation"
	FacetTag             = "tag"
	FacetLocation        = "location"
	OrientationLandscape = "landscape"
	OrientationPortrait  = "portrait"
	OrientationSquare    = "square"
)

func AllTextFields() []TextField {
	return []TextField{TextFileName, TextFolder, TextTag, TextCamera, TextLens}
}
