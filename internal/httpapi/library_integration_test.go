package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/app"
	"github.com/sinkerine/yeuta/internal/catalog"
	"github.com/sinkerine/yeuta/internal/equipment"
	"github.com/sinkerine/yeuta/internal/host"
	"github.com/sinkerine/yeuta/tests/fixtures"
	"github.com/sinkerine/yeuta/tests/originals"
	"github.com/sinkerine/yeuta/tests/testdb"
)

type libraryHTTPFixture struct {
	app               *app.Library
	handler           http.Handler
	pool              *pgxpool.Pool
	dir, equipmentDir string
	root              *os.Root
}

func newLibraryHTTPFixture(t *testing.T) libraryHTTPFixture {
	t.Helper()
	pool, err := pgxpool.New(t.Context(), testdb.Open(t))
	mustHTTP(t, err)
	t.Cleanup(pool.Close)
	mustHTTP(t, catalog.Migrate(t.Context(), pool))
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	mustHTTP(t, err)
	t.Cleanup(func() { _ = root.Close() })
	files, err := catalog.NewServerFiles(t.Context(), pool)
	mustHTTP(t, err)
	mustHTTP(t, files.SyncRoots(t.Context(), []catalog.RootConfig{{Name: "photos", Path: dir, UploadTarget: true}}))
	profilesDir := t.TempDir()
	profiles, err := equipment.Reload(profilesDir, nil)
	mustHTTP(t, err)
	library := app.NewLibrary(pool, map[string]string{"photos": dir}, profilesDir, t.TempDir(), equipment.NewActiveProfiles(profiles), func(key host.FileKey) (*os.File, error) { return root.Open(key.RelPath) }, nil)
	handler := NewServer("", []string{"library.test"}, nil, func(mux *http.ServeMux) { RegisterLibrary(mux, library) })
	return libraryHTTPFixture{app: library, handler: handler, pool: pool, dir: dir, equipmentDir: profilesDir, root: root}
}

func (f libraryHTTPFixture) request(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, "http://library.test/api/v1"+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, req)
	return w
}

func (f libraryHTTPFixture) json(t *testing.T, method, path, body string, status int, result any) {
	t.Helper()
	response := f.request(t, method, path, body)
	if response.Code != status || response.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("%s %s: %d %s: %s", method, path, response.Code, response.Header().Get("Content-Type"), response.Body)
	}
	mustHTTP(t, json.Unmarshal(response.Body.Bytes(), result))
}

func TestLibraryJobValues(t *testing.T) {
	for _, entry := range []string{"app", "http"} {
		t.Run(entry, func(t *testing.T) {
			f := newLibraryHTTPFixture(t)
			ctx := t.Context()
			created := time.Date(2026, 1, 3, 9, 30, 0, 0, time.UTC)
			values := make([]int, api.JobResultPageSize+3)
			for i := range values {
				values[i] = i + 1
			}
			result, err := json.Marshal(values)
			mustHTTP(t, err)
			reason := "test job failed"
			seeded := []api.Job{
				{ID: 1, Type: "fixture", State: api.JobQueued, CreatedAt: created},
				{ID: 2, Type: "fixture", State: api.JobRunning, Progress: 0.375, Attempts: 2, CreatedAt: created},
				{ID: 3, Type: "fixture", State: api.JobSucceeded, Progress: 1, Attempts: 1, CreatedAt: created, Result: result},
				{ID: 4, Type: "fixture", State: api.JobFailed, Progress: 0.625, Attempts: 3, CreatedAt: created, Error: &api.Error{Code: api.Unavailable, Message: reason}},
			}
			for _, job := range seeded {
				var message *string
				if job.Error != nil {
					message = &reason
				}
				_, err := f.pool.Exec(ctx, `INSERT INTO jobs(id,type,input,state,progress,attempts,created_at,result,error)
    VALUES($1,$2,'{}',$3,$4,$5,$6,$7,$8)`, job.ID, job.Type, job.State, job.Progress, job.Attempts, job.CreatedAt, job.Result, message)
				mustHTTP(t, err)
			}
			get := func(id int64, offset int) api.Job {
				t.Helper()
				if entry == "app" {
					job, err := f.app.GetJob(ctx, api.GetJobRequest{JobID: id, Offset: offset})
					mustHTTP(t, err)
					return job
				}
				var job api.Job
				f.json(t, "GET", fmt.Sprintf("/jobs/%d?offset=%d", id, offset), "", http.StatusOK, &job)
				return job
			}
			list := func(state *api.JobState) []api.Job {
				t.Helper()
				if entry == "app" {
					result, err := f.app.ListJobs(ctx, api.ListJobsRequest{State: state})
					mustHTTP(t, err)
					return result.Jobs
				}
				path := "/jobs"
				if state != nil {
					path += "?state=" + string(*state)
				}
				var result api.ListJobsResult
				f.json(t, "GET", path, "", http.StatusOK, &result)
				return result.Jobs
			}
			cancel := func(id int64) api.Job {
				t.Helper()
				request := api.WriteRequest{ClientName: "test"}
				if entry == "app" {
					job, err := f.app.CancelJob(ctx, api.CancelJobRequest{JobID: id, WriteRequest: request})
					mustHTTP(t, err)
					return job
				}
				var job api.Job
				f.json(t, "POST", fmt.Sprintf("/jobs/%d/cancel", id), `{"client_name":"test"}`, http.StatusOK, &job)
				return job
			}
			running, succeeded, failed, queued := seeded[1], seeded[2], seeded[3], seeded[0]
			got := list(nil)
			if len(got) != 4 {
				t.Fatalf("unfiltered jobs = %+v", got)
			}
			for i, want := range []api.Job{failed, succeeded, running, queued} {
				want.Result = nil
				assertJob(t, got[i], want)
			}
			for _, want := range []api.Job{running, failed} {
				got := list(&want.State)
				if len(got) != 1 {
					t.Fatalf("filtered %s jobs = %+v", want.State, got)
				}
				assertJob(t, got[0], want)
			}
			assertJob(t, get(running.ID, 0), running)
			assertJob(t, get(failed.ID, 0), failed)
			firstPage := succeeded
			firstPage.Result, err = json.Marshal(values[:api.JobResultPageSize])
			mustHTTP(t, err)
			assertJob(t, get(succeeded.ID, 0), firstPage)
			lastPage := succeeded
			lastPage.Result, err = json.Marshal(values[api.JobResultPageSize:])
			mustHTTP(t, err)
			assertJob(t, get(succeeded.ID, api.JobResultPageSize), lastPage)
			lastPage.Result = []byte(`[]`)
			assertJob(t, get(succeeded.ID, len(values)), lastPage)
			queued.State = api.JobCancelled
			queued.CancelRequested = true
			assertJob(t, cancel(queued.ID), queued)
			assertJob(t, get(queued.ID, 0), queued)
			running.CancelRequested = true
			assertJob(t, cancel(running.ID), running)
			assertJob(t, get(running.ID, 0), running)
			assertJob(t, cancel(succeeded.ID), firstPage)
			assertJob(t, get(succeeded.ID, 0), firstPage)
			assertJob(t, cancel(failed.ID), failed)
			assertJob(t, get(failed.ID, 0), failed)
			cancelled := api.JobCancelled
			got = list(&cancelled)
			if len(got) != 1 {
				t.Fatalf("cancelled jobs = %+v", got)
			}
			assertJob(t, got[0], queued)
			var notFound api.Error
			if entry == "app" {
				_, err := f.app.CancelJob(ctx, api.CancelJobRequest{WriteRequest: api.WriteRequest{ClientName: "test"}, JobID: 99})
				if !errors.As(err, &notFound) {
					t.Fatalf("unknown cancellation error: %v", err)
				}
			} else {
				var response api.ErrorResponse
				f.json(t, "POST", "/jobs/99/cancel", `{"client_name":"test"}`, http.StatusNotFound, &response)
				notFound = response.Error
			}
			if notFound.Code != api.NotFound || notFound.Message != "job not found" {
				t.Fatalf("unknown cancellation = %+v", notFound)
			}
		})
	}
}

func assertJob(t *testing.T, got, want api.Job) {
	t.Helper()
	got.CreatedAt = got.CreatedAt.UTC()
	if got.Result != nil {
		var compact bytes.Buffer
		mustHTTP(t, json.Compact(&compact, got.Result))
		got.Result = compact.Bytes()
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("job %d = %+v (result %s, error %v), want %+v (result %s, error %v)", want.ID, got, got.Result, got.Error, want, want.Result, want.Error)
	}
}

func TestLibraryEquipmentValues(t *testing.T) {
	for _, entry := range []string{"app", "http"} {
		t.Run(entry, func(t *testing.T) {
			f := newLibraryHTTPFixture(t)
			call := func(reload bool) api.ListEquipmentResult {
				t.Helper()
				if entry == "app" {
					if reload {
						r, err := f.app.ReloadEquipment(t.Context(), api.ReloadEquipmentRequest{ClientName: "test"})
						mustHTTP(t, err)
						return r
					}
					r, err := f.app.ListEquipment(t.Context(), api.ListEquipmentRequest{})
					mustHTTP(t, err)
					return r
				}
				var r api.ListEquipmentResult
				if reload {
					f.json(t, "POST", "/equipment/reload", `{"client_name":"test"}`, http.StatusOK, &r)
				} else {
					f.json(t, "GET", "/equipment", "", http.StatusOK, &r)
				}
				return r
			}
			want := api.ListEquipmentResult{Profiles: []api.EquipmentProfile{}, Errors: []api.EquipmentIssue{}}
			check := func(reload bool) {
				t.Helper()
				if got := call(reload); !reflect.DeepEqual(got, want) {
					t.Fatalf("reload=%v equipment = %+v, want %+v", reload, got, want)
				}
			}
			check(false)
			mustHTTP(t, os.Mkdir(filepath.Join(f.equipmentDir, "cameras"), 0700))
			camera := filepath.Join(f.equipmentDir, "cameras", "test.toml")
			const profile = `id = "test-camera"
version = 1
raw_extensions = ["arw"]
enabled = true
[match]
make = "SONY"
model = "TEST"
`
			mustHTTP(t, os.WriteFile(camera, []byte(profile), 0600))
			calibrated := false
			want.Profiles = []api.EquipmentProfile{{ID: "test-camera", Kind: "camera", Version: 1, Enabled: true, ColorCalibrationAvailable: &calibrated}}
			check(true)
			check(false)
			mustHTTP(t, os.WriteFile(camera, []byte(strings.Replace(profile, `model = "TEST"`, `model = "TEST2"`, 1)), 0600))
			want.Errors = []api.EquipmentIssue{{File: "cameras/test.toml", Message: "profile version must increase from 1 when content changes"}}
			check(true)
			check(false)
			mustHTTP(t, os.WriteFile(camera, []byte(strings.Replace(profile, "version = 1", "version = 2", 1)), 0600))
			want.Profiles[0].Version = 2
			want.Errors = []api.EquipmentIssue{}
			check(true)
			check(false)
		})
	}
}

func TestLibraryPhotoAndFolderHTTPResponses(t *testing.T) {
	f := newLibraryHTTPFixture(t)
	guard := originals.Guard(t, f.root.FS(), "frame.arw")
	raw, err := fixtures.SyntheticARW(21, fixtures.ValidARW)
	mustHTTP(t, err)
	path := filepath.Join(f.dir, "frame.arw")
	mustHTTP(t, os.WriteFile(path, raw, 0600))
	mustHTTP(t, guard.RecordAdditions("frame.arw"))
	st, err := os.Stat(path)
	mustHTTP(t, err)
	var photoID, fileID int64
	mustHTTP(t, f.pool.QueryRow(t.Context(), `WITH photo AS (
  INSERT INTO photos(quick_key,camera_make,camera_model,width,height,rating,revision)
  VALUES (decode(repeat('01',32),'hex'),'SONY','TEST',96,96,4,7) RETURNING id
 ) INSERT INTO photo_files(photo_id,root_id,rel_path,file_name,size,mtime)
 SELECT photo.id,r.id,'frame.arw','frame.arw',$1,$2 FROM photo,library_roots r RETURNING photo_id,id`, st.Size(), st.ModTime()).Scan(&photoID, &fileID))
	photoPath := fmt.Sprintf("/photos/%d", photoID)
	var photo api.Photo
	f.json(t, "GET", photoPath, "", http.StatusOK, &photo)
	if photo.ID != photoID || photo.Revision != 7 || photo.Rating != 4 || photo.Flag != api.FlagNone || photo.ColorLabel != api.ColorNone || photo.Metadata.CameraMake != "SONY" || photo.Metadata.CameraModel != "TEST" || photo.Metadata.Width != 96 || photo.DevelopStatus != "no_profile" || len(photo.Files) != 1 {
		t.Fatalf("photo = %+v", photo)
	}
	file := photo.Files[0]
	if file.ID != fileID || file.Root != "photos" || file.Computer != "server" || file.RelPath != "frame.arw" || file.FileName != "frame.arw" || file.Size != st.Size() || !file.MTime.Equal(st.ModTime().Truncate(time.Microsecond)) || !file.Available {
		t.Fatalf("original = %+v", file)
	}
	preview := f.request(t, "GET", photoPath+"/thumbnail", "")
	if preview.Code != http.StatusOK || preview.Header().Get("Content-Type") != "image/jpeg" || preview.Header().Get("Cache-Control") != "private, no-cache" || preview.Header().Get("ETag") == "" {
		t.Fatalf("preview: %d %v", preview.Code, preview.Header())
	}
	image, err := jpeg.Decode(preview.Body)
	mustHTTP(t, err)
	if image.Bounds().Dx() != 96 || image.Bounds().Dy() != 96 {
		t.Fatalf("JPEG bounds: %v", image.Bounds())
	}
	want := api.LibraryFolder{Root: "photos", Path: ".", Computer: "server", PhotoCount: 1, Watched: true}
	var folders api.ListLibraryFoldersResult
	f.json(t, "GET", "/folders?root=photos&path=.&recursive=true", "", http.StatusOK, &folders)
	if !reflect.DeepEqual(folders.Folders, []api.LibraryFolder{want}) {
		t.Fatalf("folders = %+v", folders)
	}
	var update api.UpdateLibraryFolderResult
	f.json(t, "POST", "/folders/update", `{"folder":{"root":"photos","path":"."},"action":"unwatch","client_name":"test"}`, http.StatusOK, &update)
	want.Watched = false
	if !reflect.DeepEqual(update, api.UpdateLibraryFolderResult{Folder: want}) {
		t.Fatalf("unwatch = %+v", update)
	}
	f.json(t, "GET", "/folders", "", http.StatusOK, &folders)
	if !reflect.DeepEqual(folders.Folders, []api.LibraryFolder{want}) {
		t.Fatalf("folders after unwatch = %+v", folders)
	}
}
