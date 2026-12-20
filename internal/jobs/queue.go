// Package jobs manages the durable PostgreSQL job queue.
package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/change"
)

const maxAttempts = 3

// ErrLeaseLost means the claim expired or no longer owns the job.
var ErrLeaseLost = errors.New("job lease lost")

type Queue struct {
	pool *pgxpool.Pool
}

// Claim identifies one attempt. Job.ID and Job.Attempts together fence writes
// even if another worker acquires the same job after this lease expires.
type Claim struct {
	Job        api.Job
	Input      json.RawMessage
	Priority   int
	LeaseUntil time.Time
}

func NewQueue(pool *pgxpool.Pool) *Queue { return &Queue{pool: pool} }

func (q *Queue) Enqueue(ctx context.Context, jobType string, priority int, input json.RawMessage) (int64, error) {
	var id int64
	err := pgx.BeginFunc(ctx, q.pool, func(tx pgx.Tx) error {
		var err error
		id, err = EnqueueTx(ctx, tx, jobType, priority, input)
		return err
	})
	return id, err
}

// EnqueueOnce collapses equal work until the existing job reaches a terminal state.
func (q *Queue) EnqueueOnce(ctx context.Context, jobType string, priority int, input json.RawMessage) (int64, bool, error) {
	var id int64
	var created bool
	err := pgx.BeginTxFunc(ctx, q.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		// Hash JSONB by value (including equivalent numeric representations).
		// Collisions only serialize unrelated requests; equality below is exact.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hash_record_extended(ROW($1::text, $2::jsonb), 17173))`, jobType, input); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `SELECT id FROM jobs WHERE type=$1 AND input=$2::jsonb
            AND state IN ('queued','running') ORDER BY id LIMIT 1`, jobType, input).Scan(&id)
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		id, err = EnqueueTx(ctx, tx, jobType, priority, input)
		created = err == nil
		return err
	})
	return id, created && err == nil, err
}

func EnqueueTx(ctx context.Context, tx pgx.Tx, jobType string, priority int, input json.RawMessage) (int64, error) {
	var id int64
	if err := tx.QueryRow(ctx, `INSERT INTO jobs (type, priority, input) VALUES ($1, $2, $3)
        RETURNING id`, jobType, priority, input).Scan(&id); err != nil {
		return 0, err
	}
	return id, recordJobs(ctx, tx, []int64{id})
}

// Claim recovers expired jobs and leases the highest-priority available job,
// breaking ties by ID. It returns pgx.ErrNoRows if no job can be claimed.
func (q *Queue) Claim(ctx context.Context, lease time.Duration) (Claim, error) {
	return q.claimByType(ctx, lease, nil)
}

func (q *Queue) claimByType(ctx context.Context, lease time.Duration, kind *string) (Claim, error) {
	if lease.Microseconds() <= 0 {
		return Claim{}, invalidLease()
	}
	var claim Claim
	var empty bool
	err := pgx.BeginFunc(ctx, q.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			WITH expired AS (
				SELECT id FROM jobs WHERE state = 'running' AND lease_until <= statement_timestamp()
				FOR UPDATE SKIP LOCKED
			)
			UPDATE jobs AS j SET
				state = CASE WHEN cancel_requested THEN 'cancelled' WHEN attempts >= $1 THEN 'failed' ELSE 'queued' END,
				error = CASE WHEN NOT cancel_requested AND attempts >= $1 THEN 'job lease expired after maximum attempts' END,
				finished_at = CASE WHEN cancel_requested OR attempts >= $1 THEN clock_timestamp() END,
				progress = CASE WHEN NOT cancel_requested AND attempts < $1 AND result IS NULL THEN 0 ELSE progress END,
				lease_until = NULL,
				updated_at = clock_timestamp()
			FROM expired WHERE j.id = expired.id RETURNING j.id`, maxAttempts)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `
			WITH next AS (
				SELECT id FROM jobs WHERE state = 'queued' AND ($2::text IS NULL OR type=$2)
				ORDER BY priority DESC, id LIMIT 1 FOR UPDATE SKIP LOCKED
			)
			UPDATE jobs AS j SET
				state = 'running', attempts = attempts + 1,
				lease_until = clock_timestamp() + $1::bigint * interval '1 microsecond',
				started_at = clock_timestamp(), updated_at = clock_timestamp()
			FROM next WHERE j.id = next.id
			RETURNING j.id, j.type, j.state, j.progress, j.attempts, j.cancel_requested,
			          j.created_at, j.input, j.priority, j.lease_until`, lease.Microseconds(), kind).Scan(
			&claim.Job.ID, &claim.Job.Type, &claim.Job.State, &claim.Job.Progress, &claim.Job.Attempts,
			&claim.Job.CancelRequested, &claim.Job.CreatedAt, &claim.Input, &claim.Priority, &claim.LeaseUntil)
		if errors.Is(err, pgx.ErrNoRows) {
			empty = true
			return recordJobs(ctx, tx, ids) // Commit expiry changes even if nothing can be claimed.
		}
		if err != nil {
			return err
		}
		ids = append(ids, claim.Job.ID)
		slices.Sort(ids)
		return recordJobs(ctx, tx, slices.Compact(ids))
	})
	if err == nil && empty {
		err = pgx.ErrNoRows
	}
	return claim, err
}

// Lock before evaluating the deadline so time waiting for a lock counts as
// time against the lease. The attempt number distinguishes superseded claims.
const lockClaim = `
	WITH owned AS MATERIALIZED (
		SELECT id, lease_until FROM jobs WHERE id = $1 AND attempts = $2 AND state = 'running' FOR UPDATE
	)
	UPDATE jobs AS j SET `

const whereClaim = `
	FROM owned WHERE j.id = owned.id AND owned.lease_until > clock_timestamp()`

// Renew extends a live lease from database time and reports a pending cancellation.
func (q *Queue) Renew(ctx context.Context, claim Claim, lease time.Duration) (time.Time, bool, error) {
	if lease.Microseconds() <= 0 {
		return time.Time{}, false, invalidLease()
	}
	var until time.Time
	var cancelRequested bool
	err := pgx.BeginFunc(ctx, q.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, lockClaim+`
		lease_until = clock_timestamp() + $3::bigint * interval '1 microsecond',
		updated_at = clock_timestamp()`+whereClaim+`
		RETURNING j.lease_until, j.cancel_requested`, claim.Job.ID, claim.Job.Attempts, lease.Microseconds()).Scan(&until, &cancelRequested); err != nil {
			return err
		}
		return recordJobs(ctx, tx, []int64{claim.Job.ID})
	})
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrLeaseLost
	}
	return until, cancelRequested, err
}

func invalidLease() error {
	return api.Error{Code: api.InvalidArgument, Message: "lease must be at least one microsecond"}
}

// LockCheckpoint fences a handler's transaction with its current claim.
func LockCheckpoint(ctx context.Context, tx pgx.Tx, claim Claim) (result json.RawMessage, cancelled bool, err error) {
	err = tx.QueryRow(ctx, `WITH owned AS MATERIALIZED (
 SELECT result,cancel_requested,lease_until FROM jobs WHERE id=$1 AND attempts=$2 AND state='running' FOR UPDATE
 ) SELECT result,cancel_requested FROM owned WHERE lease_until>clock_timestamp()`, claim.Job.ID, claim.Job.Attempts).Scan(&result, &cancelled)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrLeaseLost
	}
	return
}

// RecordCheckpoint publishes progress already saved in the same transaction.
func RecordCheckpoint(ctx context.Context, tx pgx.Tx, claim Claim) error {
	return recordJobs(ctx, tx, []int64{claim.Job.ID})
}

func (q *Queue) UpdateProgress(ctx context.Context, claim Claim, progress float64) error {
	if math.IsNaN(progress) || progress < 0 || progress > 1 {
		return api.Error{Code: api.InvalidArgument, Message: "progress must be between 0 and 1"}
	}
	return q.updateClaim(ctx, claim, `progress = $3,
  updated_at = CASE WHEN j.progress IS DISTINCT FROM $3 THEN clock_timestamp() ELSE j.updated_at END`,
		`old.progress IS DISTINCT FROM new.progress`, progress)
}

// Complete records the result, or acknowledges cancellation if requested.
func (q *Queue) Complete(ctx context.Context, claim Claim, result json.RawMessage) error {
	return q.finish(ctx, claim, api.JobSucceeded, result, nil)
}

// Fail records a terminal failure, or acknowledges cancellation if requested.
func (q *Queue) Fail(ctx context.Context, claim Claim, reason string) error {
	return q.finish(ctx, claim, api.JobFailed, nil, &reason)
}

func (q *Queue) finish(ctx context.Context, claim Claim, state api.JobState, result json.RawMessage, reason *string) error {
	return q.updateClaim(ctx, claim, `
		state = CASE WHEN j.cancel_requested THEN 'cancelled' ELSE $3::text END,
		result = coalesce(CASE WHEN NOT j.cancel_requested THEN $4::jsonb END, j.result),
		error = CASE WHEN NOT j.cancel_requested THEN $5::text END,
		progress = CASE WHEN NOT j.cancel_requested AND $3 = 'succeeded' THEN 1 ELSE j.progress END,
		lease_until = NULL, finished_at = clock_timestamp(), updated_at = clock_timestamp()`, `true`, state, result, reason)
}

func (q *Queue) updateClaim(ctx context.Context, claim Claim, set, changedExpr string, args ...any) error {
	return pgx.BeginFunc(ctx, q.pool, func(tx pgx.Tx) error {
		var changed bool
		err := tx.QueryRow(ctx, lockClaim+set+whereClaim+` RETURNING `+changedExpr, append([]any{claim.Job.ID, claim.Job.Attempts}, args...)...).Scan(&changed)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrLeaseLost
		}
		if err != nil || !changed {
			return err
		}
		return recordJobs(ctx, tx, []int64{claim.Job.ID})
	})
}

// Cancel finishes a queued job immediately and asks a running worker to stop.
// A worker observes the request on renewal; it can acknowledge it by finishing.
// Terminal jobs are unaffected.
func (q *Queue) Cancel(ctx context.Context, id int64) error {
	return pgx.BeginFunc(ctx, q.pool, func(tx pgx.Tx) error {
		return CancelTx(ctx, tx, id)
	})
}

// CancelTx records cancellation in the transaction owned by the caller.
func CancelTx(ctx context.Context, tx pgx.Tx, id int64) error {
	var changed, found bool
	err := tx.QueryRow(ctx, `
		WITH cancelled AS (
			UPDATE jobs SET cancel_requested = true,
				state = CASE WHEN state = 'queued' THEN 'cancelled' ELSE state END,
				finished_at = CASE WHEN state = 'queued' THEN clock_timestamp() ELSE finished_at END,
				updated_at = clock_timestamp()
			WHERE id = $1 AND state IN ('queued', 'running') AND NOT cancel_requested
			RETURNING id
		)
		SELECT EXISTS (SELECT 1 FROM cancelled), EXISTS (SELECT 1 FROM jobs WHERE id = $1)`, id).Scan(&changed, &found)
	if err != nil {
		return err
	}
	if changed {
		return recordJobs(ctx, tx, []int64{id})
	}
	if !found {
		return api.Error{Code: api.NotFound, Message: "job not found"}
	}
	return nil
}

func recordJobs(ctx context.Context, tx pgx.Tx, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	return change.Record(ctx, tx, api.ChangeEvent{Kind: api.ChangeJob, IDs: ids})
}
