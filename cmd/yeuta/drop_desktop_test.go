//go:build !js

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/client"
	"github.com/sinkerine/yeuta/ui/library"
)

// Mutation: return nil from NativeFiles, or skip Validate before CreateUpload.
func TestInstallFileDropsValidatesBeforeUploadTicket(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("chmod 0000 is still readable as root")
	}

	dir := t.TempDir()
	realPath := filepath.Join(dir, "photo.arw")
	realBody := []byte("RAW-DATA-123")
	if err := os.WriteFile(realPath, realBody, 0o600); err != nil {
		t.Fatal(err)
	}
	plainDir := filepath.Join(dir, "plaindir")
	if err := os.Mkdir(plainDir, 0o700); err != nil {
		t.Fatal(err)
	}
	arwDir := filepath.Join(dir, "x.arw")
	if err := os.Mkdir(arwDir, 0o700); err != nil {
		t.Fatal(err)
	}
	missingPath := filepath.Join(dir, "missing.arw")
	unreadablePath := filepath.Join(dir, "unreadable.arw")
	if err := os.WriteFile(unreadablePath, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(unreadablePath, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(unreadablePath, 0o600) })

	var mu sync.Mutex
	var createNames []string
	var putBodies [][]byte

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/uploads":
			var req api.CreateUploadRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			createNames = append(createNames, req.FileName)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(api.CreateUploadResult{UploadURL: "/api/v1/uploads/ticket-1"})
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/uploads/ticket-1":
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			mu.Lock()
			putBodies = append(putBodies, body)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(api.UploadResult{PhotoID: 99})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c, err := client.New(srv.URL, "yeuta-desktop-test", "desktop", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	queue := make(chan func(), 64)
	model := library.NewModel(t.Context(), c, func(fn func()) { queue <- fn })
	drops := new(library.FileDrops)
	cleanup := installFileDrops(c, drops)

	view := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			target := ui.Box().Style(style.Width(200), style.Height(80))
			drops.Register(target, library.UploadTarget{})
			library.Upload(model, drops)
		})
	}, 600, 400)
	defer view.Close()

	if !view.DropFiles(ui.Point{X: 50, Y: 40}, realPath, plainDir, arwDir, missingPath, unreadablePath) {
		t.Fatal("mounted target refused native file drop")
	}

	deadline := time.After(3 * time.Second)
	for !view.HasExactText("Upload finished · 5 files · library") {
		select {
		case fn := <-queue:
			fn()
			view.Frame()
		case <-deadline:
			t.Fatalf("upload did not finish; texts=%q", view.Texts())
		}
	}

	wantRows := []string{
		"photo.arw: cataloged",
		"plaindir: transfer failed — not a regular file",
		"x.arw: transfer failed — not a regular file",
		"missing.arw: transfer failed — cannot access dropped file",
		"unreadable.arw: transfer failed — cannot open dropped file",
	}
	for _, want := range wantRows {
		if !view.HasExactText(want) {
			t.Errorf("missing row %q in %q", want, view.Texts())
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(createNames) != 1 || createNames[0] != "photo.arw" {
		t.Fatalf("CreateUpload called for %v, want only [photo.arw]", createNames)
	}
	if len(putBodies) != 1 || string(putBodies[0]) != string(realBody) {
		t.Fatalf("PutUpload bodies = %q, want [%q]", putBodies, realBody)
	}

	cleanup()
	if drops.NativeFiles != nil {
		t.Fatal("cleanup did not clear NativeFiles")
	}
}
