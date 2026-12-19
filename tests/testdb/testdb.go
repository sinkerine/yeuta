// Package testdb starts isolated PostgreSQL clusters for tests in the pinned shell.
package testdb

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Open starts one PostgreSQL 18 cluster and returns its DSN. Register cleanup
// for clients after calling Open so they close before the cluster stops.
func Open(t testing.TB) string {
	t.Helper()
	scratch := os.Getenv("YEUTA_SCRATCH")
	if !filepath.IsAbs(scratch) {
		t.Fatal("run tests in nix develop: YEUTA_SCRATCH must be an absolute path")
	}
	if err := os.MkdirAll(scratch, 0700); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(scratch, "pg-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	version, err := exec.CommandContext(ctx, "postgres", "--version").CombinedOutput()
	if err != nil || !strings.HasPrefix(string(version), "postgres (PostgreSQL) 18.") {
		t.Fatalf("need PostgreSQL 18 from nix develop: %s (%v)", version, err)
	}
	var token [24]byte
	if _, err := rand.Read(token[:]); err != nil {
		t.Fatal(err)
	}
	password := hex.EncodeToString(token[:])
	pwfile := filepath.Join(dir, "password")
	if err := os.WriteFile(pwfile, []byte(password+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(dir, "data")
	init := exec.CommandContext(ctx, "initdb", "-D", data, "-U", "postgres", "--pwfile="+pwfile, "--auth=scram-sha-256", "--locale=C", "--encoding=UTF8", "--no-sync")
	if out, err := init.CombinedOutput(); err != nil {
		t.Fatalf("initdb: %v\n%s", err, out)
	}
	if err := os.Remove(pwfile); err != nil {
		t.Fatal(err)
	}
	// PostgreSQL can't inherit a bound listener. Retry if another process binds
	// the selected port between closing the probe and starting PostgreSQL.
	for range 3 {
		dsn, collision := start(t, ctx, data, password)
		if !collision {
			return dsn
		}
	}
	t.Fatal("PostgreSQL could not bind after three attempts")
	return ""
}

func start(t testing.TB, ctx context.Context, data, password string) (string, bool) {
	t.Helper()
	probe, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(probe.Addr().(*net.TCPAddr).Port)
	if err := probe.Close(); err != nil {
		t.Fatal(err)
	}
	dsn := (&url.URL{Scheme: "postgres", User: url.UserPassword("postgres", password), Host: net.JoinHostPort("127.0.0.1", port), Path: "/postgres", RawQuery: "sslmode=disable"}).String()
	var log serverLog
	server := exec.Command("postgres", "-D", data, "-h", "127.0.0.1", "-p", port, "-k", "", "-c", "fsync=off", "-c", "shared_buffers=16MB", "-c", "max_connections=100")
	server.Stdout, server.Stderr = &log, &log
	if err := server.Start(); err != nil {
		t.Fatalf("start postgres: %v", err)
	}
	exited := make(chan struct{})
	var waitErr error
	go func() { waitErr = server.Wait(); close(exited) }()
	t.Cleanup(func() {
		select {
		case <-exited:
			return
		default:
		}
		// SIGINT is PostgreSQL's fast shutdown: abort active transactions and stop.
		if err := server.Process.Signal(syscall.SIGINT); err != nil && !errors.Is(err, os.ErrProcessDone) {
			t.Error(err)
		}
		select {
		case <-exited:
			if waitErr != nil {
				t.Errorf("postgres shutdown: %v", waitErr)
			}
		case <-time.After(10 * time.Second):
			t.Error("postgres shutdown timed out")
			if err := server.Process.Kill(); err != nil {
				t.Error(err)
			}
			<-exited
		}
	})
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-exited:
			out := log.String()
			if strings.Contains(out, "Address already in use") {
				return "", true
			}
			t.Fatalf("postgres exited: %v\n%s", waitErr, out)
		case <-ctx.Done():
			t.Fatalf("postgres not ready: %v\n%s", ctx.Err(), log.String())
		case <-ticker.C:
			connect, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
			conn, err := pgx.Connect(connect, dsn)
			cancel()
			if err == nil {
				if err := conn.Close(ctx); err != nil {
					t.Fatal(err)
				}
				return dsn, false
			}
		}
	}
}

// A startup timeout can read the diagnostics while PostgreSQL is still running.
type serverLog struct {
	mu  sync.Mutex
	out bytes.Buffer
}

func (l *serverLog) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.out.Write(b)
}

func (l *serverLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.out.String()
}
