package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/app"
	"github.com/sinkerine/yeuta/internal/equipment"
	"github.com/sinkerine/yeuta/internal/host"
	"github.com/sinkerine/yeuta/internal/host/hosttest"
	"github.com/sinkerine/yeuta/internal/storage"
	"github.com/sinkerine/yeuta/tests/fixtures"
	"github.com/sinkerine/yeuta/tests/originals"
)

func TestRegisterUploads(t *testing.T) {
	libraryDir := t.TempDir()
	root, err := storage.OpenRoot(libraryDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	guard := originals.Guard(t, root.FS(), "camera.ARW")
	profiles, err := equipment.Reload("../../equipment", nil)
	if err != nil {
		t.Fatal(err)
	}
	var watched bool
	files := &hosttest.Fake{ObserveFileFunc: func(_ context.Context, o host.Observation) (host.ObserveResult, error) {
		watched = true
		return host.ObserveResult{File: host.File{PhotoID: 12, Key: o.Key}}, nil
	}}
	uploads := app.NewUploads("incoming", root, files, func(key host.FileKey) (*os.File, error) { return root.Open(key.RelPath) }, profiles,
		func(context.Context, int64, host.FileKey) (bool, error) { return true, nil }, nil)
	server := NewServer("", []string{"example.com"}, nil, func(mux *http.ServeMux) { RegisterUploads(mux, uploads) })
	post := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		server.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/uploads", strings.NewReader(body)))
		return w
	}
	if w := post(`{"file_name":"camera.ARW","typo":true}`); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid POST = %d %s", w.Code, w.Body)
	}
	create := func() string {
		t.Helper()
		w := post(`{"client_name":"upload-test","file_name":"camera.ARW"}`)
		var result api.CreateUploadResult
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.UploadURL == "" {
			t.Fatalf("POST=%d %s", w.Code, w.Body)
		}
		return result.UploadURL
	}
	path := create()
	data, err := fixtures.SyntheticARW(12, fixtures.ValidARW)
	if err != nil {
		t.Fatal(err)
	}
	put := func(path, origin string, length int64) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPut, path, bytes.NewReader(data))
		r.ContentLength = length
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		server.ServeHTTP(w, r)
		return w
	}
	if w := put(path, "https://example.invalid", int64(len(data))); w.Code != http.StatusForbidden || watched {
		t.Fatalf("foreign PUT=%d watched=%t", w.Code, watched)
	}
	if w := put(path, "", -1); w.Code != http.StatusOK || !watched || !strings.Contains(w.Body.String(), `"photo_id":12`) || !strings.Contains(w.Body.String(), `"file_name":"camera.ARW"`) || !strings.Contains(w.Body.String(), `"duplicate":true`) {
		t.Fatalf("PUT=%d %s", w.Code, w.Body)
	}
	if err := guard.RecordAdditions("camera.ARW"); err != nil {
		t.Fatal(err)
	}
	if w := put(path, "", int64(len(data))); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "restart") {
		t.Fatalf("replay=%d %s", w.Code, w.Body)
	}
	if w := put(create(), "", 1<<62); w.Code != http.StatusInsufficientStorage || !strings.Contains(w.Body.String(), "storage_full") {
		t.Fatalf("full=%d %s", w.Code, w.Body)
	}
}
