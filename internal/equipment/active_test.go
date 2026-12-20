package equipment

import (
	"errors"
	"testing"
	"time"
)

func TestActiveProfilesCoordinatesPublicationWithReload(t *testing.T) {
	current, next := &Profiles{}, &Profiles{}
	active := NewActiveProfiles(current)
	snapshot, release := active.Acquire()
	released := false
	defer func() {
		if !released {
			release()
		}
	}()
	entered, finished := make(chan struct{}), make(chan error, 1)
	go func() { finished <- active.Replace(next, func() error { close(entered); return nil }) }()
	select {
	case <-entered:
		t.Fatal("reload started re-matching while old-snapshot ingest could still publish")
	case <-time.After(20 * time.Millisecond):
	}
	if snapshot != current || active.Snapshot() != current {
		t.Fatal("old snapshot not retained before re-match")
	}
	release()
	released = true
	if err := <-finished; err != nil || active.Snapshot() != next {
		t.Fatalf("replacement not published: %v", err)
	}
	failure := errors.New("rematch failed")
	if err := active.Replace(current, func() error { return failure }); !errors.Is(err, failure) || active.Snapshot() != next {
		t.Fatalf("failed replacement discarded last committed snapshot: %v", err)
	}
}
