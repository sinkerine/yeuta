package client

import (
	"bufio"
	"context"
	"encoding/json"
	"mime"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/sinkerine/yeuta/api"
)

type ConnectionState string

const (
	Connecting   ConnectionState = "connecting"
	Connected    ConnectionState = "connected"
	Reconnecting ConnectionState = "reconnecting"
)

// EventUpdate describes invalidations, not a changelog. Refetch means the
// client connected and must reload all visible data regardless of event kinds.
type EventUpdate struct {
	State                   ConnectionState
	Refetch                 bool
	Remote, Own             bool
	Kinds                   map[api.ChangeKind]bool
	ThumbnailMayHaveChanged bool
}

type EventWatch struct {
	cancel  context.CancelFunc
	done    chan struct{}
	ready   chan struct{}
	mu      sync.Mutex
	pending EventUpdate
}

func (c *Client) WatchEvents(ctx context.Context) *EventWatch {
	return c.watch(ctx, 40*time.Second, 250*time.Millisecond)
}

func (c *Client) watch(ctx context.Context, idle, backoff time.Duration) *EventWatch {
	ctx, cancel := context.WithCancel(ctx)
	w := &EventWatch{cancel: cancel, done: make(chan struct{}), ready: make(chan struct{}, 1)}
	w.publish(func(u *EventUpdate) { u.State = Connecting })
	go func() {
		defer close(w.done)
		defer close(w.ready)
		delay := backoff
		for ctx.Err() == nil {
			c.readEvents(ctx, idle, w, func() { delay = backoff })
			if ctx.Err() != nil {
				return
			}
			w.publish(func(u *EventUpdate) { u.State = Reconnecting })
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			delay = min(2*delay, 10*time.Second)
		}
	}()
	return w
}

// Ready signals that Take can collect an update. It closes when the watch ends.
func (w *EventWatch) Ready() <-chan struct{} { return w.ready }

// Take atomically drains accumulated invalidations, preserving connection state.
// A new event during the resulting refetch queues another notification.
func (w *EventWatch) Take() EventUpdate {
	w.mu.Lock()
	defer w.mu.Unlock()
	update := w.pending
	w.pending = EventUpdate{State: update.State}
	return update
}

func (w *EventWatch) Close() { w.cancel(); <-w.done }

func (w *EventWatch) publish(merge func(*EventUpdate)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	merge(&w.pending)
	select {
	case w.ready <- struct{}{}:
	default:
	}
}

func (c *Client) readEvents(ctx context.Context, idle time.Duration, w *EventWatch, live func()) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	timer := time.AfterFunc(idle, cancel)
	defer timer.Stop()
	res, err := c.request(ctx, "GET", v1+"/events", nil, "", "text/event-stream", -1)
	if err != nil {
		return
	}
	defer func() { _ = res.Body.Close() }()
	contentType, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if res.StatusCode != http.StatusOK || contentType != "text/event-stream" {
		return
	}

	scan := bufio.NewScanner(res.Body)
	var data strings.Builder
	var kind string
	var comment bool
	connected := false
	for scan.Scan() {
		line := scan.Text()
		if line == "" {
			var event api.ChangeEvent
			if kind == "change" {
				if err := json.Unmarshal([]byte(data.String()), &event); err != nil || !knownChange(event.Kind) {
					return
				}
			}
			if comment || event.Kind != "" {
				timer.Reset(idle)
				if !connected {
					connected = true
					w.publish(func(u *EventUpdate) { u.State = Connected; u.Refetch = true })
				} else {
					live()
				}
			}
			if event.Kind != "" {
				w.publish(func(u *EventUpdate) {
					if u.Kinds == nil {
						u.Kinds = make(map[api.ChangeKind]bool)
					}
					u.Kinds[event.Kind] = true
					u.ThumbnailMayHaveChanged = u.ThumbnailMayHaveChanged || thumbnailMayHaveChanged(event)
					if c.Owns(event) {
						u.Own = true
					} else {
						u.Remote = true
					}
				})
			}
			kind, comment = "", false
			data.Reset()
			continue
		}
		if strings.HasPrefix(line, ":") {
			comment = true
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			kind = value
		case "data":
			if data.Len()+len(value)+1 > bufio.MaxScanTokenSize {
				return
			}
			data.WriteString(value)
			data.WriteByte('\n')
		}
	}
}

func knownChange(kind api.ChangeKind) bool {
	switch kind {
	case api.ChangePhoto, api.ChangeEdit, api.ChangeCollection, api.ChangeTag, api.ChangeStack, api.ChangeJob, api.ChangeFolder, api.ChangeEquipment:
		return true
	default:
		return false
	}
}

// Unknown photo fields remain conservative so a newer server can add preview
// invalidations without requiring a simultaneous client upgrade.
func thumbnailMayHaveChanged(event api.ChangeEvent) bool {
	if event.Kind != api.ChangePhoto {
		return false
	}
	for _, field := range event.Fields {
		switch field {
		case "rating", "flag", "color_label", "tags", "revision", "camera_profile_id", "lens_profile_id", "lens_profile_override", "develop_status":
		default:
			return true
		}
	}
	return len(event.Fields) == 0
}
