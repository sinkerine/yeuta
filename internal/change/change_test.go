package change_test

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/change"
	"github.com/sinkerine/yeuta/tests/testdb"
)

func TestRecordSplitsEncodedPayloads(t *testing.T) {
	writer, listener := changeConnections(t)
	ids := make([]int64, 400)
	for i := range ids {
		ids[i] = math.MinInt64 + int64(i)
	}
	for _, fields := range [][]string{{"rating", "label"}, {strings.Repeat("é", 2800), strings.Repeat("\x01", 700)}} {
		event := api.ChangeEvent{Kind: api.ChangePhoto, IDs: ids, ClientID: strings.Repeat("é\"\\", 280), Fields: fields}
		tx, err := writer.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if err := change.Record(t.Context(), tx, event); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(t.Context()); err != nil {
			t.Fatal(err)
		}
		idsByField := map[string][]int64{}
		parts := 0
		for {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			notification, err := listener.WaitForNotification(ctx)
			cancel()
			if err != nil {
				t.Fatal(err)
			}
			if len(notification.Payload) >= 8000 {
				t.Fatalf("payload is %d bytes", len(notification.Payload))
			}
			var part api.ChangeEvent
			if err := json.Unmarshal([]byte(notification.Payload), &part); err != nil {
				t.Fatal(err)
			}
			if part.Kind != event.Kind || part.ClientID != event.ClientID || len(part.IDs) == 0 || len(part.Fields) == 0 {
				t.Fatal("split lost event metadata or IDs")
			}
			parts++
			for _, field := range part.Fields {
				idsByField[field] = append(idsByField[field], part.IDs...)
			}
			complete := true
			for _, field := range fields {
				complete = complete && len(idsByField[field]) >= len(ids)
			}
			if complete {
				break
			}
		}
		if parts < 2 {
			t.Fatal("expected multiple NOTIFY payloads")
		}
		for _, field := range fields {
			if !reflect.DeepEqual(idsByField[field], ids) {
				t.Fatal("split did not preserve IDs on each field in order")
			}
		}
		if len(idsByField) != len(fields) {
			t.Fatal("unexpected fields")
		}
	}
}

func TestRecordRejectsOversizedMetadataBeforeNotify(t *testing.T) {
	writer, listener := changeConnections(t)
	for _, tc := range []struct {
		name            string
		clientID        string
		field           string
		invalidArgument bool
	}{
		{name: "client_id", clientID: strings.Repeat("\x01", 1400), field: "rating", invalidArgument: true},
		{name: "field", field: strings.Repeat("é", 4000)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx, err := writer.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(t.Context()) }()
			event := api.ChangeEvent{Kind: api.ChangePhoto, IDs: []int64{12}, Fields: []string{"rating", tc.field}, ClientID: tc.clientID}
			err = change.Record(t.Context(), tx, event)
			var apiErr api.Error
			if err == nil || errors.As(err, &apiErr) != tc.invalidArgument || (tc.invalidArgument && (apiErr.Code != api.InvalidArgument || !strings.Contains(apiErr.Message, "client_id"))) {
				t.Errorf("unexpected Record error: %v", err)
			}
			// Commit deliberately to detect a partial NOTIFY before validation failed.
			if err := tx.Commit(t.Context()); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
			defer cancel()
			if n, err := listener.WaitForNotification(ctx); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("unexpected notification: %v, %v", n, err)
			}
		})
	}
}

func changeConnections(t *testing.T) (*pgx.Conn, *pgx.Conn) {
	t.Helper()
	dsn := testdb.Open(t)
	connect := func() *pgx.Conn {
		conn, err := pgx.Connect(t.Context(), dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close(context.Background()) })
		return conn
	}
	writer, listener := connect(), connect()
	if _, err := listener.Exec(t.Context(), "LISTEN yeuta_changes"); err != nil {
		t.Fatal(err)
	}
	return writer, listener
}
