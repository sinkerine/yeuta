package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/app"
	"github.com/sinkerine/yeuta/internal/catalog"
	"github.com/sinkerine/yeuta/internal/equipment"
	"github.com/sinkerine/yeuta/internal/host"
	"github.com/sinkerine/yeuta/internal/storage"
	"github.com/sinkerine/yeuta/tests/fixtures"
	"github.com/sinkerine/yeuta/tests/originals"
	"github.com/sinkerine/yeuta/tests/testdb"
)

type uploadHTTPFixture struct {
	server *httptest.Server
	root   *storage.Root
	pool   *pgxpool.Pool
}

func newUploadHTTPFixture(t *testing.T, wrapDuplicate func(app.HasOtherAvailableOriginal) app.HasOtherAvailableOriginal, wrapRequest func(http.Handler) http.Handler) uploadHTTPFixture {
	t.Helper()
	pool, err := pgxpool.New(t.Context(), testdb.Open(t))
	mustHTTP(t, err)
	t.Cleanup(pool.Close)
	mustHTTP(t, catalog.Migrate(t.Context(), pool))
	dir := t.TempDir()
	root, err := storage.OpenRoot(dir)
	mustHTTP(t, err)
	t.Cleanup(func() { _ = root.Close() })
	files, err := catalog.NewServerFiles(t.Context(), pool)
	mustHTTP(t, err)
	mustHTTP(t, files.SyncRoots(t.Context(), []catalog.RootConfig{{Name: "incoming", Path: dir, UploadTarget: true}}))
	profiles, err := equipment.Reload(t.TempDir(), nil)
	mustHTTP(t, err)
	duplicate := app.HasOtherAvailableOriginal(files.HasOtherAvailableOriginal)
	if wrapDuplicate != nil {
		duplicate = wrapDuplicate(duplicate)
	}
	uploads := app.NewUploads("incoming", root, files, func(key host.FileKey) (*os.File, error) { return root.Open(key.RelPath) }, profiles, duplicate, pool)
	server := httptest.NewUnstartedServer(nil)
	server.Config.Handler = NewServer("", []string{server.Listener.Addr().String()}, nil, func(mux *http.ServeMux) { RegisterUploads(mux, uploads) })
	if wrapRequest != nil {
		server.Config.Handler = wrapRequest(server.Config.Handler)
	}
	server.Start()
	t.Cleanup(server.Close)
	return uploadHTTPFixture{server: server, root: root, pool: pool}
}

func mustHTTP(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (f uploadHTTPFixture) ticket(t *testing.T) string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.server.URL+"/api/v1/uploads", strings.NewReader(`{"file_name":"camera.arw","client_name":"test"}`))
	mustHTTP(t, err)
	resp, err := f.server.Client().Do(req)
	mustHTTP(t, err)
	var result api.CreateUploadResult
	mustHTTP(t, decodeUploadResponse(resp, http.StatusOK, &result))
	if !strings.HasPrefix(result.UploadURL, "/api/v1/uploads/") {
		t.Fatalf("not an upload URL: %+v", result)
	}
	return result.UploadURL
}

func decodeUploadResponse(resp *http.Response, status int, target any) error {
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != status || resp.Header.Get("Content-Type") != "application/json" {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("HTTP %d %s: %s", resp.StatusCode, resp.Header.Get("Content-Type"), body)
	}
	return json.NewDecoder(resp.Body).Decode(target)
}

func (f uploadHTTPFixture) counts(t *testing.T, photos, files int) {
	t.Helper()
	var p, c int
	mustHTTP(t, f.pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM photos),(SELECT count(*) FROM photo_files)`).Scan(&p, &c))
	entries, err := fs.ReadDir(f.root.FS(), ".")
	mustHTTP(t, err)
	if p != photos || c != files || len(entries) != files {
		t.Fatalf("photos=%d files=%d directory=%v, want %d/%d", p, c, entries, photos, files)
	}
}

func (f uploadHTTPFixture) put(ctx context.Context, ticket string, body io.Reader) (api.UploadResult, error) {
	var result api.UploadResult
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, f.server.URL+ticket, body)
	if err != nil {
		return result, err
	}
	resp, err := f.server.Client().Do(req)
	if err != nil {
		return result, err
	}
	err = decodeUploadResponse(resp, http.StatusOK, &result)
	return result, err
}

func TestUploadHTTPHeldOpenBody(t *testing.T) {
	for _, scenario := range []string{"cancel", "stream"} {
		t.Run(scenario, func(t *testing.T) {
			returned := make(chan struct{}, 2)
			var largestRead atomic.Int64
			f := newUploadHTTPFixture(t, nil, func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodPut {
						defer func() { returned <- struct{}{} }()
						r.Body = &measuredUploadBody{ReadCloser: r.Body, largestRead: &largestRead}
					}
					next.ServeHTTP(w, r)
				})
			})
			guard := originals.Guard(t, f.root.FS(), "camera.arw")
			raw, err := fixtures.SyntheticARW(9, fixtures.ValidARW)
			mustHTTP(t, err)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			ticket := f.ticket(t)
			reader, writer := io.Pipe()
			defer func() { _ = writer.Close() }()
			type reply struct {
				result api.UploadResult
				err    error
			}
			uploaded := make(chan reply, 1)
			runtime.GC()
			var heapBefore runtime.MemStats
			runtime.ReadMemStats(&heapBefore)
			go func() { result, err := f.put(ctx, ticket, reader); uploaded <- reply{result, err} }()
			const paddingBytes = 24 << 20
			size := len(raw)
			sent := make(chan error, 1)
			go func() {
				if _, err := writer.Write(raw); err != nil {
					sent <- err
					return
				}
				if scenario == "stream" {
					// A fixed reusable chunk keeps the client's heap independent of body size.
					chunk := make([]byte, 32<<10)
					for range paddingBytes / len(chunk) {
						if _, err := writer.Write(chunk); err != nil {
							sent <- err
							return
						}
					}
				}
				sent <- nil // Keep the writer open until the staged-size assertion runs.
			}()
			select {
			case err := <-sent:
				mustHTTP(t, err)
			case <-ctx.Done():
				t.Fatal("client could not send open upload body")
			}
			if scenario == "stream" {
				size += paddingBytes
			}
			f.waitForStagedBytes(t, ctx, int64(size))
			select {
			case got := <-uploaded:
				t.Fatalf("PUT finished before EOF: %+v", got)
			default:
			}
			if scenario == "cancel" {
				cancel()
				_ = writer.CloseWithError(context.Canceled)
			} else {
				if n := largestRead.Load(); n <= 0 || n > 128<<10 {
					t.Fatalf("request read buffer = %d bytes", n)
				}
				runtime.GC()
				var heapAfter runtime.MemStats
				runtime.ReadMemStats(&heapAfter)
				if heapAfter.HeapAlloc > heapBefore.HeapAlloc+8<<20 {
					t.Fatalf("open upload retained %d extra heap bytes for a %d-byte body", heapAfter.HeapAlloc-heapBefore.HeapAlloc, size)
				}
				mustHTTP(t, writer.Close())
			}
			timer := time.NewTimer(5 * time.Second)
			defer timer.Stop()
			var got reply
			select {
			case got = <-uploaded:
			case <-timer.C:
				t.Fatal("client did not finish PUT")
			}
			select {
			case <-returned:
			case <-timer.C:
				t.Fatal("server did not finish PUT")
			}
			if scenario == "cancel" {
				if !errors.Is(got.err, context.Canceled) {
					t.Fatalf("cancelled PUT error = %v", got.err)
				}
				f.counts(t, 0, 0)
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				got.result, got.err = f.put(ctx, f.ticket(t), bytes.NewReader(raw))
			}
			mustHTTP(t, got.err)
			if got.result.PhotoID <= 0 || got.result.FileName != "camera.arw" || got.result.Duplicate == nil || *got.result.Duplicate {
				t.Fatalf("successful upload: %+v", got.result)
			}
			mustHTTP(t, guard.RecordAdditions(got.result.FileName))
			f.counts(t, 1, 1)
			st, err := f.root.Stat(got.result.FileName)
			mustHTTP(t, err)
			if st.Size() != int64(size) {
				t.Fatalf("published size %d, want %d", st.Size(), size)
			}
		})
	}
}

type measuredUploadBody struct {
	io.ReadCloser
	largestRead *atomic.Int64
}

func (r *measuredUploadBody) Read(p []byte) (int, error) {
	for previous := r.largestRead.Load(); int64(len(p)) > previous; previous = r.largestRead.Load() {
		if r.largestRead.CompareAndSwap(previous, int64(len(p))) {
			break
		}
	}
	return r.ReadCloser.Read(p)
}

func (f uploadHTTPFixture) waitForStagedBytes(t *testing.T, ctx context.Context, size int64) {
	t.Helper()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		entries, err := fs.ReadDir(f.root.FS(), ".")
		mustHTTP(t, err)
		if len(entries) == 1 && strings.HasSuffix(entries[0].Name(), ".tmp") {
			info, err := entries[0].Info()
			mustHTTP(t, err)
			if info.Size() == size {
				return
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("server failed to stage %d bytes before EOF", size)
		case <-ticker.C:
		}
	}
}

type uploadReadFunc func([]byte) (int, error)

func (f uploadReadFunc) Read(p []byte) (int, error) { return f(p) }

func TestUploadHTTPMidStreamStorageFull(t *testing.T) {
	const prefix = "accepted stream bytes"
	var staged atomic.Bool
	var target atomic.Pointer[storage.Root]
	f := newUploadHTTPFixture(t, nil, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPut {
				// Inject the copy error server-side: HTTP cannot transmit ENOSPC as
				// a Go reader error. The real upload path has already staged bytes.
				r.Body = struct {
					io.Reader
					io.Closer
				}{io.MultiReader(io.LimitReader(r.Body, int64(len(prefix))), uploadReadFunc(func([]byte) (int, error) {
					entries, err := fs.ReadDir(target.Load().FS(), ".")
					if err == nil && len(entries) == 1 && strings.HasSuffix(entries[0].Name(), ".tmp") {
						info, err := entries[0].Info()
						staged.Store(err == nil && info.Size() == int64(len(prefix)))
					}
					return 0, syscall.ENOSPC
				})), r.Body}
			}
			next.ServeHTTP(w, r)
		})
	})
	target.Store(f.root)
	originals.Guard(t, f.root.FS())
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, f.server.URL+f.ticket(t), strings.NewReader(prefix))
	mustHTTP(t, err)
	req.ContentLength = -1
	resp, err := f.server.Client().Do(req)
	mustHTTP(t, err)
	var failure api.ErrorResponse
	mustHTTP(t, decodeUploadResponse(resp, http.StatusInsufficientStorage, &failure))
	if !staged.Load() || failure.Error.Code != api.StorageFull {
		t.Fatalf("fault staged=%v error=%+v", staged.Load(), failure.Error)
	}
	f.counts(t, 0, 0)
}

func TestUploadHTTPDuplicateIdentity(t *testing.T) {
	for _, mode := range []string{"sequence", "concurrent"} {
		t.Run(mode, func(t *testing.T) {
			both := make(chan struct{})
			var lookups atomic.Int32
			f := newUploadHTTPFixture(t, func(lookup app.HasOtherAvailableOriginal) app.HasOtherAvailableOriginal {
				if mode == "sequence" {
					return lookup
				}
				return func(ctx context.Context, id int64, key host.FileKey) (bool, error) {
					// Hold the advisory lookups until both catalog writes have returned.
					// Both copies therefore exist at lookup time; both duplicate values are true.
					if lookups.Add(1) == 2 {
						close(both)
					}
					select {
					case <-both:
						return lookup(ctx, id, key)
					case <-ctx.Done():
						return false, ctx.Err()
					}
				}
			}, nil)
			guard := originals.Guard(t, f.root.FS())
			raw, err := fixtures.SyntheticARW(10, fixtures.ValidARW)
			mustHTTP(t, err)
			first, second := f.ticket(t), f.ticket(t)
			if first == second {
				t.Fatal("upload tickets match")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			protect := func(result api.UploadResult) {
				t.Helper()
				guard.AllowAddition(result.FileName)
				mustHTTP(t, guard.RecordAdditions(result.FileName))
				data, err := fs.ReadFile(f.root.FS(), result.FileName)
				mustHTTP(t, err)
				if !bytes.Equal(data, raw) {
					t.Fatalf("%s differs from uploaded bytes", result.FileName)
				}
			}
			var a, b api.UploadResult
			if mode == "sequence" {
				a, err = f.put(ctx, first, bytes.NewReader(raw))
				mustHTTP(t, err)
				protect(a)
				b, err = f.put(ctx, second, bytes.NewReader(raw))
				mustHTTP(t, err)
				protect(b)
			} else {
				type reply struct {
					result api.UploadResult
					err    error
				}
				replyTo := make(chan reply, 2)
				for _, ticket := range []string{first, second} {
					go func() { result, err := f.put(ctx, ticket, bytes.NewReader(raw)); replyTo <- reply{result, err} }()
				}
				x, y := <-replyTo, <-replyTo
				mustHTTP(t, errors.Join(x.err, y.err))
				a, b = x.result, y.result
				protect(a)
				protect(b)
			}
			if a.PhotoID <= 0 || a.PhotoID != b.PhotoID || a.FileName == b.FileName || a.Duplicate == nil || b.Duplicate == nil || *a.Duplicate != (mode == "concurrent") || !*b.Duplicate {
				t.Fatalf("upload replies: %+v %+v", a, b)
			}
			f.counts(t, 1, 2)
			rows, err := f.pool.Query(ctx, `SELECT photo_id, file_name FROM photo_files ORDER BY id`)
			mustHTTP(t, err)
			defer rows.Close()
			names := map[string]bool{a.FileName: true, b.FileName: true}
			for rows.Next() {
				var id int64
				var name string
				mustHTTP(t, rows.Scan(&id, &name))
				if id != a.PhotoID || !names[name] {
					t.Fatalf("unexpected catalog file: %d %s", id, name)
				}
				delete(names, name)
			}
			mustHTTP(t, rows.Err())
			if len(names) != 0 {
				t.Fatalf("uncataloged files: %v", names)
			}
		})
	}
}
