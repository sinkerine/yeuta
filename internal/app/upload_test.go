package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/catalog"
	"github.com/sinkerine/yeuta/internal/equipment"
	"github.com/sinkerine/yeuta/internal/host"
	"github.com/sinkerine/yeuta/internal/host/hosttest"
	"github.com/sinkerine/yeuta/internal/ingest"
	"github.com/sinkerine/yeuta/internal/storage"
	"github.com/sinkerine/yeuta/tests/fixtures"
	"github.com/sinkerine/yeuta/tests/originals"
	"github.com/sinkerine/yeuta/tests/testdb"
)

func newUploadTest(t *testing.T, files host.Catalog, other HasOtherAvailableOriginal) (*Uploads, *storage.Root, ingest.ProfileMatcher, string) {
	t.Helper()
	dir := t.TempDir()
	root, err := storage.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	profiles, err := equipment.Reload("../../equipment", nil)
	if err != nil {
		t.Fatal(err)
	}
	open := func(key host.FileKey) (*os.File, error) {
		if key.Root != "incoming" {
			return nil, os.ErrNotExist
		}
		return root.Open(key.RelPath)
	}
	return NewUploads("incoming", root, files, open, profiles, other, nil), root, profiles, dir
}

func uploadToken(t *testing.T, u *Uploads, name string) string {
	t.Helper()
	result, err := u.CreateUpload(t.Context(), api.CreateUploadRequest{WriteRequest: api.WriteRequest{ClientName: "test"}, FileName: name})
	if err != nil || !strings.HasPrefix(result.UploadURL, "/api/v1/uploads/") {
		t.Fatalf("create result=%+v, error=%v", result, err)
	}
	return strings.TrimPrefix(result.UploadURL, "/api/v1/uploads/")
}

func assertUploadCode(t *testing.T, err error, code api.ErrorCode) api.Error {
	t.Helper()
	var got api.Error
	if !errors.As(err, &got) || got.Code != code {
		t.Fatalf("error=%v; want %s", err, code)
	}
	return got
}

func uploadFixture(t *testing.T, variant fixtures.ARWVariant) []byte {
	t.Helper()
	data, err := fixtures.SyntheticARW(17, variant)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestCreateUploadNameAndTokenLifecycle(t *testing.T) {
	u, _, _, _ := newUploadTest(t, nil, nil)
	for _, name := range []string{"", "../photo.arw", "folder/../photo.arw", "/photo.arw", `C:\outside\photo.arw`, `folder\.hidden.arw`, "file.tmp.arw", "file.arw.part", "file\x00.arw", "file.jpg"} {
		_, err := u.CreateUpload(t.Context(), api.CreateUploadRequest{WriteRequest: api.WriteRequest{ClientName: "test"}, FileName: name})
		_ = assertUploadCode(t, err, api.InvalidArgument)
	}
	now := time.Now()
	u.now = func() time.Time { return now }
	first := uploadToken(t, u, `folder\photo.ARW`)
	second := uploadToken(t, u, "photo.ARW")
	if first == second || len(first) < 26 {
		t.Fatal("expected distinct tokens with at least 128 bits of entropy")
	}
	restarted, _, _, _ := newUploadTest(t, nil, nil)
	_, err := restarted.PutUpload(t.Context(), first, strings.NewReader(""), 0)
	if got := assertUploadCode(t, err, api.NotFound); !strings.Contains(got.Message, "restart") {
		t.Fatal(got)
	}
	now = now.Add(uploadTokenTTL)
	_, err = u.PutUpload(t.Context(), first, strings.NewReader(""), 0)
	if got := assertUploadCode(t, err, api.NotFound); !strings.Contains(got.Message, "expired") {
		t.Fatal(got)
	}
	token := uploadToken(t, u, "photo.ARW")
	_, err = u.PutUpload(t.Context(), token, failUploadRead{t}, 0)
	_ = assertUploadCode(t, err, api.InvalidArgument)
	_, err = u.PutUpload(t.Context(), token, strings.NewReader(""), 0)
	_ = assertUploadCode(t, err, api.NotFound)
}

type uploadReaderFunc func([]byte) (int, error)

func (f uploadReaderFunc) Read(p []byte) (int, error) { return f(p) }

type failUploadRead struct{ t *testing.T }

func (f failUploadRead) Read([]byte) (int, error) {
	f.t.Fatal("body read despite early rejection")
	return 0, io.EOF
}

type rejectARWProfile struct{ ingest.ProfileMatcher }

func (rejectARWProfile) AcceptsRawExtension(string, string) bool { return false }

func TestPutUploadRejectsBeforePublishing(t *testing.T) {
	data := uploadFixture(t, fixtures.ValidARW)
	for _, tc := range []struct {
		name   string
		code   api.ErrorCode
		length int64
	}{
		{"cancelled", api.InvalidArgument, -1},
		{"short", api.InvalidArgument, int64(len(data) + 1)},
		{"overlong", api.InvalidArgument, int64(len(data) - 1)},
		{"corrupt", api.InvalidArgument, -1},
		{"truncated", api.InvalidArgument, -1},
		{"unsupported profile", api.InvalidArgument, -1},
		{"disk full during copy", api.StorageFull, -1},
		{"disk full on preflight", api.StorageFull, 1 << 62},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u, root, profiles, _ := newUploadTest(t, &hosttest.Fake{}, nil)
			originals.Guard(t, root.FS())
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var body io.Reader = bytes.NewReader(data)
			switch tc.name {
			case "cancelled", "disk full during copy":
				body = io.MultiReader(bytes.NewReader(data[:2048]), uploadReaderFunc(func([]byte) (int, error) {
					if tc.name == "cancelled" {
						cancel()
						return 0, io.EOF
					}
					return 0, syscall.ENOSPC
				}))
			case "corrupt":
				body = bytes.NewReader(uploadFixture(t, fixtures.CorruptARW))
			case "truncated":
				body = bytes.NewReader(uploadFixture(t, fixtures.TruncatedARW))
			case "unsupported profile":
				u.profiles = rejectARWProfile{profiles}
			case "disk full on preflight":
				body = failUploadRead{t}
			}
			_, err := u.PutUpload(ctx, uploadToken(t, u, "photo.ARW"), body, tc.length)
			_ = assertUploadCode(t, err, tc.code)
			dir, err := root.Open(".")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = dir.Close() }()
			if entries, err := dir.ReadDir(-1); err != nil || len(entries) != 0 {
				t.Fatalf("entries=%v err=%v", entries, err)
			}
		})
	}
}

func TestPutUploadStreamsAndPreservesPublishedFile(t *testing.T) {
	data := uploadFixture(t, fixtures.ValidARW)
	size := int64(len(data)) + 16<<20
	digest := sha256.New()
	fake := &hosttest.Fake{ObserveFileFunc: func(_ context.Context, o host.Observation) (host.ObserveResult, error) {
		if o.ContentHash == nil || !bytes.Equal(o.ContentHash[:], digest.Sum(nil)) || o.Size != size || o.Key.RelPath != "photo.ARW" {
			t.Fatalf("expected streamed digest, size and safe basename; observation=%+v", o)
		}
		return host.ObserveResult{}, errors.New("catalog unavailable")
	}}
	u, root, _, _ := newUploadTest(t, fake, nil)
	guard := originals.Guard(t, root.FS(), "photo.ARW")
	remaining := size - int64(len(data))
	padding := uploadReaderFunc(func(p []byte) (int, error) {
		if len(p) > 128<<10 {
			t.Fatalf("body read buffer = %d", len(p))
		}
		if remaining == 0 {
			return 0, io.EOF
		}
		n := min(len(p), int(remaining))
		clear(p[:n])
		remaining -= int64(n)
		return n, nil
	})
	_, err := u.PutUpload(t.Context(), uploadToken(t, u, "folder/photo.ARW"), io.TeeReader(io.MultiReader(bytes.NewReader(data), padding), digest), size)
	if got := assertUploadCode(t, err, api.Unavailable); !strings.Contains(got.Message, "scan") {
		t.Fatal(got)
	}
	if err := guard.RecordAdditions("photo.ARW"); err != nil {
		t.Fatal(err)
	}
	if stat, err := root.Stat("photo.ARW"); err != nil || stat.Size() != size {
		t.Fatalf("published file=%v err=%v", stat, err)
	}
}

func TestPutUploadCatalogIdentity(t *testing.T) {
	for _, scenario := range []string{"repeat", "race", "watcher first", "watcher first duplicate", "remote", "missing", "duplicate query failed"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			pool, err := pgxpool.New(ctx, testdb.Open(t))
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			if err := catalog.Migrate(ctx, pool); err != nil {
				t.Fatal(err)
			}
			files, err := catalog.NewServerFiles(ctx, pool)
			if err != nil {
				t.Fatal(err)
			}
			other := files.HasOtherAvailableOriginal
			if scenario == "duplicate query failed" {
				other = func(context.Context, int64, host.FileKey) (bool, error) {
					return false, errors.New("duplicate query failed")
				}
			}
			u, root, profiles, dir := newUploadTest(t, files, other)
			if err := files.SyncRoots(ctx, []catalog.RootConfig{{Name: "incoming", Path: dir, UploadTarget: true}}); err != nil {
				t.Fatal(err)
			}
			data := uploadFixture(t, fixtures.ValidARW)
			guard := originals.Guard(t, root.FS())
			run := func(token string) (api.UploadResult, error) {
				return u.PutUpload(ctx, token, bytes.NewReader(data), int64(len(data)))
			}
			check := func(result api.UploadResult, wantDuplicate bool) {
				t.Helper()
				if result.PhotoID <= 0 || result.FileName == "" || result.Duplicate == nil || *result.Duplicate != wantDuplicate {
					t.Fatalf("upload=%+v want duplicate=%t", result, wantDuplicate)
				}
			}
			var photoID int64
			wantFiles := 2
			upload := func(removeAfter bool) api.UploadResult {
				t.Helper()
				before, err := originals.Capture(root.FS())
				if err != nil {
					t.Fatal(err)
				}
				result, err := run(uploadToken(t, u, "photo.ARW"))
				if err != nil {
					t.Fatal(err)
				}
				if !removeAfter {
					guard.AllowAddition(result.FileName)
					if err := guard.RecordAdditions(result.FileName); err != nil {
						t.Fatal(err)
					}
				}
				before.AllowAddition(result.FileName)
				if err := before.RecordAdditions(result.FileName); err != nil {
					t.Fatal(err)
				}
				if err := before.Check(); err != nil {
					t.Fatal(err)
				}
				return result
			}
			switch scenario {
			case "race":
				first, second := uploadToken(t, u, "photo.ARW"), uploadToken(t, u, "photo.ARW")
				type reply struct {
					result api.UploadResult
					err    error
				}
				results := make(chan reply, 2)
				start := make(chan struct{})
				perform := func(token string) {
					<-start
					result, err := run(token)
					results <- reply{result, err}
				}
				go perform(first)
				go perform(second)
				close(start)
				a, b := <-results, <-results
				if a.err != nil || b.err != nil || a.result.PhotoID != b.result.PhotoID ||
					a.result.FileName == b.result.FileName || a.result.Duplicate == nil || b.result.Duplicate == nil ||
					(!*a.result.Duplicate && !*b.result.Duplicate) {
					t.Fatalf("race results=%+v, %+v", a, b)
				}
				guard.AllowAddition(a.result.FileName)
				guard.AllowAddition(b.result.FileName)
				if err := guard.RecordAdditions(a.result.FileName, b.result.FileName); err != nil {
					t.Fatal(err)
				}
				photoID = a.result.PhotoID
			case "watcher first", "watcher first duplicate":
				wantDuplicate := scenario == "watcher first duplicate"
				if wantDuplicate {
					initial := upload(false)
					check(initial, false)
					photoID = initial.PhotoID
				} else {
					wantFiles = 1
				}
				u.files = &watcherFirstCatalog{Catalog: files, before: func(o host.Observation) {
					original, err := root.Open(o.Key.RelPath)
					if err != nil {
						t.Fatal(err)
					}
					defer func() { _ = original.Close() }()
					_, _, err = ingest.IngestARW(ctx, files, u.open, profiles, original, host.Observation{Key: o.Key})
					if err != nil {
						t.Fatal(err)
					}
				}}
				result := upload(false)
				check(result, wantDuplicate)
				if wantDuplicate && result.PhotoID != photoID {
					t.Fatalf("watcher-first duplicate linked photo %d instead of %d", result.PhotoID, photoID)
				}
				photoID = result.PhotoID
			case "duplicate query failed":
				result := upload(false)
				if result.Duplicate != nil || result.PhotoID == 0 {
					t.Fatalf("upload=%+v; expected unknown duplicate status", result)
				}
				photoID = result.PhotoID
				wantFiles = 1
			default:
				initial := upload(scenario == "missing" || scenario == "remote")
				check(initial, false)
				photoID = initial.PhotoID
				if scenario == "missing" || scenario == "remote" {
					if err := os.Remove(filepath.Join(dir, initial.FileName)); err != nil {
						t.Fatal(err)
					}
				}
				if scenario == "missing" {
					wantFiles = 1
					if _, err := pool.Exec(ctx, `UPDATE photos SET rating=4 WHERE id=$1`, photoID); err != nil {
						t.Fatal(err)
					}
					local, err := files.LocalFiles(ctx, photoID)
					if err != nil {
						t.Fatal(err)
					}
					if err := files.MarkMissing(ctx, local[0]); err != nil {
						t.Fatal(err)
					}
				}
				if scenario == "remote" {
					_, err := pool.Exec(ctx, `WITH remote AS (INSERT INTO computers(name,kind) VALUES ('remote','desktop') RETURNING id),
      remote_root AS (INSERT INTO library_roots(computer_id,name,path) SELECT id,'remote','/remote' FROM remote RETURNING id)
      UPDATE photo_files SET root_id=(SELECT id FROM remote_root) WHERE photo_id=$1`, photoID)
					if err != nil {
						t.Fatal(err)
					}
				}
				result := upload(false)
				check(result, scenario != "missing")
				if result.PhotoID != photoID || (result.FileName != initial.FileName) != (scenario == "repeat") {
					t.Fatalf("first=%+v second=%+v", initial, result)
				}
				if scenario == "missing" {
					var rating int
					if err := pool.QueryRow(ctx, `SELECT rating FROM photos WHERE id=$1`, photoID).Scan(&rating); err != nil || rating != 4 {
						t.Fatalf("relinked rating = %d; err = %v", rating, err)
					}
					if local, err := files.LocalFiles(ctx, photoID); err != nil || len(local) != 1 || local[0].Key.RelPath != result.FileName {
						t.Fatalf("relinked originals = %+v; err = %v", local, err)
					}
				}
			}
			var id int64
			var photos, copies int
			var hash []byte
			if err := pool.QueryRow(ctx, `SELECT id,content_hash,(SELECT count(*) FROM photos),(SELECT count(*) FROM photo_files) FROM photos WHERE id=$1`, photoID).Scan(&id, &hash, &photos, &copies); err != nil {
				t.Fatal(err)
			}
			expected := sha256.Sum256(data)
			if id != photoID || photos != 1 || copies != wantFiles || !bytes.Equal(hash, expected[:]) {
				t.Fatalf("id=%d photos=%d files=%d hash=%x", id, photos, copies, hash)
			}
		})
	}
}

type watcherFirstCatalog struct {
	host.Catalog
	before func(host.Observation)
}

func (c *watcherFirstCatalog) ObserveFile(ctx context.Context, o host.Observation) (host.ObserveResult, error) {
	c.before(o)
	return c.Catalog.ObserveFile(ctx, o)
}

func TestCreateUploadRejectsLongClientID(t *testing.T) {
	u, _, _, _ := newUploadTest(t, nil, nil)
	for _, n := range []int{64, 65} {
		_, err := u.CreateUpload(t.Context(), api.CreateUploadRequest{FileName: "original.arw", WriteRequest: api.WriteRequest{ClientName: "test", ClientID: strings.Repeat("é", n)}})
		if n == 64 && err != nil {
			t.Fatal(err)
		}
		if n == 65 {
			var apiErr api.Error
			if !errors.As(err, &apiErr) || apiErr.Code != api.InvalidArgument {
				t.Fatalf("oversize client_id = %v", err)
			}
		}
	}
}

func TestCreateUploadReplaysChangeID(t *testing.T) {
	pool, err := pgxpool.New(t.Context(), testdb.Open(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := catalog.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	uploads, _, _, _ := newUploadTest(t, &hosttest.Fake{}, nil)
	uploads.pool = pool
	req := api.CreateUploadRequest{WriteRequest: api.WriteRequest{ClientName: "test", ChangeID: "be2897c3-0000-4000-a000-000000000001"}, FileName: "first.arw"}
	first, err := uploads.CreateUpload(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	req.FileName = "second.arw"
	_, err = uploads.CreateUpload(t.Context(), req)
	operationCode(t, err, api.Conflict)
	req.FileName = "first.arw"
	replay, err := uploads.CreateUpload(t.Context(), req)
	if err != nil || replay != first || len(uploads.tickets) != 1 {
		t.Fatalf("replay=%+v first=%+v err=%v tickets=%d", replay, first, err, len(uploads.tickets))
	}
	restarted, _, _, _ := newUploadTest(t, &hosttest.Fake{}, nil)
	restarted.pool = pool
	replay, err = restarted.CreateUpload(t.Context(), req)
	if err != nil || replay != first || len(restarted.tickets) != 0 {
		t.Fatalf("restart replay=%+v first=%+v err=%v tickets=%d", replay, first, err, len(restarted.tickets))
	}
}
