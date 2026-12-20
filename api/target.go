package api

import (
	json "encoding/json/v2"
	"fmt"
)

type Target struct {
	PhotoIDs  []int64    `json:"photo_ids,omitempty"`
	Folder    *FolderRef `json:"folder,omitempty"`
	Filter    *Filter    `json:"filter,omitempty"`
	MaxPhotos *int       `json:"max_photos,omitempty"`
}

func (t *Target) UnmarshalJSON(data []byte) error {
	type wireTarget Target
	var value wireTarget
	if err := json.Unmarshal(data, &value, json.RejectUnknownMembers(true)); err != nil {
		return err
	}
	if value.Filter != nil && value.Filter.Source != nil {
		return fmt.Errorf("target.filter must not specify source")
	}
	*t = Target(value)
	return nil
}

type TargetPreview struct {
	Count     int      `json:"count"`
	PhotoIDs  []int64  `json:"photo_ids"`
	FileNames []string `json:"file_names"`
}

type BatchResult struct {
	OperationID int64       `json:"operation_id"`
	Applied     int         `json:"applied"`
	Skipped     int         `json:"skipped"`
	Failed      int         `json:"failed"`
	Items       []BatchItem `json:"items"`
}

type BatchItem struct {
	PhotoID int64  `json:"photo_id"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
}

type QueuedBatch struct {
	JobID       int64 `json:"job_id"`
	OperationID int64 `json:"operation_id"`
	Count       int   `json:"count"`
}
