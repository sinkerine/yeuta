package catalog

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/sinkerine/yeuta/internal/change"
	"github.com/sinkerine/yeuta/internal/dbdiag"
)

const (
	changeBufferSize     = 32
	changeReconnectDelay = 250 * time.Millisecond
	changeConnectTimeout = 5 * time.Second
)

// ChangeListener owns one dedicated LISTEN connection and fans committed hints
// out to local subscribers. A connection gap invalidates every subscription.
type ChangeListener struct {
	ctx     context.Context
	cancel  context.CancelFunc
	stopped chan struct{}

	mu           sync.Mutex
	reconnecting chan struct{} // non-nil until LISTEN is restored
	subscribers  map[*ChangeSubscription]struct{}
}

// StartChangeListener establishes LISTEN before returning. Start it once per
// process and call Close before draining the HTTP server.
func StartChangeListener(ctx context.Context, dsn string) (*ChangeListener, error) {
	conn, err := listenForChanges(ctx, dsn)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	listener := &ChangeListener{
		ctx: ctx, cancel: cancel, stopped: make(chan struct{}),
		subscribers: make(map[*ChangeSubscription]struct{}),
	}
	go listener.run(dsn, conn)
	return listener, nil
}

// Close disconnects subscribers and waits for the dedicated listener to exit.
func (l *ChangeListener) Close() {
	l.cancel()
	<-l.stopped
}

// ChangeSubscription receives encoded ChangeEvent payloads. Consumers must
// watch Done and close their stream on overflow or when LISTEN is lost.
type ChangeSubscription struct {
	listener *ChangeListener
	events   chan string
	done     chan struct{}
}

func (s *ChangeSubscription) Events() <-chan string { return s.events }
func (s *ChangeSubscription) Done() <-chan struct{} { return s.done }

// Close removes the subscription. It is safe to call after disconnection.
func (s *ChangeSubscription) Close() {
	l := s.listener
	l.mu.Lock()
	defer l.mu.Unlock()
	l.disconnect(s)
}

// Subscribe waits for LISTEN if the connection is being restored. It never
// replays hints; consumers refetch state after opening a new stream.
func (l *ChangeListener) Subscribe(ctx context.Context) (*ChangeSubscription, error) {
	for {
		l.mu.Lock()
		err := ctx.Err()
		if err == nil {
			err = l.ctx.Err()
		}
		if err != nil {
			l.mu.Unlock()
			return nil, err
		}
		ready := l.reconnecting
		if ready == nil {
			subscriber := &ChangeSubscription{listener: l, events: make(chan string, changeBufferSize), done: make(chan struct{})}
			l.subscribers[subscriber] = struct{}{}
			l.mu.Unlock()
			return subscriber, nil
		}
		l.mu.Unlock()
		select {
		case <-ready:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-l.ctx.Done():
			return nil, l.ctx.Err()
		}
	}
}

func listenForChanges(ctx context.Context, dsn string) (*pgx.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, changeConnectTimeout)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return nil, err
	}
	if _, err := conn.Exec(ctx, "LISTEN "+change.Channel); err != nil {
		closeChangeConnection(conn)
		return nil, err
	}
	return conn, nil
}

func closeChangeConnection(conn *pgx.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), changeConnectTimeout)
	defer cancel()
	_ = conn.Close(ctx)
}

func (l *ChangeListener) run(dsn string, conn *pgx.Conn) {
	defer close(l.stopped)
	for {
		notification, err := conn.WaitForNotification(l.ctx)
		if err == nil {
			l.publish(notification.Payload)
			continue
		}

		if l.ctx.Err() == nil {
			slog.Warn("catalog change listener disconnected", "error", dbdiag.Cause(err, dsn))
		}
		l.mu.Lock()
		l.reconnecting = make(chan struct{})
		for subscriber := range l.subscribers {
			l.disconnect(subscriber)
		}
		l.mu.Unlock()
		closeChangeConnection(conn)

		delay := changeReconnectDelay
		for {
			select {
			case <-l.ctx.Done():
				return
			case <-time.After(delay):
			}
			conn, err = listenForChanges(l.ctx, dsn)
			if err == nil {
				break
			}
			delay = min(4*time.Second, 2*delay)
		}

		l.mu.Lock()
		close(l.reconnecting)
		l.reconnecting = nil
		l.mu.Unlock()
	}
}

func (l *ChangeListener) publish(payload string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for subscriber := range l.subscribers {
		select {
		case subscriber.events <- payload:
		default:
			l.disconnect(subscriber)
		}
	}
}

// disconnect requires mu. Done is separate from the queue so its consumer
// can abandon a stale backlog immediately.
func (l *ChangeListener) disconnect(subscriber *ChangeSubscription) {
	if _, exists := l.subscribers[subscriber]; exists {
		delete(l.subscribers, subscriber)
		close(subscriber.done)
	}
}
