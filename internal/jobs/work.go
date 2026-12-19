package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/sinkerine/yeuta/internal/dbdiag"
)

// Work reserves one worker slot for kind, so a backlog in another job type
// cannot consume it. Each handler must stop promptly when its context ends.
func (q *Queue) Work(ctx context.Context, kind string, lease time.Duration, handle func(context.Context, json.RawMessage) error) error {
	return q.WorkClaims(ctx, kind, lease, func(ctx context.Context, claim Claim) error { return handle(ctx, claim.Input) })
}

// WorkClaims reserves a worker slot and exposes the claim to checkpointed handlers.
func (q *Queue) WorkClaims(ctx context.Context, kind string, lease time.Duration, handle func(context.Context, Claim) error) error {
	interval := lease / 3
	if interval.Microseconds() <= 0 {
		return invalidLease()
	}
	var backoff time.Duration
	for ctx.Err() == nil {
		claim, err := q.claimByType(ctx, lease, &kind)
		if err == nil {
			backoff = 0
			if ctx.Err() == nil {
				q.runClaim(ctx, claim, lease, interval, handle)
			}
			continue
		}
		pause := 100 * time.Millisecond
		if ctx.Err() == nil && !errors.Is(err, pgx.ErrNoRows) {
			if backoff == 0 {
				slog.Warn("could not claim job", "type", kind, "error", dbdiag.Cause(err))
			}
			backoff = min(4*time.Second, max(250*time.Millisecond, 2*backoff))
			pause = backoff
		} else {
			backoff = 0
		}
		timer := time.NewTimer(pause)
		select {
		case <-ctx.Done():
		case <-timer.C:
		}
		timer.Stop()
	}
	return nil
}

func (q *Queue) runClaim(ctx context.Context, claim Claim, lease, interval time.Duration, handle func(context.Context, Claim) error) {
	work, cancelWork := context.WithCancel(ctx)
	defer cancelWork()
	workDone := make(chan struct{})
	renewed := make(chan error, 1)
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-work.Done():
				renewed <- work.Err()
				return
			case <-workDone:
				renewed <- nil
				return
			case <-ticker.C:
				renewal, cancel := context.WithTimeout(work, interval)
				_, cancelled, err := q.Renew(renewal, claim, lease)
				cancel()
				if err != nil || cancelled {
					cancelWork()
					renewed <- err // A requested cancellation is still an owned claim.
					return
				}
			}
		}
	}()
	err := handle(work, claim)
	close(workDone)
	if leaseErr := <-renewed; leaseErr != nil || ctx.Err() != nil {
		if leaseErr != nil && ctx.Err() == nil && !errors.Is(leaseErr, ErrLeaseLost) {
			slog.Warn("could not renew job lease", "id", claim.Job.ID, "error", dbdiag.Cause(leaseErr))
		}
		return
	}
	if err != nil {
		slog.Warn("job failed", "id", claim.Job.ID, "type", claim.Job.Type, "error", dbdiag.Cause(err))
		err = q.Fail(ctx, claim, "job work did not complete")
	} else {
		err = q.Complete(ctx, claim, nil)
	}
	if err != nil && ctx.Err() == nil && !errors.Is(err, ErrLeaseLost) {
		slog.Warn("could not finalize job", "id", claim.Job.ID, "type", claim.Job.Type, "error", dbdiag.Cause(err))
	}
}
