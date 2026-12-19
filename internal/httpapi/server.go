// Package httpapi serves Yeuta's HTTP endpoints behind a common trust boundary.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/sinkerine/yeuta/api"
)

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

func decodeJSON(r *http.Request, target any) error {
	decoder := json.NewDecoder(r.Body)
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
		status = http.StatusServiceUnavailable
	case api.Conflict:
		status = http.StatusConflict
	case api.TooMany:
		status = http.StatusRequestEntityTooLarge
	case api.StorageFull:
		status = http.StatusInsufficientStorage
	}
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
