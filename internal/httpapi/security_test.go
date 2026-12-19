package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sinkerine/yeuta/api"
)

func TestServerHostAndOrigin(t *testing.T) {
	const allowedHost = "localhost:8484"
	const allowedOrigin = "http://localhost:8484"
	paths := []string{"/api/photos", "/events", "/upload", "/mcp", "/assets/app.js"}
	server := NewServer(allowedHost, []string{allowedHost}, []string{allowedOrigin}, func(mux *http.ServeMux) {
		for _, path := range paths {
			mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			})
		}
	})
	cases := []struct {
		name    string
		host    string
		origins []string
		allow   bool
	}{
		{"allowed", allowedHost, []string{allowedOrigin}, true},
		{"no origin", allowedHost, nil, true},
		{"missing host", "", nil, false},
		{"foreign host", "foreign.example", []string{allowedOrigin}, false},
		{"other port", "localhost:80", nil, false},
		{"foreign origin", allowedHost, []string{"https://foreign.example"}, false},
		{"opaque origin", allowedHost, []string{"null"}, false},
		{"empty origin", allowedHost, []string{""}, false},
		{"repeated allowed origins", allowedHost, []string{allowedOrigin, allowedOrigin}, false},
		{"repeated mixed origins", allowedHost, []string{allowedOrigin, "https://foreign.example"}, false},
		{"comma separated origins", allowedHost, []string{allowedOrigin + ", https://foreign.example"}, false},
	}
	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodOptions} {
		for _, path := range append(paths, "/unregistered") {
			for _, tc := range cases {
				t.Run(method+path+"/"+tc.name, func(t *testing.T) {
					r := httptest.NewRequest(method, path, nil)
					r.Host = tc.host
					// Do not trust forwarding information in place of Request.Host.
					r.Header.Set("X-Forwarded-Host", allowedHost)
					for _, origin := range tc.origins {
						r.Header.Add("Origin", origin)
					}
					w := httptest.NewRecorder()
					server.ServeHTTP(w, r)
					if tc.allow {
						want := http.StatusNoContent
						if path == "/unregistered" {
							want = http.StatusNotFound
						}
						if w.Code != want {
							t.Fatalf("status %d; want %d", w.Code, want)
						}
						return
					}
					if w.Code != http.StatusForbidden || w.Header().Get("Content-Type") != "application/json" {
						t.Fatalf("status %d, content type %q; want 403 JSON", w.Code, w.Header().Get("Content-Type"))
					}
					var body api.ErrorResponse
					if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Error.Code != api.ForbiddenOrigin || body.Error.Message == "" || !strings.Contains(w.Body.String(), `"details":null`) {
						t.Fatalf("invalid rejection envelope %s: %v", w.Body.String(), err)
					}
				})
			}
		}
	}
}

func TestDecodeJSON(t *testing.T) {
	for _, tc := range []struct {
		body string
		ok   bool
	}{
		{`{"value":3} `, true},
		{`{"extra":3}`, false},
		{`{"value":3} {}`, false},
		{`{"value":3} x`, false},
		{`{"value":`, false},
		{``, false},
	} {
		t.Run(tc.body, func(t *testing.T) {
			var target struct {
				Value int `json:"value"`
			}
			err := decodeJSON(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body)), &target)
			if tc.ok {
				if err != nil || target.Value != 3 {
					t.Fatalf("decoded %+v, %v; want value 3", target, err)
				}
				return
			}
			var invalid api.Error
			if !errors.As(err, &invalid) || invalid.Code != api.InvalidArgument {
				t.Fatalf("error %v; want invalid_argument", err)
			}
		})
	}
}

func TestWriteError(t *testing.T) {
	for code, status := range map[api.ErrorCode]int{
		api.InvalidArgument: http.StatusBadRequest,
		api.ForbiddenOrigin: http.StatusForbidden,
		api.NotFound:        http.StatusNotFound,
		api.Conflict:        http.StatusConflict,
		api.Unavailable:     http.StatusConflict,
		api.TooMany:         http.StatusRequestEntityTooLarge,
		api.StorageFull:     http.StatusInsufficientStorage,
	} {
		w := httptest.NewRecorder()
		writeError(w, api.Error{Code: code, Message: "message", Details: "details"})
		var body api.ErrorResponse
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != status || body.Error.Code != code || body.Error.Message != "message" || body.Error.Details != "details" {
			t.Errorf("%s: status %d, body %s, decode error %v", code, w.Code, w.Body.String(), err)
		}
	}
}

func TestServerStreamsAndShutdown(t *testing.T) {
	const host = "localhost:8484"
	active := make(chan struct{})
	shuttingDown := make(chan struct{})
	server := NewServer("127.0.0.1:0", []string{host}, nil, func(mux *http.ServeMux) {
		mux.HandleFunc("GET /events", func(w http.ResponseWriter, r *http.Request) {
			close(active)
			select {
			case <-shuttingDown:
				w.WriteHeader(http.StatusNoContent)
			case <-r.Context().Done():
				t.Error("shutdown cancelled an active request")
			}
		})
	})
	if server.http.ReadHeaderTimeout <= 0 || server.http.IdleTimeout <= 0 || server.http.ReadTimeout != 0 || server.http.WriteTimeout != 0 {
		t.Fatalf("want bounded header/idle timeouts without deadlines on streaming bodies; got %v, %v, %v, %v", server.http.ReadHeaderTimeout, server.http.IdleTimeout, server.http.ReadTimeout, server.http.WriteTimeout)
	}
	listener, err := net.Listen("tcp", server.http.Addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	server.http.RegisterOnShutdown(func() { close(shuttingDown) })
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+listener.Addr().String()+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host
	client := &http.Client{Transport: &http.Transport{}}
	t.Cleanup(client.CloseIdleConnections)
	responded := make(chan int, 1)
	go func() {
		resp, err := client.Do(req)
		if err != nil {
			t.Error(err)
			responded <- 0
			return
		}
		defer func() { _ = resp.Body.Close() }()
		responded <- resp.StatusCode
	}()
	select {
	case <-active:
	case <-ctx.Done():
		t.Fatal("request did not reach server")
	}
	if err := server.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if got := <-responded; got != http.StatusNoContent {
		t.Fatalf("in-flight response status = %d; want 204", got)
	}
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		t.Fatalf("Serve = %v; want http.ErrServerClosed", err)
	}
}

// Mutation API-02: remove explicit rejection of opaque "null" Origin.
func TestOpaqueNullOriginRejectedEvenWhenAllowlisted(t *testing.T) {
	called := false
	server := NewServer("", []string{"localhost:8484"}, []string{"null", "https://localhost:8484"}, func(mux *http.ServeMux) {
		mux.HandleFunc("GET /probe", func(w http.ResponseWriter, _ *http.Request) {
			called = true
			w.WriteHeader(http.StatusOK)
		})
	})
	req := httptest.NewRequest(http.MethodGet, "http://localhost:8484/probe", nil)
	req.Host = "localhost:8484"
	req.Header.Set("Origin", "null")
	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, req)
	var body api.ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error response: %v (body=%q)", err, rec.Body.String())
	}
	if rec.Code != http.StatusForbidden || body.Error.Code != api.ForbiddenOrigin || called {
		t.Fatalf("Origin: null with null allowlisted: status=%d code=%s called=%v, want 403 forbidden_origin called=false", rec.Code, body.Error.Code, called)
	}
}
