package httpapi

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/sinkerine/yeuta/api"
)

type webAsset struct {
	data, compressed                        []byte
	etag, gzipETag, mediaType, cacheControl string
}

// RegisterStatic serves the optional bundled web build on the same mux as the API.
func RegisterStatic(mux *http.ServeMux) {
	var files fs.FS
	if webBundle != "" {
		reader, err := zip.NewReader(strings.NewReader(webBundle), int64(len(webBundle)))
		if err != nil {
			slog.Error("could not read bundled web client", "error", err)
		} else {
			files = reader
		}
	}
	registerStatic(mux, files)
}

func registerStatic(mux *http.ServeMux, files fs.FS) {
	assets := make(map[string]webAsset)
	if files != nil {
		err := fs.WalkDir(files, ".", func(name string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			data, err := fs.ReadFile(files, name)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(data)
			asset := webAsset{data: data, etag: fmt.Sprintf(`"%x"`, sum), cacheControl: "no-cache"}
			ext := path.Ext(name)
			switch ext {
			case ".html":
				asset.mediaType = "text/html; charset=utf-8"
			case ".js":
				asset.mediaType = "text/javascript; charset=utf-8"
			case ".wasm":
				asset.mediaType = "application/wasm"
			case ".css":
				asset.mediaType = "text/css; charset=utf-8"
			case ".svg":
				asset.mediaType = "image/svg+xml"
			default:
				asset.mediaType = http.DetectContentType(data)
			}
			// mygo names the Wasm using the first six bytes of its content hash.
			if strings.HasSuffix(name, fmt.Sprintf(".%x%s", sum[:6], ext)) {
				asset.cacheControl = "public, max-age=31536000, immutable"
			}
			switch ext {
			case ".html", ".js", ".wasm", ".css", ".svg":
				var buf bytes.Buffer
				z := gzip.NewWriter(&buf)
				if _, err = z.Write(data); err != nil {
					return err
				}
				if err = z.Close(); err != nil {
					return err
				}
				asset.compressed = buf.Bytes()
				asset.gzipETag = fmt.Sprintf(`"%x"`, sha256.Sum256(asset.compressed))
			}
			assets[name] = asset
			return nil
		})
		if err != nil {
			slog.Error("could not load bundled web client", "error", err)
			clear(assets)
		}
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
			writeError(w, api.Error{Code: api.NotFound, Message: "API route not found"})
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/")
		if name == "" {
			name = "index.html"
		}
		if _, ok := assets["index.html"]; !ok && name == "index.html" {
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "Web client is not included in this yeutad build. Use the desktop client or build with just build-server.", http.StatusServiceUnavailable)
			return
		}
		asset, ok := assets[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", asset.mediaType)
		w.Header().Set("Cache-Control", asset.cacheControl)
		etag, data := asset.etag, asset.data
		if asset.compressed != nil {
			w.Header().Set("Vary", "Accept-Encoding")
			if acceptsGzip(r.Header.Values("Accept-Encoding")) {
				w.Header().Set("Content-Encoding", "gzip")
				etag, data = asset.gzipETag, asset.compressed
			}
		}
		w.Header().Set("ETag", etag)
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
	})
}

func acceptsGzip(headers []string) bool {
	wildcard := false
	for _, header := range headers {
		for item := range strings.SplitSeq(header, ",") {
			name, params, _ := strings.Cut(item, ";")
			name = strings.ToLower(strings.TrimSpace(name))
			quality := 1.0
			if params != "" {
				key, value, ok := strings.Cut(strings.TrimSpace(params), "=")
				n, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
				if !ok || !strings.EqualFold(strings.TrimSpace(key), "q") || err != nil || !(n >= 0 && n <= 1) {
					n = 0
				}
				quality = n
			}
			if name == "gzip" {
				return quality > 0
			}
			if name == "*" {
				wildcard = quality > 0
			}
		}
	}
	return wildcard
}
