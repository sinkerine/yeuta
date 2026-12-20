package catalog_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/sinkerine/yeuta/internal/catalog"
	"github.com/sinkerine/yeuta/tests/testdb"
)

func TestPhase1Schema(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, testdb.Open(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	for range 2 {
		if err := catalog.Migrate(ctx, pool); err != nil {
			t.Fatal(err)
		}
	}
	var versions []int64
	if err := pool.QueryRow(ctx, `SELECT array_agg(version_id ORDER BY version_id) FROM goose_db_version WHERE version_id>0 AND is_applied`).Scan(&versions); err != nil || !slices.Equal(versions, []int64{1}) {
		t.Fatalf("Phase 1 migration versions: %v (%v)", versions, err)
	}
	var tables []string
	err = pool.QueryRow(ctx, `SELECT array_agg(tablename ORDER BY tablename) FROM pg_tables WHERE schemaname='public' AND tablename!='goose_db_version'`).Scan(&tables)
	want := []string{"applied_changes", "collection_photos", "collections", "computers", "jobs", "library_roots", "operation_items", "operations", "photo_files", "photo_tags", "photos", "tags", "watched_folders"}
	if err != nil || !slices.Equal(tables, want) {
		t.Fatalf("tables = %v, want %v: %v", tables, want, err)
	}
	var server string
	err = pool.QueryRow(ctx, `SELECT id::text FROM computers WHERE name='server' AND kind='server' AND (SELECT count(*) FROM computers)=1`).Scan(&server)
	if err != nil {
		t.Fatalf("first computer must be the server: %v", err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	reject := func(code, q string, args ...any) {
		t.Helper()
		_, err := pool.Exec(ctx, q, args...)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != code {
			t.Fatalf("%s: expected SQLSTATE %s, got %v", q, code, err)
		}
	}
	quick := make([]byte, 32)
	var photo int64
	if err := pool.QueryRow(ctx, `INSERT INTO photos (quick_key) VALUES ($1) RETURNING id`, quick).Scan(&photo); err != nil {
		t.Fatal(err)
	}
	for i := range 6 {
		exec(`INSERT INTO photos (quick_key,rating,flag,color_label) VALUES ($1,$2,$3,$4)`, quick, i,
			[]string{"none", "pick", "reject"}[i%3], []string{"none", "red", "yellow", "green", "blue", "purple"}[i])
	}
	for _, v := range []int{-1, 6} {
		reject("23514", `UPDATE photos SET rating=$1 WHERE id=$2`, v, photo)
	}
	reject("23514", `UPDATE photos SET flag='maybe' WHERE id=$1`, photo)
	reject("23514", `UPDATE photos SET color_label='orange' WHERE id=$1`, photo)
	reject("23514", `UPDATE photos SET state='trashed' WHERE id=$1`, photo)
	reject("23514", `UPDATE photos SET quick_key='\x01' WHERE id=$1`, photo)
	reject("23514", `UPDATE photos SET content_hash='\x01' WHERE id=$1`, photo)
	var pending int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM photos WHERE content_hash IS NULL`).Scan(&pending); err != nil || pending != 7 {
		t.Fatalf("pending hashes = %d: %v", pending, err)
	}
	exec(`UPDATE photos SET content_hash=$1 WHERE id=$2`, quick, photo)
	reject("23505", `INSERT INTO photos (quick_key,content_hash) VALUES ($1,$1)`, quick)
	const desktop = "00000000-0000-0000-0000-000000000011"
	exec(`INSERT INTO computers (id,name,kind) VALUES ($1,'desktop','desktop')`, desktop)
	exec(`INSERT INTO library_roots (computer_id,name,path) VALUES ($1,'first','/library'),($2,'second','/library')`, server, desktop)
	reject("23505", `INSERT INTO library_roots (computer_id,name,path) VALUES ($1,'first','/other')`, desktop)
	insertFile := `INSERT INTO photo_files (photo_id,root_id,rel_path,file_name,size,mtime)
 SELECT $1,id,$2,'frame.arw',1,now() FROM library_roots WHERE name=$3`
	exec(insertFile, photo, "folder/frame.arw", "first")
	exec(insertFile, photo, "folder/frame.arw", "second")
	exec(insertFile, photo, "other/frame.arw", "first")
	reject("23505", insertFile, photo, "folder/frame.arw", "first")
	const change = "00000000-0000-0000-0000-000000000012"
	const apply = `INSERT INTO applied_changes (change_id,computer_id,request,result) VALUES ($1,$2,'example request','{"ok":true}')`
	reject("23502", `INSERT INTO applied_changes(change_id,computer_id,result) VALUES ($1,$2,'{}')`, change, server)
	exec(apply, change, server)
	reject("23505", apply, change, desktop)
	reject("23503", apply, "00000000-0000-0000-0000-000000000013", "00000000-0000-0000-0000-000000000014")
	var applied bool
	if err := pool.QueryRow(ctx, `SELECT (result->>'ok')::boolean AND request='example request' FROM applied_changes WHERE change_id=$1`, change).Scan(&applied); err != nil || !applied {
		t.Fatalf("applied result = %t: %v", applied, err)
	}
	exec(`INSERT INTO tags (name) VALUES ('Harbor')`)
	reject("23505", `INSERT INTO tags (name) VALUES ('harbor')`)
	for _, statement := range []string{
		`INSERT INTO collections (name,kind,filter) VALUES ('invalid','manual','{}')`,
		`INSERT INTO collections (name,kind) VALUES ('invalid','smart')`,
	} {
		reject("23514", statement)
	}
	exec(`INSERT INTO tags(name) VALUES ('Straße')`)
	reject("23505", `INSERT INTO tags(name) VALUES ('STRASSE')`)
	var collectionID, next, operationID int64
	if err := pool.QueryRow(ctx, `INSERT INTO collections(name,kind) VALUES('Album','manual') RETURNING id,next_position`).Scan(&collectionID, &next); err != nil || next != 0 {
		t.Fatalf("collection initial position %d: %v", next, err)
	}
	exec(`INSERT INTO operations(type,source,collection_id) VALUES ('update_collection','system',$1)`, collectionID)
	exec(`DELETE FROM collections WHERE id=$1`, collectionID)
	if err := pool.QueryRow(ctx, `SELECT collection_id FROM operations`).Scan(&operationID); err != nil || operationID != collectionID {
		t.Fatalf("operation collection identity %d: %v", operationID, err)
	}
	exec(`INSERT INTO operation_items (operation_id,photo_id) SELECT id,$1 FROM operations`, photo)
	exec(`DELETE FROM photo_files WHERE photo_id=$1`, photo)
	exec(`DELETE FROM photos WHERE id=$1`, photo)
	if err := pool.QueryRow(ctx, `SELECT photo_id FROM operation_items`).Scan(&photo); err != nil {
		t.Fatalf("operation item must survive photo deletion: %v", err)
	}
}

func TestPhase1SearchIndexes(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, testdb.Open(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := catalog.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	rows, err := pool.Query(ctx, `SELECT indexdef FROM pg_indexes WHERE schemaname='public' AND indexdef LIKE '%gin_trgm_ops%' ORDER BY indexname`)
	if err != nil {
		t.Fatal(err)
	}
	trigrams, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(trigrams) != 5 {
		t.Fatalf("expected five trigram indexes, got %v: %v", trigrams, err)
	}
	for _, field := range []string{"captured_local", "imported_at", "edited_at", "rating", "flag", "color_label", "camera_model", "lens_name", "iso", "aperture", "shutter_seconds", "focal_mm", "width", "height", "orientation"} {
		var exists bool
		pattern := fmt.Sprintf("%%(%s, id)%%WHERE (state = %%active%%)", field)
		err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_indexes WHERE tablename='photos' AND indexdef LIKE $1)`, pattern).Scan(&exists)
		if err != nil || !exists {
			t.Errorf("missing active %s/id index: %v", field, err)
		}
	}
}
