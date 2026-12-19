package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sinkerine/yeuta/api"
)

func TestErrorEnvelope(t *testing.T) {
	for _, code := range []api.ErrorCode{api.InvalidArgument, api.ForbiddenOrigin, api.NotFound, api.Conflict, api.Unavailable, api.TooMany, api.StorageFull} {
		t.Run(string(code), func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(409)
				_, _ = fmt.Fprintf(w, `{"error":{"code":%q,"message":"changed elsewhere","details":{"current":{"revision":9007199254740993},"count":27}}}`, code)
			}))
			defer s.Close()
			c, err := New(s.URL, "Unit", "desktop", nil)
			if err != nil {
				t.Fatal(err)
			}
			_, err = c.ListTags(t.Context())
			var reply api.Error
			if !errors.As(err, &reply) || reply.Code != code || reply.Message != "changed elsewhere" {
				t.Fatalf("error = %#v", err)
			}
			details := reply.Details.(map[string]any)
			if details["count"] != json.Number("27") || details["current"].(map[string]any)["revision"] != json.Number("9007199254740993") {
				t.Fatalf("details = %#v", details)
			}
		})
	}
}

func TestWriteRetriesSameChange(t *testing.T) {
	type attempt struct {
		request api.UpdateTagRequest
		source  string
		path    string
	}
	attempts := make(chan attempt, 4)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request api.UpdateTagRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		attempts <- attempt{request, r.Header.Get(api.HTTPSourceHeader), r.URL.Path}
		if len(attempts) == 1 {
			panic(http.ErrAbortHandler)
		}
		_, _ = io.WriteString(w, `{"count":11}`)
	}))
	defer s.Close()
	c, err := New(s.URL, "Test desktop", "desktop", nil)
	if err != nil {
		t.Fatal(err)
	}
	r, err := c.UpdateTag(t.Context(), api.UpdateTagRequest{TagID: 35, Name: "Trees"})
	if err != nil || r.Count != 11 {
		t.Fatalf("result %+v, error %v", r, err)
	}
	first, second := <-attempts, <-attempts
	if first != second || first.request.ChangeID == "" || first.request.ClientID != c.ID() || first.request.ClientName != "Test desktop" || first.request.TagID != 35 || first.request.Name != "Trees" || first.source != "desktop" || first.path != "/api/v1/tags/update" {
		t.Fatalf("attempts: %+v / %+v", first, second)
	}
}

func TestEventWatchHeartbeatReconnect(t *testing.T) {
	var connections atomic.Int32
	send := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		connections.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, ": connected\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			return
		case <-send:
			_, _ = io.WriteString(w, "event: change\ndata: {\"kind\":\"photo\",\"ids\":[79]}\n\n")
			w.(http.Flusher).Flush()
		}
		<-r.Context().Done()
	}))
	defer s.Close()
	c, err := New(s.URL, "Test", "web", nil)
	if err != nil {
		t.Fatal(err)
	}
	sub := c.watch(t.Context(), 250*time.Millisecond, 10*time.Millisecond)
	defer sub.Close()
	until := time.After(4 * time.Second)
	next := func(match func(EventUpdate) bool) EventUpdate {
		t.Helper()
		for {
			select {
			case <-sub.Ready():
				if u := sub.Take(); match(u) {
					return u
				}
			case <-until:
				t.Fatal("timed out waiting for SSE update")
			}
		}
	}
	next(func(u EventUpdate) bool { return u.State == Connected && u.Refetch })
	// Consume the first invalidation, then simulate a second event during refetch.
	send <- struct{}{}
	next(func(u EventUpdate) bool { return u.Remote })
	next(func(u EventUpdate) bool { return u.State == Reconnecting })
	next(func(u EventUpdate) bool { return u.State == Connected && u.Refetch })
	if connections.Load() < 2 {
		t.Fatal("no new HTTP connection")
	}
}

func TestMalformedEventReconnectsAndOwnEventsCoalesce(t *testing.T) {
	var attempts atomic.Int32
	release := make(chan struct{})
	var clientID atomic.Value
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if attempts.Add(1) == 1 {
			_, _ = io.WriteString(w, "event: change\ndata: {not JSON}\n\n")
		} else {
			_, _ = fmt.Fprintf(w, "event: change\ndata: {\"kind\":\"tag\",\"ids\":[41],\"client_id\":%q}\n\nevent: change\ndata: {\"kind\":\"photo\",\"ids\":[93],\"client_id\":\"another-client\"}\n\n", clientID.Load())
		}
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer s.Close()
	defer close(release)
	c, err := New(s.URL, "Test", "web", nil)
	if err != nil {
		t.Fatal(err)
	}
	clientID.Store(c.ID())
	watch := c.watch(t.Context(), time.Second, 10*time.Millisecond)
	defer watch.Close()
	deadline := time.After(3 * time.Second)
	seenOwn, seenRemote, refetchAfterMalformed := false, false, false
	for !seenOwn || !seenRemote || !refetchAfterMalformed {
		select {
		case <-watch.Ready():
			got := watch.Take()
			if attempts.Load() > 1 && got.Refetch && got.State == Connected {
				refetchAfterMalformed = true
			}
			if got.Own && got.Kinds[api.ChangeTag] {
				seenOwn = true
			}
			if got.Remote && got.Kinds[api.ChangePhoto] {
				seenRemote = true
			}
		case <-deadline:
			t.Fatalf("attempts=%d own=%v remote=%v reconnect=%v", attempts.Load(), seenOwn, seenRemote, refetchAfterMalformed)
		}
	}
}

func TestThumbnailHintSurvivesCoalescingAndDrains(t *testing.T) {
	for _, tc := range []struct {
		name, changes string
		want          bool
	}{
		{"metadata", `{"kind":"photo","fields":["rating","flag","color_label","tags","revision","lens_profile_id"]}`, false},
		{"availability", `{"kind":"photo","fields":["availability"]}`, true},
		{"unknown field", `{"kind":"photo","fields":["future_field"]}`, true},
		{"no fields", `{"kind":"photo"}`, true},
		{"non-photo", `{"kind":"edit","fields":["content_hash"]}`, false},
		{"mixed burst", `{"kind":"photo","fields":["content_hash"]}` + "\n" + `{"kind":"photo","fields":["rating"]}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stream strings.Builder
			for _, change := range strings.Split(tc.changes, "\n") {
				stream.WriteString("event: change\ndata: " + change + "\n\n")
			}
			c, err := New("http://127.0.0.1", "Test", "web", &http.Client{Transport: testEventTransport(stream.String())})
			if err != nil {
				t.Fatal(err)
			}
			w := &EventWatch{ready: make(chan struct{}, 1)}
			c.readEvents(t.Context(), time.Second, w, func() {})
			if got := w.Take(); got.ThumbnailMayHaveChanged != tc.want || len(got.Kinds) != 1 {
				t.Fatalf("unexpected coalesced update: %+v", got)
			}
			if next := w.Take(); next.ThumbnailMayHaveChanged || len(next.Kinds) != 0 {
				t.Fatalf("Take did not drain thumbnail hint: %+v", next)
			}
		})
	}
}

type testEventTransport string

func (transport testEventTransport) RoundTrip(_ *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(string(transport)))}, nil
}

// Mutation CLI-04: skip upload ticket path validation in validateUploadTicket.
func TestValidateUploadTicketRejectsInvalidPaths(t *testing.T) {
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	c, err := New(srv.URL, "Test", "desktop", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	badTickets := []string{
		"",
		"/api/v1/uploads/",
		"/api/v1/uploads/.",
		"/api/v1/uploads/..",
		"/api/v1/uploads/a/b",
		"/api/v1/uploads/a?x=1",
		"/api/v1/uploads/a#frag",
		"/api/v1/uploads/a%2fb",
		"/api/v1/uploads/a\\b",
		"/api/v1/photos/1",
	}
	for _, ticket := range badTickets {
		if err := validateUploadTicket(ticket); err == nil {
			t.Errorf("validateUploadTicket(%q) = nil, want error", ticket)
		}
		if _, err := c.PutUpload(t.Context(), ticket, strings.NewReader("data"), 4); err == nil {
			t.Errorf("PutUpload(%q) = nil, want error", ticket)
		}
	}
	if requests != 0 {
		t.Fatalf("invalid upload tickets sent %d HTTP requests, want 0", requests)
	}
}
