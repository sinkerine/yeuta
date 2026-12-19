package api

const (
	MinSettleSeconds     = 1
	DefaultSettleSeconds = 2
	MaxSettleSeconds     = 60

	MinRescanMinutes     = 1
	DefaultRescanMinutes = 15
	MaxRescanMinutes     = 1440

	DefaultFolderRecursive    = false
	MinFolderTargetPhotos     = 1
	DefaultFolderTargetPhotos = 1000
	MaxFolderTargetPhotos     = 10000

	DefaultSearchPageSize    = 50
	MaxSearchPageSize        = 500
	DefaultOperationPageSize = 50
	MaxOperationPageSize     = 500

	MaxExplicitTargetPhotos  = 1000
	FolderTargetJobThreshold = 1000
	TargetPreviewFileNames   = 20
	JobResultPageSize        = 500

	MinRating = 0
	MaxRating = 5
)

func DefaultSort() Sort { return Sort{By: SortCaptured} }
