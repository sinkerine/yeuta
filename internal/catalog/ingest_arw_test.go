package catalog_test

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/sinkerine/yeuta/internal/equipment"
	"github.com/sinkerine/yeuta/internal/host"
	"github.com/sinkerine/yeuta/internal/ingest"
	"github.com/sinkerine/yeuta/tests/originals"
)

func TestIngestARW(t *testing.T) {
	for _, tc := range []struct {
		name, original, status, reason, camera string
		lossless, noProfiles                   bool
		limit                                  int64
	}{
		{name: "uncompressed", original: "first.ARW", status: "ready", camera: "sony-ilce-7cm2"},
		{name: "lossless", original: "second.arw", status: "ready", camera: "sony-ilce-7cm2", lossless: true},
		{name: "no profile", original: "first.arw", status: "no_profile", reason: "no matching camera profile", noProfiles: true},
		{name: "extension rejected", original: "first.raw", status: "unsupported_raw", reason: "RAW extension is not supported by the matching camera profile", camera: "sony-ilce-7cm2"},
		{name: "truncated", original: "short.arw", limit: 16},
		{name: "corrupt", original: "corrupt.arw", limit: -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, pool, files, dir, open, libraryFS := setupFiles(t)
			profileDir := "../../equipment"
			if tc.noProfiles {
				profileDir = t.TempDir()
			}
			profiles, err := equipment.Reload(profileDir, nil)
			if err != nil {
				t.Fatal(err)
			}
			key := host.FileKey{Root: "incoming", RelPath: tc.original}
			guard := originals.Guard(t, libraryFS, key.RelPath)
			input, err := os.Create(filepath.Join(dir, key.RelPath))
			if err != nil {
				t.Fatal(err)
			}
			if tc.limit < 0 {
				_, err = input.WriteString("not a TIFF file")
			} else {
				var source *os.File
				var openErr error
				if tc.lossless {
					source, openErr = os.Open("../../tests/fixtures/files/ilce-7cm2-lossless-l.arw")
				} else {
					source, openErr = os.Open("../../tests/fixtures/files/ilce-7cm2-uncompressed.arw")
				}
				if openErr != nil {
					t.Fatal(openErr)
				}
				defer func() { _ = source.Close() }()
				if tc.limit > 0 {
					_, err = io.CopyN(input, source, tc.limit)
				} else {
					_, err = io.Copy(input, source)
				}
			}
			if err := errors.Join(err, input.Close()); err != nil {
				t.Fatal(err)
			}
			if err := guard.RecordAdditions(key.RelPath); err != nil {
				t.Fatal(err)
			}
			original, err := open(key)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = original.Close() }()
			inspected, file, err := ingest.IngestARW(ctx, files, open, profiles, original, host.Observation{Key: key})
			if tc.limit != 0 {
				if err == nil || file.ID != 0 {
					t.Fatalf("invalid original: file=%+v, err=%v", file, err)
				}
				var count int
				if err = pool.QueryRow(ctx, `SELECT count(*) FROM photos`).Scan(&count); err != nil || count != 0 {
					t.Fatalf("photos=%d, err=%v", count, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if inspected.Metadata.CameraModel != "ILCE-7CM2" {
				t.Fatalf("metadata=%+v", inspected.Metadata)
			}
			var status, reason, camera string
			err = pool.QueryRow(ctx, `SELECT develop_status,coalesce(error,''),coalesce(camera_profile_id,'') FROM photos WHERE id=$1`, file.PhotoID).Scan(&status, &reason, &camera)
			if err != nil || status != tc.status || reason != tc.reason || camera != tc.camera {
				t.Fatalf("status=%q reason=%q camera=%q err=%v", status, reason, camera, err)
			}
		})
	}
}
