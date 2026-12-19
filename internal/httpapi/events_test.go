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
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/client"
	"github.com/sinkerine/yeuta/internal/app"
	"github.com/sinkerine/yeuta/internal/catalog"
	"github.com/sinkerine/yeuta/internal/change"
	"github.com/sinkerine/yeuta/internal/equipment"
	"github.com/sinkerine/yeuta/internal/host"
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

func TestFolderAndEquipmentEventsOverSSE(t *testing.T) {
	dsn := testdb.Open(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := catalog.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	rootDir := t.TempDir()
	subDir := filepath.Join(rootDir, "trip")
	if err := os.Mkdir(subDir, 0700); err != nil {
		t.Fatal(err)
	}
	files, err := catalog.NewServerFiles(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if err := files.SyncRoots(ctx, []catalog.RootConfig{{Name: "photos", Path: rootDir}}); err != nil {
		t.Fatal(err)
	}
	var rootID int64
	if err := pool.QueryRow(ctx, `SELECT id FROM library_roots WHERE name='photos'`).Scan(&rootID); err != nil {
		t.Fatal(err)
	}
	var photoID int64
	if err := pool.QueryRow(ctx, `INSERT INTO photos(quick_key,camera_make,camera_model,develop_status) VALUES(decode(repeat('11',32),'hex'),'SONY','X1','no_profile') RETURNING id`).Scan(&photoID); err != nil {
		t.Fatal(err)
	}

	equipmentDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(equipmentDir, "cameras"), 0700); err != nil {
		t.Fatal(err)
	}
	profiles, err := equipment.Reload(equipmentDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	library := app.NewLibrary(pool, map[string]string{"photos": rootDir}, equipmentDir, t.TempDir(), equipment.NewActiveProfiles(profiles), func(host.FileKey) (*os.File, error) { return nil, os.ErrNotExist }, nil)

	changes, err := catalog.StartChangeListener(ctx, dsn+"&application_name=yeuta-folder-equip-sse-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(changes.Close)

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	srv := NewServer(addr, []string{addr}, nil, func(mux *http.ServeMux) {
		RegisterLibrary(mux, library)
		RegisterEvents(mux, changes)
	})
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
	})

	httpClient := &http.Client{}
	t.Cleanup(httpClient.CloseIdleConnections)
	sseReq, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/api/v1/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	sseResp, err := httpClient.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sseResp.Body.Close() })
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("SSE status = %d", sseResp.StatusCode)
	}
	reader := bufio.NewReader(sseResp.Body)
	if line, err := reader.ReadString('\n'); err != nil || !strings.HasPrefix(line, ":") {
		t.Fatalf("initial SSE comment: %q, %v", line, err)
	}
	if line, err := reader.ReadString('\n'); err != nil || line != "\n" {
		t.Fatalf("initial SSE delimiter: %q, %v", line, err)
	}

	readEvent := func() api.ChangeEvent {
		t.Helper()
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatalf("read SSE event: %v", err)
			}
			if data, ok := strings.CutPrefix(line, "data: "); ok {
				var ev api.ChangeEvent
				if err := json.Unmarshal([]byte(strings.TrimSpace(data)), &ev); err != nil {
					t.Fatalf("unmarshal SSE event %q: %v", data, err)
				}
				return ev
			}
		}
	}

	post := func(path, body string, wantStatus int) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/api/v1"+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != wantStatus {
			raw, _ := io.ReadAll(resp.Body)
			t.Fatalf("POST %s: status=%d want=%d body=%s", path, resp.StatusCode, wantStatus, raw)
		}
	}

	// Item 11: assert folder SSE event after watch, unwatch, and rescan.
	for _, action := range []string{"watch", "unwatch", "rescan"} {
		post("/folders/update", `{"client_id":"folder-client","client_name":"SSE test","folder":{"root":"photos","path":"trip"},"action":"`+action+`"}`, http.StatusOK)
		var folderEvent api.ChangeEvent
		for {
			ev := readEvent()
			if ev.Kind == api.ChangeJob {
				continue // watch/unwatch/rescan also enqueue a scan job
			}
			folderEvent = ev
			break
		}
		if folderEvent.Kind != api.ChangeFolder || !slices.Equal(folderEvent.IDs, []int64{rootID}) || !slices.Equal(folderEvent.Fields, []string{"watched"}) || folderEvent.ClientID != "folder-client" {
			t.Fatalf("action %s folder event = %+v, want kind=folder ids=[%d] fields=[watched] client_id=folder-client", action, folderEvent, rootID)
		}
	}

	// Item 9: reload_equipment emits photo rematch event (when photos change) + one equipment event with client_id.
	profilePath := filepath.Join(equipmentDir, "cameras", "x1.toml")
	if err := os.WriteFile(profilePath, []byte("id = \"x1\"\nversion = 1\nenabled = true\nraw_extensions = [\"arw\"]\n[match]\nmake = \"SONY\"\nmodel = \"X1\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	reloadBody := `{"client_id":"equip-client","client_name":"SSE test","change_id":"99990000-0000-4000-8000-000000000001"}`
	post("/equipment/reload", reloadBody, http.StatusOK)
	var sawPhoto, sawEquip bool
	for !sawPhoto || !sawEquip {
		ev := readEvent()
		switch ev.Kind {
		case api.ChangePhoto:
			if !slices.Equal(ev.IDs, []int64{photoID}) {
				t.Fatalf("rematch photo event = %+v, want photo %d", ev, photoID)
			}
			sawPhoto = true
		case api.ChangeEquipment:
			if ev.ClientID != "equip-client" || len(ev.IDs) != 0 {
				t.Fatalf("equipment event = %+v, want empty ids and client_id=equip-client", ev)
			}
			sawEquip = true
		}
	}

	// Replay with the same change_id must NOT emit another equipment event.
	post("/equipment/reload", reloadBody, http.StatusOK)
	// Failed reload (blank client_name) must NOT emit an equipment event.
	post("/equipment/reload", `{"client_id":"equip-client","client_name":""}`, http.StatusBadRequest)
	// Failed reload (unreadable equipment directory) must NOT emit an equipment event.
	if err := os.RemoveAll(equipmentDir); err != nil {
		t.Fatal(err)
	}
	post("/equipment/reload", `{"client_id":"equip-client","client_name":"SSE test"}`, http.StatusServiceUnavailable)

	// Record a sentinel event directly in PostgreSQL and confirm no equipment event arrived before it.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := change.Record(ctx, tx, api.ChangeEvent{Kind: api.ChangeTag, IDs: []int64{999}, ClientID: "sentinel"}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	for {
		ev := readEvent()
		if ev.Kind == api.ChangeEquipment {
			t.Fatalf("unexpected equipment event after replay/failure: %+v", ev)
		}
		if ev.Kind == api.ChangeTag && ev.ClientID == "sentinel" {
			break
		}
	}
}
