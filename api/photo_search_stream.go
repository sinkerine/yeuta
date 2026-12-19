package api

const (
	PhotoSearchStreamMediaType = "application/x-ndjson"
	PhotoSearchPartSize        = 500
	// HTTPSourceHeader lets clients declare web or desktop; it is not authentication.
	HTTPSourceHeader = "X-Yeuta-Source"
)

// PhotoSearchPart is one NDJSON record from a complete search. Offsets are
// contiguous; the last record ends at Total (an empty result is one record).
type PhotoSearchPart struct {
	Offset   int     `json:"offset"`
	Total    int     `json:"total"`
	PhotoIDs []int64 `json:"photo_ids"`
}
