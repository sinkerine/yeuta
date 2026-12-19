package catalog_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/host"
	"github.com/sinkerine/yeuta/internal/ingest"
)

func TestFilesWatchedFoldersAndScanState(t *testing.T) {
	ctx, pool, files, _, _, _ := setupFiles(t)
	for _, query := range []string{
		`INSERT INTO computers(id,name,kind) VALUES ('00000000-0000-0000-0000-000000000002','other computer','desktop')`,
		`INSERT INTO library_roots(computer_id,name,path) SELECT id,'remote','/fixture' FROM computers WHERE name='other computer'`,
		`INSERT INTO watched_folders(root_id,rel_path,enabled) SELECT id,'.',true FROM library_roots WHERE name='remote'`,
		`INSERT INTO watched_folders(root_id,rel_path,enabled) SELECT id,'paused',false FROM library_roots WHERE name='incoming'`,
	} {
		if _, err := pool.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	folders, err := files.WatchedFolders(ctx)
	if err != nil || len(folders) != 2 {
		t.Fatalf("folders=%+v err=%v", folders, err)
	}
	if folders[0].Folder.Root != "incoming" || folders[0].Folder.Path != "." || !folders[0].Enabled || folders[0].LastScanAt != nil || folders[1].Folder.Path != "paused" || folders[1].Enabled {
		t.Fatalf("folders=%+v", folders)
	}
	finished := time.Unix(1750000000, 0).UTC()
	for _, reason := range []string{"scan failed", ""} {
		if err := files.RecordScan(ctx, folders[0].Folder, finished, reason); err != nil {
			t.Fatal(err)
		}
		got, err := files.WatchedFolders(ctx)
		if err != nil || len(got) != 2 || got[0].LastScanAt == nil || !got[0].LastScanAt.Equal(finished) || got[0].LastError != reason {
			t.Fatalf("scan state=%+v err=%v", got, err)
		}
		finished = finished.Add(time.Second)
	}
	var apiErr api.Error
	if err := files.RecordScan(ctx, api.FolderRef{Root: "remote", Path: "."}, finished, ""); !errors.As(err, &apiErr) || apiErr.Code != api.NotFound {
		t.Fatalf("remote scan: %v", err)
	}
}

func TestFilesReportRecordedHash(t *testing.T) {
	ctx, _, files, dir, open, _ := setupFiles(t)
	key := host.FileKey{Root: "incoming", RelPath: "one.arw"}
	if err := os.WriteFile(filepath.Join(dir, key.RelPath), []byte("generated original"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, want := range []bool{false, true} {
		file, err := ingest.Identify(ctx, files, open, host.Observation{Key: key})
		if err != nil || file.HasContentHash != want {
			t.Fatalf("identify: %+v %v; want hash=%v", file, err, want)
		}
		listed, err := files.ObservedFiles(ctx, api.FolderRef{Root: key.Root, Path: "."})
		if err != nil || len(listed) != 1 || listed[0] != file {
			t.Fatalf("scan: %+v %v; want %+v", listed, err, file)
		}
		listed, err = files.LocalFiles(ctx, file.PhotoID)
		if err != nil || len(listed) != 1 || listed[0] != file {
			t.Fatalf("local: %+v %v; want %+v", listed, err, file)
		}
		if !want {
			if _, err := files.RecordContentHash(ctx, file, shaTest(t, ctx, open, key)); err != nil {
				t.Fatal(err)
			}
		}
	}
}
