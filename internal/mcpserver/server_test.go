package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/httpapi"
)

func TestStreamableHTTP(t *testing.T) {
	for _, version := range []string{"2026-07-28", "2025-11-25"} {
		t.Run(version, func(t *testing.T) {
			started, stopped := make(chan struct{}), make(chan struct{})
			server := newServer()
			addTool(server, "probe", "Probe transport.", readOnly, func(ctx context.Context, req struct {
				Mode string `json:"mode"`
			}) (any, error) {
				switch req.Mode {
				case "error":
					return nil, api.Error{Code: api.Conflict, Message: "stale", Details: map[string]int{"current": 92}}
				case "wait":
					close(started)
					<-ctx.Done()
					close(stopped)
					return nil, ctx.Err()
				}
				return map[string]int{"value": 41}, nil
			})
			handler := httpapi.NewServer("", []string{"agent.example"}, []string{"https://agent.example"}, func(mux *http.ServeMux) { mux.Handle("/mcp", streamable(server)) })
			httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Mcp-Session-Id") != "" {
					t.Error("unexpected request session ID")
				}
				r.Host = "agent.example"
				r.Header.Set("Origin", "https://agent.example")
				handler.ServeHTTP(w, r)
				if w.Header().Get("Mcp-Session-Id") != "" {
					t.Error("unexpected reply session ID")
				}
			}))
			defer httpServer.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
			session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: httpServer.URL + "/mcp", DisableStandaloneSSE: true}, &mcp.ClientSessionOptions{ProtocolVersion: version})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = session.Close() }()
			if got := session.InitializeResult().ProtocolVersion; got != version {
				t.Fatalf("version = %s", got)
			}
			tools, err := session.ListTools(ctx, nil)
			if err != nil || len(tools.Tools) != 1 || tools.Tools[0].Name != "probe" {
				t.Fatalf("list = %+v, %v", tools, err)
			}
			for _, tc := range []struct {
				mode, want string
				isError    bool
			}{{"ok", `{"value":41}`, false}, {"error", `{"error":{"code":"conflict","details":{"current":92},"message":"stale"}}`, true}} {
				got, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "probe", Arguments: map[string]string{"mode": tc.mode}})
				if err != nil {
					t.Fatal(err)
				}
				if got.IsError != tc.isError || wireJSON(t, got.StructuredContent) != tc.want {
					t.Fatalf("call %s = %+v", tc.mode, got)
				}
			}
			callCtx, abort := context.WithCancel(ctx)
			defer abort()
			done := make(chan error, 1)
			go func() {
				_, err := session.CallTool(callCtx, &mcp.CallToolParams{Name: "probe", Arguments: map[string]string{"mode": "wait"}})
				done <- err
			}()
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal("call did not start")
			}
			abort()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal("client call did not cancel")
			}
			select {
			case <-stopped:
			case <-ctx.Done():
				t.Fatal("server call did not cancel")
			}
		})
	}
}

func wireJSON(t *testing.T, value any) string {
	t.Helper()
	body, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestToolSchemaAndValidation(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux, nil, nil, nil)
	server := httptest.NewServer(mux)
	defer server.Close()
	client, err := mcp.NewClient(&mcp.Implementation{Name: "schema-test", Version: "1"}, nil).Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: server.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	tools, err := client.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) != 21 {
		t.Fatalf("tools = %d", len(tools.Tools))
	}
	for _, test := range []struct {
		tool, key string
		args      map[string]any
	}{
		{"update_photos", "client_name", map[string]any{"target": map[string]any{"photo_ids": []int64{12}}}},
		{"update_photos", "client_id", map[string]any{"client_name": "agent", "client_id": "desktop-client", "target": map[string]any{"photo_ids": []int64{12}}}},
		{"update_photos", "source", map[string]any{"client_name": "agent", "source": "desktop", "target": map[string]any{"photo_ids": []int64{12}}}},
		{"search_photos", "unexpected", map[string]any{"filter": map[string]any{"version": api.FilterVersion, "unexpected": true}}},
	} {
		result, err := client.CallTool(t.Context(), &mcp.CallToolParams{Name: test.tool, Arguments: test.args})
		if err != nil || !result.IsError || !strings.Contains(wireJSON(t, result.StructuredContent), test.key) {
			t.Fatalf("call %s: %+v, %v", test.tool, result, err)
		}
	}
}

func TestStreamableHTTPGateAndSize(t *testing.T) {
	handler := httpapi.NewServer("", []string{"mcp.example"}, []string{"https://mcp.example"}, func(mux *http.ServeMux) {
		mux.Handle("/mcp", streamable(newServer()))
	})
	for _, tc := range []struct {
		host, origin, body string
		want               int
	}{
		{"foreign.example", "", `{}`, http.StatusForbidden},
		{"mcp.example", "https://foreign.example", `{}`, http.StatusForbidden},
		{"mcp.example", "", strings.Repeat(" ", 1<<20) + `{}`, http.StatusRequestEntityTooLarge},
	} {
		req := httptest.NewRequest("POST", "http://"+tc.host+"/mcp", strings.NewReader(tc.body))
		req.ContentLength = -1
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, req)
		if recorder.Code != tc.want {
			t.Fatalf("%s %s: %d, want %d; %s", tc.host, tc.origin, recorder.Code, tc.want, recorder.Body.String())
		}
	}
}

func TestStreamableHTTPShutdownDrainsCalls(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	server := newServer()
	addTool(server, "drain", "Wait for shutdown to start.", readOnly, func(ctx context.Context, _ struct{}) (any, error) {
		close(started)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
			return map[string]int{"completed": 63}, nil
		}
	})
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	requireNoError(t, err)
	authority := listener.Addr().String()
	handler := httpapi.NewServer("", []string{authority}, nil, func(mux *http.ServeMux) { mux.Handle("/mcp", streamable(server)) })
	serving := make(chan error, 1)
	go func() { serving <- handler.Serve(listener) }()
	defer func() {
		_ = handler.Close()
		if err := <-serving; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	}()
	client, err := mcp.NewClient(&mcp.Implementation{Name: "drain", Version: "1"}, nil).Connect(ctx, &mcp.StreamableClientTransport{Endpoint: "http://" + authority + "/mcp"}, nil)
	requireNoError(t, err)
	defer func() { _ = client.Close() }()
	callDone := make(chan error, 1)
	go func() {
		got, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "drain"})
		if err == nil {
			var body []byte
			body, err = json.Marshal(got.StructuredContent)
			if err == nil && (got.IsError || string(body) != `{"completed":63}`) {
				err = fmt.Errorf("unexpected drain result: %v", got.StructuredContent)
			}
		}
		callDone <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	shutdown := make(chan error, 1)
	go func() { shutdown <- handler.Shutdown(ctx) }()
	for {
		socket, err := net.DialTimeout("tcp4", authority, 50*time.Millisecond)
		if err != nil {
			break
		}
		_ = socket.Close()
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(5 * time.Millisecond):
		}
	}
	select {
	case err := <-shutdown:
		t.Fatalf("shutdown completed before call: %v", err)
	default:
	}
	unblock()
	requireNoError(t, <-callDone)
	requireNoError(t, <-shutdown)
}

func TestToolErrorsRedactInternalFailures(t *testing.T) {
	for _, err := range []error{errors.New(`SQL SELECT private FROM secret; /outside/library/private; password=example-secret`), &os.PathError{Op: "stat", Path: "/outside/library/private", Err: os.ErrPermission}} {
		result := toolError(err)
		if !result.IsError || wireJSON(t, result.StructuredContent) != `{"error":{"code":"unavailable","message":"request could not be completed","details":null}}` || strings.Contains(result.Content[0].(*mcp.TextContent).Text, "private") {
			t.Fatalf("unsafe tool result: %+v", result)
		}
	}
}

func TestUploadBaseUsesAllowedOriginForValidatedHost(t *testing.T) {
	req := httptest.NewRequest("POST", "http://mcp.example:8443/mcp", nil)
	req.Header.Set("Origin", "https://ui.example")
	req.Header.Set("X-Forwarded-Host", "outside.example")
	req.Header.Set("X-Forwarded-Proto", "http")
	origins := []string{"https://ui.example", "https://mcp.example:8443"}
	if got := uploadBase(req, origins).String(); got != "https://mcp.example:8443" {
		t.Fatal(got)
	}
	req.Header.Del("Origin")
	if got := uploadBase(req, origins).String(); got != "https://mcp.example:8443" {
		t.Fatal(got)
	}
	req.Header.Set("Origin", "https://mcp.example:8443")
	if got := uploadBase(req, append([]string{"http://mcp.example:8443"}, origins...)).String(); got != "https://mcp.example:8443" {
		t.Fatal(got)
	}
}

// Mutation MCP-02: skip rejecting blank whitespace-only client_name in MCP tool calls.
func TestAddToolRejectsWhitespaceClientNameBeforeHandler(t *testing.T) {
	called := false
	server := newServer()
	addTool(server, "write_probe", "Probe write validation.", write, func(_ context.Context, req struct {
		ClientName string `json:"client_name"`
	}) (any, error) {
		called = true
		return map[string]string{"client_name": req.ClientName}, nil
	})
	httpSrv := httptest.NewServer(streamable(server))
	t.Cleanup(httpSrv.Close)

	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: httpSrv.URL, HTTPClient: httpSrv.Client()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })

	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "write_probe",
		Arguments: map[string]any{"client_name": "   \t  "},
	})
	if err != nil {
		t.Fatalf("CallTool transport err: %v", err)
	}
	if !res.IsError || called {
		t.Fatalf("whitespace client_name: isError=%v called=%v structured=%+v", res.IsError, called, res.StructuredContent)
	}
	if got := wireJSON(t, res.StructuredContent); !strings.Contains(got, `"code":"invalid_argument"`) {
		t.Fatalf("unexpected error payload: %s", got)
	}
}
