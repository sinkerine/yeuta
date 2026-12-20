package api

import (
	"encoding/json"
	"time"
)

type JobState string

const (
	JobQueued    JobState = "queued"
	JobRunning   JobState = "running"
	JobSucceeded JobState = "succeeded"
	JobFailed    JobState = "failed"
	JobCancelled JobState = "cancelled"
)

type Job struct {
	ID              int64           `json:"id"`
	Type            string          `json:"type"`
	State           JobState        `json:"state"`
	Progress        float64         `json:"progress"`
	Attempts        int             `json:"attempts"`
	CancelRequested bool            `json:"cancel_requested"`
	CreatedAt       time.Time       `json:"created_at"`
	Result          json.RawMessage `json:"result,omitempty"`
	Error           *Error          `json:"error,omitempty"`
}

type ListJobsRequest struct {
	State *JobState `json:"state,omitempty"`
}

type ListJobsResult struct {
	Jobs []Job `json:"jobs"`
}

type GetJobRequest struct {
	JobID  int64 `json:"job_id"`
	Offset int   `json:"offset,omitempty"`
}

type CancelJobRequest struct {
	WriteRequest
	JobID int64 `json:"job_id"`
}
