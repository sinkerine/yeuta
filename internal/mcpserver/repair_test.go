package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sinkerine/yeuta/api"
)

type diagnosticLog struct {
	mu   sync.Mutex
	body bytes.Buffer
}

func (l *diagnosticLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.body.Write(p)
}

func (l *diagnosticLog) take() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	text := l.body.String()
	l.body.Reset()
	return text
}

func TestToolFailureDiagnostic(t *testing.T) {
	var log diagnosticLog
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	const private = "postgres://test-user:secret@invalid.example/catalog"
	failure := &pgconn.PgError{Code: "42P01", Message: private, Detail: "private arguments"}
	server := newServer()
	addTool(server, "probe_diagnostic", "Exercise tool diagnostics.", readOnly, func(_ context.Context, req struct {
		Mode string `json:"mode"`
	}) (any, error) {
		switch req.Mode {
		case "expected":
			return nil, api.Error{Code: api.NotFound, Message: "tag not found"}
		case "cancelled":
			return nil, context.Canceled
		default:
			return nil, failure
		}
	})
	httpServer := httptest.NewServer(streamable(server))
	defer httpServer.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "diagnostics", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: httpServer.URL}, nil)
	requireNoError(t, err)
	defer func() { _ = session.Close() }()
	call := func(mode string) *mcp.CallToolResult {
		t.Helper()
		result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "probe_diagnostic", Arguments: map[string]any{"mode": mode}})
		requireNoError(t, err)
		return result
	}
	result := call("private request argument")
	if !result.IsError || wireJSON(t, result.StructuredContent) != `{"error":{"code":"unavailable","details":null,"message":"request could not be completed"}}` {
		t.Fatal(result)
	}
	text := log.take()
	for _, part := range []string{`"tool":"probe_diagnostic"`, "42P01"} {
		if !strings.Contains(text, part) {
			t.Fatalf("diagnostic missing %s: %s", part, text)
		}
	}
	for _, part := range []string{private, "test-user", "secret", "private arguments", "private request argument"} {
		if strings.Contains(text, part) {
			t.Fatalf("private detail in log: %s", text)
		}
	}
	for _, mode := range []string{"expected", "cancelled"} {
		if !call(mode).IsError {
			t.Fatal(mode)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	reportToolError(ctx, "probe_diagnostic", failure)
	if text := log.take(); text != "" {
		t.Fatalf("known error or cancellation was logged: %s", text)
	}
}

func TestActionSchemaBranches(t *testing.T) {
	for _, tc := range []struct {
		name           string
		schema         *jsonschema.Schema
		valid, invalid []string
	}{
		{"tag", inputSchema[api.UpdateTagRequest](), []string{`{"action":"rename","tag_id":1,"name":"New","client_name":"agent"}`, `{"action":"merge","tag_id":1,"destination_id":2,"client_name":"agent"}`, `{"action":"delete","tag_id":1,"dry_run":true,"client_name":"agent"}`}, []string{`{"action":"merge","tag_id":1,"client_name":"agent"}`, `{"action":"delete","tag_id":1,"name":"New","client_name":"agent"}`}},
		{"collection", inputSchema[updateCollectionArgs](), []string{`{"action":"create","kind":"smart","filter":{"version":1,"text":{"query":"one"}},"name":"New","client_name":"agent"}`, `{"action":"remove","collection_id":1,"base_revision":0,"photo_ids":[1],"client_name":"agent"}`}, []string{`{"action":"create","name":"New","client_name":"agent"}`, `{"action":"create","kind":"manual","name":"New","filter":{"version":1},"client_name":"agent"}`, `{"action":"remove","collection_id":1,"base_revision":0,"target":{"photo_ids":[1]},"client_name":"agent"}`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resolved, err := tc.schema.Resolve(nil)
			requireNoError(t, err)
			for _, valid := range []bool{true, false} {
				inputs := tc.invalid
				if valid {
					inputs = tc.valid
				}
				for _, input := range inputs {
					var value any
					requireNoError(t, json.Unmarshal([]byte(input), &value))
					if err := resolved.Validate(value); (err == nil) != valid {
						t.Errorf("validate %s: %v", input, err)
					}
				}
			}
		})
	}
}
