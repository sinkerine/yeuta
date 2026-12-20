package httpapi

import (
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestStaticWeb(t *testing.T) {
	wasm := []byte("\x00asmfixture")
	hash := sha256.Sum256(wasm)
	name := fmt.Sprintf("yeuta.%x.wasm", hash[:6])
	assets := fstest.MapFS{"index.html": {Data: []byte("<!doctype html><title>Yeuta</title>")}, name: {Data: wasm}, "wasm_exec.js": {Data: []byte("// loader")}}
	server := NewServer("", []string{"example.test"}, []string{"http://example.test"}, func(m *http.ServeMux) { registerStatic(m, assets) })
	get := func(path string, headers map[string]string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "http://example.test"+path, nil)
		for k, v := range headers {
			if k == "Host" {
				r.Host = v
			} else {
				r.Header.Set(k, v)
			}
		}
		w := httptest.NewRecorder()
		server.ServeHTTP(w, r)
		return w
	}
	html := get("/", nil)
	if html.Code != 200 || html.Header().Get("Cache-Control") != "no-cache" || !strings.HasPrefix(html.Header().Get("Content-Type"), "text/html") || !strings.Contains(html.Body.String(), "<title>Yeuta</title>") {
		t.Fatalf("entry: %v %q", html.Header(), html.Body)
	}
	if etag := html.Header().Get("ETag"); etag == "" || get("/", map[string]string{"If-None-Match": etag}).Code != 304 {
		t.Fatal("entry did not revalidate")
	}
	z := get("/"+name, map[string]string{"Accept-Encoding": "br, gzip;q=0.5"})
	if z.Code != 200 || z.Header().Get("Content-Type") != "application/wasm" || z.Header().Get("Content-Encoding") != "gzip" || z.Header().Get("Vary") != "Accept-Encoding" || z.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Fatalf("wasm: %d %v", z.Code, z.Header())
	}
	zr, err := gzip.NewReader(z.Body)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = zr.Close() }()
	b, err := io.ReadAll(zr)
	if err != nil || string(b) != string(wasm) {
		t.Fatalf("inflated %q: %v", b, err)
	}
	raw := get("/"+name, map[string]string{"Accept-Encoding": "*;q=1, gzip;q=0"})
	if raw.Header().Get("Content-Encoding") != "" || raw.Header().Get("ETag") == z.Header().Get("ETag") || raw.Body.String() != string(wasm) {
		t.Fatalf("identity: %v %q", raw.Header(), raw.Body)
	}
	for _, path := range []string{"/api/v1/unknown", "/api"} {
		w := get(path, nil)
		if w.Code != 404 || w.Header().Get("Content-Type") != "application/json" || !strings.Contains(w.Body.String(), `"code":"not_found"`) {
			t.Fatalf("api fallback: %d %s", w.Code, w.Body)
		}
	}
	for _, headers := range []map[string]string{{"Host": "other.test"}, {"Origin": "http://other.test"}} {
		if w := get("/"+name, headers); w.Code != 403 {
			t.Fatalf("ungated static request: %d", w.Code)
		}
	}
	if w := get("/not-an-asset", nil); w.Code != 404 {
		t.Fatalf("asset fallback: %d", w.Code)
	}
}

func TestStaticWebNotBuilt(t *testing.T) {
	mux := http.NewServeMux()
	RegisterStatic(mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != 503 || !strings.Contains(w.Body.String(), "Web client is not included") {
		t.Fatalf("missing build: %d %q", w.Code, w.Body)
	}
}
