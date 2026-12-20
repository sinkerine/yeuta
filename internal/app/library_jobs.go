package app

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/jobs"
)

const jobFields = `id,type,state,progress,attempts,cancel_requested,created_at`

func (l *Library) ListJobs(ctx context.Context, req api.ListJobsRequest) (api.ListJobsResult, error) {
	if req.State != nil {
		switch *req.State {
		case api.JobQueued, api.JobRunning, api.JobSucceeded, api.JobFailed, api.JobCancelled:
		default:
			return api.ListJobsResult{}, invalid("unknown job state")
		}
	}
	rows, err := l.pool.Query(ctx, `SELECT `+jobFields+`,error FROM jobs WHERE ($1::text IS NULL OR state=$1) ORDER BY id DESC`, req.State)
	if err != nil {
		return api.ListJobsResult{}, err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (api.Job, error) { return scanJob(row, false) })
	return api.ListJobsResult{Jobs: list}, err
}

func (l *Library) GetJob(ctx context.Context, req api.GetJobRequest) (api.Job, error) {
	if req.JobID <= 0 || req.Offset < 0 {
		return api.Job{}, invalid("job_id must be positive and offset must not be negative")
	}
	return getJob(ctx, l.pool, req)
}

type jobQuerier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func getJob(ctx context.Context, q jobQuerier, req api.GetJobRequest) (api.Job, error) {
	row := q.QueryRow(ctx, `SELECT `+jobFields+`,error,CASE WHEN jsonb_typeof(result)='array' THEN
   coalesce((SELECT jsonb_agg(item ORDER BY ordinal) FROM
     (SELECT item,ordinal FROM jsonb_array_elements(result) WITH ORDINALITY AS a(item,ordinal) OFFSET $2 LIMIT $3) AS page),'[]')
   WHEN type='target_batch' AND result IS NOT NULL THEN result - 'processed' || jsonb_build_object('items',
    coalesce((SELECT jsonb_agg(item ORDER BY ordinal) FROM
      (SELECT item,ordinal FROM jsonb_array_elements(result->'items') WITH ORDINALITY AS a(item,ordinal) OFFSET $2 LIMIT $3) AS page),'[]'))
   WHEN $2=0 THEN result END FROM jobs WHERE id=$1`, req.JobID, req.Offset, api.JobResultPageSize)
	job, err := scanJob(row, true)
	if errors.Is(err, pgx.ErrNoRows) {
		err = notFound("job not found")
	}
	return job, err
}

func scanJob(row pgx.Row, withResult bool) (api.Job, error) {
	var job api.Job
	var reason *string
	dest := []any{&job.ID, &job.Type, &job.State, &job.Progress, &job.Attempts, &job.CancelRequested, &job.CreatedAt, &reason}
	if withResult {
		dest = append(dest, &job.Result)
	}
	err := row.Scan(dest...)
	if reason != nil {
		job.Error = &api.Error{Code: api.Unavailable, Message: *reason}
	}
	return job, err
}

func (l *Library) CancelJob(ctx context.Context, req api.CancelJobRequest) (api.Job, error) {
	return applyChange(ctx, l.pool, req.WriteRequest, func(tx pgx.Tx) (api.Job, error) {
		if req.JobID <= 0 {
			return api.Job{}, invalid("job_id must be positive")
		}
		if err := jobs.CancelTx(ctx, tx, req.JobID); err != nil {
			return api.Job{}, err
		}
		return getJob(ctx, tx, api.GetJobRequest{JobID: req.JobID})
	}, req)
}
