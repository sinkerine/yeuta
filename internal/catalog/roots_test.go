package catalog_test

import (
	"testing"

	"github.com/sinkerine/yeuta/internal/catalog"
)

func TestSyncRoots(t *testing.T) {
	ctx, pool, files, _, _, _ := setupFiles(t)
	var oldID int64
	if err := pool.QueryRow(ctx, "SELECT id FROM library_roots WHERE name='incoming'").Scan(&oldID); err != nil {
		t.Fatal(err)
	}
	if err := files.SyncRoots(ctx, []catalog.RootConfig{{Name: "incoming", Path: "/example/updated", ReadOnly: true}, {Name: "other", Path: "/example/other", UploadTarget: true}}); err != nil {
		t.Fatal(err)
	}
	var id int64
	var path string
	var readOnly, upload bool
	if err := pool.QueryRow(ctx, "SELECT id,path,read_only,is_upload_target FROM library_roots WHERE name='incoming'").Scan(&id, &path, &readOnly, &upload); err != nil || id != oldID || path != "/example/updated" || !readOnly || upload {
		t.Fatalf("root mirror: %d %s %v %v %v", id, path, readOnly, upload, err)
	}
	if _, err := pool.Exec(ctx, `WITH remote AS (INSERT INTO computers(name,kind) VALUES ('fixture-desktop','desktop') RETURNING id)
 INSERT INTO library_roots(computer_id,name,path) SELECT id,'remote','/example' FROM remote`); err != nil {
		t.Fatal(err)
	}
	if err := files.SyncRoots(ctx, []catalog.RootConfig{{Name: "incoming", Path: "/example/should-rollback"}, {Name: "remote", Path: "/example/wrong"}}); err == nil {
		t.Fatal("overwrote remote root")
	}
	if err := pool.QueryRow(ctx, "SELECT path FROM library_roots WHERE id=$1", oldID).Scan(&path); err != nil || path != "/example/updated" {
		t.Fatalf("partial root update: %s %v", path, err)
	}
}

func TestSyncRootsLeavesUnchangedRow(t *testing.T) {
	ctx, pool, files, dir, _, _ := setupFiles(t)
	var before, after string
	const version = `SELECT xmin::text FROM library_roots WHERE name='incoming'`
	if err := pool.QueryRow(ctx, version).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if err := files.SyncRoots(ctx, []catalog.RootConfig{{Name: "incoming", Path: dir, UploadTarget: true}}); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, version).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if before != after {
		t.Fatalf("unchanged root was written: %s -> %s", before, after)
	}
}

func TestSyncRootsRegistersUploadTargetWithoutReenabling(t *testing.T) {
	ctx, pool, files, dir, _, _ := setupFiles(t)
	roots := []catalog.RootConfig{{Name: "new-target", Path: dir, UploadTarget: true}}
	for _, want := range []bool{true, false} {
		if err := files.SyncRoots(ctx, roots); err != nil {
			t.Fatal(err)
		}
		var enabled bool
		err := pool.QueryRow(ctx, `SELECT w.enabled FROM watched_folders w JOIN library_roots r ON w.root_id=r.id WHERE r.name='new-target' AND w.rel_path='.'`).Scan(&enabled)
		if err != nil || enabled != want {
			t.Fatalf("root watch = %v, %v; want %v", enabled, err, want)
		}
		if _, err := pool.Exec(ctx, `UPDATE watched_folders SET enabled=false WHERE root_id=(SELECT id FROM library_roots WHERE name='new-target')`); err != nil {
			t.Fatal(err)
		}
	}
}
