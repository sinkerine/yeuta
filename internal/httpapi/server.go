// Package httpapi serves Yeuta's HTTP endpoints behind a common trust boundary.
package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/sinkerine/yeuta/api"
)

const MaxJSONBodyBytes = 1 << 20

// JSONBodyReadTimeout bounds how long a JSON request body may take to arrive
// on HTTP API and /mcp POST routes. Never applied to PUT uploads or SSE.
var JSONBodyReadTimeout = 15 * time.Second

type Server struct {
	http *http.Server
}

// NewServer lets feature files register routes on one mux. The same outer
// Host and Origin checks apply to all routes, including mux-generated replies.
func NewServer(addr string, hosts, origins []string, register func(*http.ServeMux)) *Server {
	mux := http.NewServeMux()
	if register != nil {
		register(mux)
	}
	return &Server{http: &http.Server{
		Addr:              addr,
		Handler:           checkHostAndOrigin(hosts, origins, mux),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       2 * time.Minute,
		// Do not impose whole-request deadlines on uploads or event streams.
	}}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.http.Handler.ServeHTTP(w, r) }

func (s *Server) Serve(listener net.Listener) error { return s.http.Serve(listener) }

func (s *Server) ListenAndServe() error { return s.http.ListenAndServe() }

// Shutdown stops accepting connections and waits for active requests to finish.
func (s *Server) Shutdown(ctx context.Context) error { return s.http.Shutdown(ctx) }

// ReadJSONBody reads a bounded JSON request body under a per-request read
// deadline and clears the deadline only after a complete read so that slow
// handlers and kept-alive connections are not affected while stalled or
// incomplete bodies cannot keep the connection open during net/http cleanup.
func ReadJSONBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	controller := http.NewResponseController(w)
	deadlineSet := false
	if JSONBodyReadTimeout > 0 {
		if err := controller.SetReadDeadline(time.Now().Add(JSONBodyReadTimeout)); err == nil {
			deadlineSet = true
		}
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxJSONBodyBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return nil, api.Error{Code: api.TooMany, Message: fmt.Sprintf("request body exceeds %d bytes", tooLarge.Limit)}
		}
		var netErr net.Error
		if errors.Is(err, os.ErrDeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
			w.Header().Set("Connection", "close")
			return nil, api.Error{Code: api.InvalidArgument, Message: "request body read timed out"}
		}
		return nil, api.Error{Code: api.InvalidArgument, Message: "invalid JSON: " + err.Error()}
	}
	if deadlineSet {
		_ = controller.SetReadDeadline(time.Time{})
	}
	return body, nil
}

func decodeJSON(w http.ResponseWriter, r *http.Request, target any) error {
	body, err := ReadJSONBody(w, r)
	if err != nil {
		return err
	}
	// Reject duplicate keys at every depth while keeping v1 decoding semantics
	// (field-name case, unknown fields, null, large integers, and field-named errors).
	syntax := jsontext.NewDecoder(bytes.NewReader(body))
	if err := syntax.SkipValue(); err != nil {
		return api.Error{Code: api.InvalidArgument, Message: "invalid JSON: " + err.Error()}
	}
	if _, err := syntax.ReadToken(); !errors.Is(err, io.EOF) {
		return api.Error{Code: api.InvalidArgument, Message: "expected a single JSON value"}
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return api.Error{Code: api.InvalidArgument, Message: "invalid JSON: " + err.Error()}
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return api.Error{Code: api.InvalidArgument, Message: "expected a single JSON value"}
	}
	return nil
}

func writeError(w http.ResponseWriter, err api.Error) {
	status := http.StatusInternalServerError
	switch err.Code {
	case api.InvalidArgument:
		status = http.StatusBadRequest
	case api.ForbiddenOrigin:
		status = http.StatusForbidden
	case api.NotFound:
		status = http.StatusNotFound
	case api.Unavailable:
		status = http.StatusConflict
	case api.Conflict:
		status = http.StatusConflict
	case api.TooMany:
		status = http.StatusRequestEntityTooLarge
	case api.StorageFull:
		status = http.StatusInsufficientStorage
	}
	writeErrorStatus(w, status, err)
}

func writeErrorStatus(w http.ResponseWriter, status int, err api.Error) {
	body, encodeErr := json.Marshal(api.ErrorResponse{Error: err})
	if encodeErr != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// Close aborts active HTTP connections if the graceful drain deadline elapsed.
func (s *Server) Close() error { return s.http.Close() }
