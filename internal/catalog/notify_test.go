package catalog

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/sinkerine/yeuta/tests/testdb"
)

func TestChangeListenerDisconnectsSlowSubscriber(t *testing.T) {
	dsn := testdb.Open(t)
	listener, err := StartChangeListener(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(listener.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	slow, err := listener.Subscribe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer slow.Close()
	fast, err := listener.Subscribe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer fast.Close()
	writer, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Close(context.Background()) }()
	for i := 0; i <= changeBufferSize; i++ {
		if _, err := writer.Exec(ctx, "SELECT pg_notify('yeuta_changes', 'test')"); err != nil {
			t.Fatal(err)
		}
		select {
		case <-fast.Events():
		case <-ctx.Done():
			t.Fatal("fast subscriber stalled")
		}
	}
	select {
	case <-slow.Done():
	case <-ctx.Done():
		t.Fatal("slow subscriber was not disconnected")
	}
	select {
	case <-fast.Done():
		t.Fatal("fast subscriber was disconnected")
	default:
	}
	listener.Close()
	select {
	case <-fast.Done():
	default:
		t.Fatal("Close returned before subscribers disconnected")
	}
	var connections int
	if err := writer.QueryRow(ctx, "SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid() AND query = 'LISTEN yeuta_changes'").Scan(&connections); err != nil {
		t.Fatal(err)
	}
	if connections != 0 {
		t.Fatalf("Close left %d LISTEN connections open", connections)
	}
}
