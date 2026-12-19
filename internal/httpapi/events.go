package httpapi

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/catalog"
)

const (
	eventHeartbeatInterval = 15 * time.Second
	eventWriteTimeout      = 5 * time.Second
)

// RegisterEvents attaches SSE to the shared mux, behind its Host and Origin checks.
func RegisterEvents(mux *http.ServeMux, changes *catalog.ChangeListener) {
	mux.Handle("GET /api/v1/events", serveEvents(changes, eventHeartbeatInterval))
}

func serveEvents(changes *catalog.ChangeListener, heartbeat time.Duration) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		subscribeCtx, cancel := context.WithTimeout(ctx, time.Second)
		subscription, err := changes.Subscribe(subscribeCtx)
		cancel()
		if err != nil {
			if ctx.Err() == nil {
				writeErrorStatus(w, http.StatusServiceUnavailable, api.Error{Code: api.Unavailable, Message: "catalog event listener is reconnecting"})
			}
			return
		}
		defer subscription.Close()

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		controller := http.NewResponseController(w)
		write := func(frame string) error {
			// A client that stops reading must not strand an HTTP handler or prevent
			// shutdown from draining. Only the write itself has a deadline.
			if err := controller.SetWriteDeadline(time.Now().Add(eventWriteTimeout)); err != nil {
				return err
			}
			if _, err := io.WriteString(w, frame); err != nil {
				return err
			}
			if err := controller.Flush(); err != nil {
				return err
			}
			return controller.SetWriteDeadline(time.Time{})
		}
		if err := write(": connected\n\n"); err != nil {
			return
		}
		ticker := time.NewTicker(heartbeat)
		defer ticker.Stop()

		for {
			// Prefer termination over draining a queued backlog after invalidation.
			select {
			case <-ctx.Done():
				return
			case <-subscription.Done():
				return
			default:
			}
			select {
			case <-ctx.Done():
				return
			case <-subscription.Done():
				return
			case payload := <-subscription.Events():
				if err := write("event: change\ndata: " + payload + "\n\n"); err != nil {
					return
				}
			case <-ticker.C:
				if err := write(": heartbeat\n\n"); err != nil {
					return
				}
			}
		}
	}
}
