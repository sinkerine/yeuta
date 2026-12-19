package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/catalog"
	"github.com/sinkerine/yeuta/tests/testdb"
)

func openQueue(t *testing.T) (*Queue, *pgxpool.Pool, string) {
	t.Helper()
	dsn := testdb.Open(t)
	pool := openPool(t, dsn)
	if err := catalog.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	return NewQueue(pool), pool, dsn
}

func openPool(t *testing.T, dsn string) *pgxpool.Pool {
	t.Helper()
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func enqueue(t *testing.T, queue *Queue, priority int) int64 {
	t.Helper()
	id, err := queue.Enqueue(t.Context(), "scan", priority, json.RawMessage(`{"folder_id":1}`))
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func claim(t *testing.T, queue *Queue, id int64, attempt int) Claim {
	t.Helper()
	got, err := queue.Claim(t.Context(), time.Minute)
	if err != nil || got.Job.ID != id || got.Job.Attempts != attempt || got.Job.State != api.JobRunning || string(got.Input) != `{"folder_id": 1}` {
		t.Fatalf("claim = %+v (%s), %v; want job %d attempt %d", got, got.Input, err, id, attempt)
	}
	return got
}

func noClaim(t *testing.T, queue *Queue) {
	t.Helper()
	if got, err := queue.Claim(t.Context(), time.Minute); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("claim = %+v, %v; want no job", got, err)
	}
}

func expire(t *testing.T, pool *pgxpool.Pool, id int64) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `UPDATE jobs SET lease_until = clock_timestamp() - interval '1 second' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
}

func TestQueueLeaseRetryAndRestart(t *testing.T) {
	queue, pool, dsn := openQueue(t)
	id := enqueue(t, queue, 0)
	first := claim(t, queue, id, 1)
	pool.Close()
	pool = openPool(t, dsn)
	queue = NewQueue(pool)
	noClaim(t, queue)
	leaseUntil, pending, err := queue.Renew(t.Context(), first, 2*time.Minute)
	if err != nil || pending || !leaseUntil.After(first.LeaseUntil) {
		t.Fatalf("renew = %v, %v, %v; previous lease %v", leaseUntil, pending, err, first.LeaseUntil)
	}
	if err := queue.UpdateProgress(t.Context(), first, 0.5); err != nil {
		t.Fatal(err)
	}
	assertStale := func() {
		t.Helper()
		_, _, renewErr := queue.Renew(t.Context(), first, time.Minute)
		for operation, err := range map[string]error{
			"renew":    renewErr,
			"progress": queue.UpdateProgress(t.Context(), first, 0.9),
			"complete": queue.Complete(t.Context(), first, nil),
			"fail":     queue.Fail(t.Context(), first, "stale worker"),
		} {
			if !errors.Is(err, ErrLeaseLost) {
				t.Errorf("%s = %v; want ErrLeaseLost", operation, err)
			}
		}
	}
	expire(t, pool, id)
	assertStale()
	second := claim(t, queue, id, 2)
	assertStale()
	if second.Job.Progress != 0 {
		t.Fatalf("retry progress = %v; want 0", second.Job.Progress)
	}
	expire(t, pool, id)
	claim(t, queue, id, 3)
	expire(t, pool, id)
	noClaim(t, queue)
	var state api.JobState
	var reason string
	var attempts int
	if err := pool.QueryRow(t.Context(), `SELECT state, error, attempts FROM jobs WHERE id = $1`, id).Scan(&state, &reason, &attempts); err != nil {
		t.Fatal(err)
	}
	if state != api.JobFailed || reason == "" || attempts != 3 {
		t.Fatalf("after expiry: state %q, reason %q, attempts %d", state, reason, attempts)
	}
}

func TestQueueCancellation(t *testing.T) {
	queue, pool, _ := openQueue(t)
	queued := enqueue(t, queue, 0)
	running := enqueue(t, queue, 0)
	abandoned := enqueue(t, queue, 0)
	if err := queue.Cancel(t.Context(), queued); err != nil {
		t.Fatal(err)
	}
	active := claim(t, queue, running, 1)
	claim(t, queue, abandoned, 1)
	for _, id := range []int64{running, abandoned} {
		if err := queue.Cancel(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	if _, pending, err := queue.Renew(t.Context(), active, time.Minute); err != nil || !pending {
		t.Fatalf("running cancellation pending = %v, %v", pending, err)
	}
	if err := queue.Complete(t.Context(), active, json.RawMessage(`{"done":true}`)); err != nil {
		t.Fatal(err)
	}
	expire(t, pool, abandoned)
	noClaim(t, queue)
	for _, id := range []int64{queued, running, abandoned} {
		var state api.JobState
		var requested, clean bool
		if err := pool.QueryRow(t.Context(), `SELECT state, cancel_requested, result IS NULL AND lease_until IS NULL AND finished_at IS NOT NULL FROM jobs WHERE id = $1`, id).Scan(&state, &requested, &clean); err != nil {
			t.Fatal(err)
		}
		if state != api.JobCancelled || !requested || !clean {
			t.Errorf("job %d: state %q, requested %v, clean terminal state %v", id, state, requested, clean)
		}
	}
}

func TestQueuePriorityAndSkipLocked(t *testing.T) {
	queue, pool, _ := openQueue(t)
	low := enqueue(t, queue, -1)
	highFirst := enqueue(t, queue, 2)
	highSecond := enqueue(t, queue, 2)
	locked := enqueue(t, queue, 3)
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	if _, err := tx.Exec(t.Context(), `SELECT id FROM jobs WHERE id = $1 FOR UPDATE`, locked); err != nil {
		t.Fatal(err)
	}
	// Bound this failure mode if Claim waits on the locked row instead of skipping it.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	first, err := queue.Claim(ctx, time.Minute)
	if err != nil || first.Job.ID != highFirst {
		t.Fatalf("first claim = %d, %v; want %d", first.Job.ID, err, highFirst)
	}
	claim(t, queue, highSecond, 1)
	claim(t, queue, low, 1)
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	last := claim(t, queue, locked, 1)
	if err := queue.Complete(t.Context(), first, json.RawMessage(`{"done":true}`)); err != nil {
		t.Fatal(err)
	}
	if err := queue.Fail(t.Context(), last, "scan failed"); err != nil {
		t.Fatal(err)
	}
	var succeeded, failed bool
	if err := pool.QueryRow(t.Context(), `SELECT state = 'succeeded' AND progress = 1 AND result = '{"done":true}'::jsonb FROM jobs WHERE id = $1`, highFirst).Scan(&succeeded); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(), `SELECT state = 'failed' AND error = 'scan failed' FROM jobs WHERE id = $1`, locked).Scan(&failed); err != nil {
		t.Fatal(err)
	}
	if !succeeded || !failed {
		t.Fatalf("terminal success and failure records: %v, %v", succeeded, failed)
	}
}

func TestQueueRepeatedProgressDoesNotChangeJob(t *testing.T) {
	queue, pool, _ := openQueue(t)
	id := enqueue(t, queue, 0)
	active := claim(t, queue, id, 1)
	if _, err := pool.Exec(t.Context(), `UPDATE jobs SET updated_at=created_at WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if err := queue.UpdateProgress(t.Context(), active, 0); err != nil {
		t.Fatal(err)
	}
	var unchanged bool
	if err := pool.QueryRow(t.Context(), `SELECT updated_at=created_at FROM jobs WHERE id=$1`, id).Scan(&unchanged); err != nil || !unchanged {
		t.Fatalf("repeated progress changed timestamp: unchanged=%v err=%v", unchanged, err)
	}
}

func TestEnqueueOnce(t *testing.T) {
	queue, _, dsn := openQueue(t)
	ctx := t.Context()
	inputs := []json.RawMessage{json.RawMessage(`{"a":1.00,"b":2}`), json.RawMessage(`{"b":2,"a":1}`)}
	type outcome struct {
		id      int64
		created bool
		err     error
	}
	results := make(chan outcome, 12)
	for i := range cap(results) {
		go func() {
			id, created, err := queue.EnqueueOnce(ctx, "scan", 0, inputs[i%2])
			results <- outcome{id, created, err}
		}()
	}
	var id int64
	var created int
	for range cap(results) {
		r := <-results
		if id == 0 {
			id = r.id
		}
		if r.err != nil || r.id != id || id == 0 {
			t.Fatalf("enqueue = %+v; want id %d", r, id)
		}
		if r.created {
			created++
		}
	}
	if created != 1 {
		t.Fatalf("created %d jobs", created)
	}
	restarted := NewQueue(openPool(t, dsn))
	check := func(wantCreated bool) {
		t.Helper()
		got, created, err := restarted.EnqueueOnce(ctx, "scan", 0, inputs[1])
		if err != nil || created != wantCreated || (got != id) != wantCreated {
			t.Fatalf("enqueue = %d, %v, %v; initial id %d; want created=%v", got, created, err, id, wantCreated)
		}
	}
	check(false)
	claimed, err := restarted.Claim(ctx, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	check(false)
	if err := restarted.Complete(ctx, claimed, nil); err != nil {
		t.Fatal(err)
	}
	check(true)
}

// Mutation JOB-02: drop attempts=$2 fencing check in LockCheckpoint.
func TestLockCheckpointFencesStaleAttempt(t *testing.T) {
	queue, pool, _ := openQueue(t)
	ctx := t.Context()
	id := enqueue(t, queue, 0)
	attempt1 := claim(t, queue, id, 1)
	expire(t, pool, id)
	attempt2 := claim(t, queue, id, 2)

	// Stale attempt 1 must be fenced with ErrLeaseLost even while attempt 2 holds a live lease.
	tx1, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = LockCheckpoint(ctx, tx1, attempt1)
	_ = tx1.Rollback(ctx)
	if !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("LockCheckpoint(stale attempt 1) err = %v, want ErrLeaseLost", err)
	}

	// Active attempt 2 must succeed.
	tx2, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx2.Rollback(ctx) }()
	if _, cancelled, err := LockCheckpoint(ctx, tx2, attempt2); err != nil || cancelled {
		t.Fatalf("LockCheckpoint(active attempt 2) = cancelled=%v err=%v, want false, nil", cancelled, err)
	}
}
