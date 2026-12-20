package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestWorkRenewsAndStopsOnCancellationOrLostLease(t *testing.T) {
	for _, action := range []string{"cancel", "lease lost", "shutdown"} {
		t.Run(action, func(t *testing.T) {
			q, pool, _ := openQueue(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if _, err := q.Enqueue(ctx, "other", 100, json.RawMessage(`{}`)); err != nil {
				t.Fatal(err)
			}
			id, err := q.Enqueue(ctx, "scan", 0, json.RawMessage(`{}`))
			if err != nil {
				t.Fatal(err)
			}
			entered, stopped, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
			go func() {
				done <- q.Work(ctx, "scan", 300*time.Millisecond, func(work context.Context, _ json.RawMessage) error {
					close(entered)
					<-work.Done()
					close(stopped)
					return work.Err()
				})
			}()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("scan worker did not start")
			}
			defer func() {
				cancel()
				if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
					t.Error(err)
				}
			}()
			var original time.Time
			if err := pool.QueryRow(ctx, `SELECT lease_until FROM jobs WHERE id=$1`, id).Scan(&original); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(5 * time.Second)
			for {
				var active time.Time
				var attempts int
				if err := pool.QueryRow(ctx, `SELECT lease_until,attempts FROM jobs WHERE id=$1`, id).Scan(&active, &attempts); err != nil {
					t.Fatal(err)
				}
				if attempts != 1 {
					t.Fatal("lost a live job")
				}
				if active.After(original) {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("worker did not renew lease")
				}
				time.Sleep(10 * time.Millisecond)
			}
			switch action {
			case "cancel":
				if err := q.Cancel(ctx, id); err != nil {
					t.Fatal(err)
				}
			case "lease lost":
				if _, err := pool.Exec(ctx, `UPDATE jobs SET attempts=3 WHERE id=$1`, id); err != nil {
					t.Fatal(err)
				}
			case "shutdown":
				cancel()
			}
			select {
			case <-stopped:
			case <-time.After(5 * time.Second):
				t.Fatal("work did not stop")
			}
			if action == "shutdown" {
				var state string
				if err := pool.QueryRow(t.Context(), `SELECT state FROM jobs WHERE id=$1`, id).Scan(&state); err != nil || state != "running" {
					t.Fatalf("interrupted job = %s, %v; want running until its lease expires", state, err)
				}
			}
		})
	}
}
