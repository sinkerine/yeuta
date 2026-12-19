package mcpserver

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/sinkerine/yeuta/internal/httpapi"
)

func TestMCPBodyDeadlineAndLimitRawTCP(t *testing.T) {
	prevTimeout := httpapi.JSONBodyReadTimeout
	httpapi.JSONBodyReadTimeout = 250 * time.Millisecond
	t.Cleanup(func() { httpapi.JSONBodyReadTimeout = prevTimeout })

	server := newServer()
	addTool(server, "slow_probe", "Sleep longer than the body read deadline.", readOnly, func(ctx context.Context, _ struct{}) (any, error) {
		select {
		case <-time.After(450 * time.Millisecond):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return map[string]bool{"ok": true}, nil
	})
	addTool(server, "fast_probe", "Fast probe.", readOnly, func(_ context.Context, _ struct{}) (any, error) {
		return map[string]bool{"ok": true}, nil
	})

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host := ln.Addr().String()
	httpServer := httpapi.NewServer(host, []string{host}, nil, func(mux *http.ServeMux) {
		mux.Handle("/mcp", streamable(server))
	})
	go func() { _ = httpServer.Serve(ln) }()
	t.Cleanup(func() {
		_ = httpServer.Close()
		_ = ln.Close()
	})

	dial := func(t *testing.T) net.Conn {
		t.Helper()
		conn, err := net.DialTimeout("tcp4", host, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		return conn
	}

	t.Run("stalled_mcp_body_times_out_and_closes_connection", func(t *testing.T) {
		prefix := `{"jsonrpc":"2.0"`
		for _, framing := range []string{"content_length", "chunked"} {
			for _, missing := range []int{100, 200 << 10, 900 << 10} {
				name := fmt.Sprintf("%s_%d_missing", framing, missing)
				t.Run(name, func(t *testing.T) {
					conn := dial(t)
					_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
					start := time.Now()
					total := len(prefix) + missing
					var err error
					if framing == "content_length" {
						_, err = fmt.Fprintf(conn, "POST /mcp HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nAccept: application/json, text/event-stream\r\nContent-Length: %d\r\n\r\n%s", host, total, prefix)
					} else {
						_, err = fmt.Fprintf(conn, "POST /mcp HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nAccept: application/json, text/event-stream\r\nTransfer-Encoding: chunked\r\n\r\n%x\r\n%s", host, total, prefix)
					}
					if err != nil {
						t.Fatal(err)
					}
					reader := bufio.NewReader(conn)
					resp, err := http.ReadResponse(reader, nil)
					if err != nil {
						t.Fatalf("expected timeout response on /mcp (%s), got: %v", name, err)
					}
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
					if resp.StatusCode != http.StatusBadRequest || time.Since(start) > 2*time.Second {
						t.Fatalf("stalled /mcp (%s): status=%d elapsed=%v", name, resp.StatusCode, time.Since(start))
					}
					if _, err := reader.ReadByte(); !errors.Is(err, io.EOF) {
						t.Fatalf("stalled /mcp (%s): expected server to close connection (EOF), got %v after %v", name, err, time.Since(start))
					}
				})
			}
		}
	})

	t.Run("oversized_mcp_body_returns_413", func(t *testing.T) {
		conn := dial(t)
		base := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
		body := base + strings.Repeat(" ", httpapi.MaxJSONBodyBytes-len(base)+1)
		_, err := fmt.Fprintf(conn, "POST /mcp HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nAccept: application/json, text/event-stream\r\nContent-Length: %d\r\n\r\n%s", host, len(body), body)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Fatalf("oversized /mcp: status=%d, want 413", resp.StatusCode)
		}
	})

	t.Run("second_mcp_request_on_same_connection_after_slow_tool", func(t *testing.T) {
		conn := dial(t)
		reader := bufio.NewReader(conn)
		req1 := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"slow_probe","arguments":{}}}`
		_, err := fmt.Fprintf(conn, "POST /mcp HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nAccept: application/json, text/event-stream\r\nContent-Length: %d\r\n\r\n%s", host, len(req1), req1)
		if err != nil {
			t.Fatal(err)
		}
		resp1, err := http.ReadResponse(reader, nil)
		if err != nil {
			t.Fatalf("slow /mcp read: %v", err)
		}
		body1, _ := io.ReadAll(resp1.Body)
		_ = resp1.Body.Close()
		if resp1.StatusCode != http.StatusOK || !strings.Contains(string(body1), `"ok":true`) {
			t.Fatalf("slow /mcp: status=%d body=%s", resp1.StatusCode, body1)
		}

		req2 := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"fast_probe","arguments":{}}}`
		_, err = fmt.Fprintf(conn, "POST /mcp HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nAccept: application/json, text/event-stream\r\nContent-Length: %d\r\n\r\n%s", host, len(req2), req2)
		if err != nil {
			t.Fatalf("second /mcp write: %v", err)
		}
		resp2, err := http.ReadResponse(reader, nil)
		if err != nil {
			t.Fatalf("second /mcp read: %v", err)
		}
		body2, _ := io.ReadAll(resp2.Body)
		_ = resp2.Body.Close()
		if resp2.StatusCode != http.StatusOK || !strings.Contains(string(body2), `"ok":true`) {
			t.Fatalf("second /mcp: status=%d body=%s", resp2.StatusCode, body2)
		}
	})
}
