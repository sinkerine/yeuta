package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/client"
	"github.com/sinkerine/yeuta/internal/catalog"
	"github.com/sinkerine/yeuta/internal/change"
	"github.com/sinkerine/yeuta/tests/testdb"
)

func TestEventsDeliveryReconnectAndShutdown(t *testing.T) {
	dsn := testdb.Open(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	changes, err := catalog.StartChangeListener(ctx, dsn+"&application_name=yeuta-events-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(changes.Close)
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close(context.Background()) })
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host := listener.Addr().String()
	handlerExits := make(chan struct{}, 4)
	server := NewServer(host, []string{host}, []string{"https://allowed.example"}, func(mux *http.ServeMux) {
		events := http.NewServeMux()
		RegisterEvents(events, changes)
		mux.Handle("GET /api/v1/events", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() { handlerExits <- struct{}{} }()
			events.ServeHTTP(w, r)
		}))
	})
	exited := make(chan error, 1)
	go func() { exited <- server.Serve(listener) }()
	t.Cleanup(func() { _ = listener.Close() })
	client := &http.Client{}
	t.Cleanup(client.CloseIdleConnections)
	url := "http://" + host + "/api/v1/events"
	for _, header := range []string{"Host", "Origin"} {
		request := httptest.NewRequest(http.MethodGet, url, nil)
		if header == "Host" {
			request.Host = "denied.example"
		} else {
			request.Header.Set("Origin", "https://denied.example")
		}
		result := httptest.NewRecorder()
		server.ServeHTTP(result, request)
		if result.Code != http.StatusForbidden {
			t.Fatalf("untrusted %s: status %d", header, result.Code)
		}
	}
	open := func() (*http.Response, *bufio.Reader, context.CancelFunc) {
		t.Helper()
		requestCtx, stop := context.WithCancel(ctx)
		t.Cleanup(stop)
		request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = response.Body.Close() })
		if response.StatusCode != http.StatusOK || response.Header.Get("Content-Type") != "text/event-stream" {
			t.Fatalf("unexpected SSE response: %s %v", response.Status, response.Header)
		}
		reader := bufio.NewReader(response.Body)
		if line, err := reader.ReadString('\n'); err != nil || !strings.HasPrefix(line, ":") {
			t.Fatalf("initial SSE comment: %q, %v", line, err)
		}
		if line, err := reader.ReadString('\n'); err != nil || line != "\n" {
			t.Fatalf("initial SSE delimiter: %q, %v", line, err)
		}
		return response, reader, stop
	}
	write := func(id int64, commit bool) {
		t.Helper()
		tx, err := db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		event := api.ChangeEvent{Kind: api.ChangePhoto, IDs: []int64{id}, ClientID: "client", Fields: []string{"rating"}}
		if err := change.Record(ctx, tx, event); err != nil {
			t.Fatal(err)
		}
		if commit {
			// PostgreSQL may coalesce these identical hints in one transaction.
			if err := change.Record(ctx, tx, event); err != nil {
				t.Fatal(err)
			}
			err = tx.Commit(ctx)
		} else {
			err = tx.Rollback(ctx)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	read := func(reader *bufio.Reader) api.ChangeEvent {
		t.Helper()
		line, err := reader.ReadString('\n')
		if err != nil || line != "event: change\n" {
			t.Fatalf("event line: %q, %v", line, err)
		}
		line, err = reader.ReadString('\n')
		payload, ok := strings.CutPrefix(line, "data: ")
		if err != nil || !ok {
			t.Fatalf("data line: %q, %v", line, err)
		}
		var event api.ChangeEvent
		if err := json.Unmarshal([]byte(payload), &event); err != nil {
			t.Fatal(err)
		}
		if line, err := reader.ReadString('\n'); err != nil || line != "\n" {
			t.Fatalf("event delimiter: %q, %v", line, err)
		}
		return event
	}
	readID := func(reader *bufio.Reader, want int64) {
		t.Helper()
		event := read(reader)
		if event.Kind != api.ChangePhoto || len(event.IDs) != 1 || event.IDs[0] != want || event.ClientID != "client" || len(event.Fields) != 1 || event.Fields[0] != "rating" {
			t.Fatalf("wrong event: %+v", event)
		}
	}
	eof := func(reader *bufio.Reader) {
		t.Helper()
		if line, err := reader.ReadString('\n'); !errors.Is(err, io.EOF) || line != "" {
			t.Fatalf("expected stream EOF, got %q, %v", line, err)
		}
	}
	first, reader1, disconnect := open()
	_, reader2, _ := open()
	write(10, false)
	write(11, true)
	readID(reader1, 11)
	readID(reader2, 11)
	disconnect()
	if _, err := io.ReadAll(first.Body); !errors.Is(err, context.Canceled) {
		t.Fatalf("client disconnect: %v", err)
	}
	select {
	case <-handlerExits:
	case <-ctx.Done():
		t.Fatal("handler did not return after client disconnect")
	}
	_, reader3, _ := open()
	write(12, true)
	readID(reader2, 12)
	readID(reader3, 12)
	var pid int
	if err := db.QueryRow(ctx, "SELECT pid FROM pg_stat_activity WHERE application_name = 'yeuta-events-test'").Scan(&pid); err != nil {
		t.Fatal(err)
	}
	var killed bool
	if err := db.QueryRow(ctx, "SELECT pg_terminate_backend($1)", pid).Scan(&killed); err != nil || !killed {
		t.Fatalf("terminate LISTEN backend: %v, %v", killed, err)
	}
	eof(reader2)
	eof(reader3)
	write(13, true) // No replay of changes while clients are away.
	_, reader4, _ := open()
	write(14, true)
	readID(reader4, 14)
	ids := make([]int64, 3000)
	for i := range ids {
		ids[i] = int64(i + 1)
	}
	if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return change.Record(ctx, tx, api.ChangeEvent{Kind: api.ChangePhoto, IDs: ids})
	}); err != nil {
		t.Fatal(err)
	}
	var delivered []int64
	for len(delivered) < len(ids) {
		part := read(reader4)
		if len(part.IDs) == 0 || len(part.IDs) == len(ids) {
			t.Fatal("expected non-empty parts of the large batch")
		}
		delivered = append(delivered, part.IDs...)
	}
	if !slices.Equal(delivered, ids) {
		t.Fatal("SSE did not deliver the full ordered batch")
	}
	changes.Close()
	if err := server.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	eof(reader4)
	if err := <-exited; !errors.Is(err, http.ErrServerClosed) {
		t.Fatalf("serve exit: %v", err)
	}
}

func TestEventsHeartbeat(t *testing.T) {
	changes, err := catalog.StartChangeListener(t.Context(), testdb.Open(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(changes.Close)
	server := httptest.NewServer(serveEvents(changes, 10*time.Millisecond))
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	reader := bufio.NewReader(response.Body)
	for range 2 {
		if line, err := reader.ReadString('\n'); err != nil || !strings.HasPrefix(line, ":") {
			t.Fatalf("heartbeat: %q, %v", line, err)
		}
		if line, err := reader.ReadString('\n'); err != nil || line != "\n" {
			t.Fatalf("heartbeat delimiter: %q, %v", line, err)
		}
	}
}

func TestClientRefetchAfterEventServerRestart(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	changeListener, err := catalog.StartChangeListener(ctx, testdb.Open(t))
	if err != nil {
		t.Fatal(err)
	}
	defer changeListener.Close()
	start := func(addr string) (*Server, string, <-chan error) {
		t.Helper()
		listener, err := net.Listen("tcp4", addr)
		if err != nil {
			t.Fatal(err)
		}
		host := listener.Addr().String()
		server := NewServer(host, []string{host}, nil, func(m *http.ServeMux) { RegisterEvents(m, changeListener) })
		done := make(chan error, 1)
		go func() { done <- server.Serve(listener) }()
		t.Cleanup(func() { _ = server.Close() })
		return server, host, done
	}
	server, address, stopped := start("127.0.0.1:0")
	c, err := client.New("http://"+address, "Restart test", "desktop", nil)
	if err != nil {
		t.Fatal(err)
	}
	watch := c.WatchEvents(ctx)
	defer watch.Close()
	expect := func(state client.ConnectionState, refetch bool) {
		t.Helper()
		for {
			select {
			case <-ctx.Done():
				t.Fatalf("timed out waiting for %s, refetch %v", state, refetch)
			case _, ok := <-watch.Ready():
				if !ok {
					t.Fatal("watch ended")
				}
				update := watch.Take()
				if update.State == state {
					if update.Refetch != refetch {
						t.Fatalf("unexpected update %+v", update)
					}
					return
				}
			}
		}
	}
	expect(client.Connected, true)
	if err = server.Close(); err != nil {
		t.Fatal(err)
	}
	if err = <-stopped; !errors.Is(err, http.ErrServerClosed) {
		t.Fatal(err)
	}
	expect(client.Reconnecting, false)
	start(address)
	expect(client.Connected, true)
}
