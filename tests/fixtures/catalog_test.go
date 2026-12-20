package fixtures_test

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/sinkerine/yeuta/internal/catalog"
	"github.com/sinkerine/yeuta/tests/fixtures"
	"github.com/sinkerine/yeuta/tests/testdb"
)

func TestLoadCatalog(t *testing.T) {
	t.Parallel()
	pool, err := pgxpool.New(t.Context(), testdb.Open(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := catalog.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := fixtures.LoadCatalog(t.Context(), pool, 42); err != nil {
		t.Fatal(err)
	}
	t.Logf("loaded the catalog in %s", time.Since(start))
	var photos, ratings, flags, colors, cameras, lenses, days, isos, edited int
	err = pool.QueryRow(t.Context(), `SELECT count(*), count(DISTINCT rating), count(DISTINCT flag),
 count(DISTINCT color_label), count(DISTINCT camera_model), count(DISTINCT lens_name),
 count(DISTINCT captured_local::date), count(DISTINCT iso), count(edited_at) FROM photos`).Scan(&photos, &ratings, &flags, &colors, &cameras, &lenses, &days, &isos, &edited)
	if err != nil {
		t.Fatal(err)
	}
	if photos != 100_000 || ratings != 6 || flags != 3 || colors != 6 || cameras < 2 || lenses < 2 || days < 2 || isos < 2 || edited == 0 || edited == photos {
		t.Fatalf("unexpected coverage: photos=%d ratings=%d flags=%d colors=%d cameras=%d lenses=%d days=%d isos=%d edited=%d", photos, ratings, flags, colors, cameras, lenses, days, isos, edited)
	}
	var files, folders, tagged int
	err = pool.QueryRow(t.Context(), `SELECT count(*), count(DISTINCT split_part(rel_path,'/',1)), (SELECT count(*) FROM photo_tags) FROM photo_files`).Scan(&files, &folders, &tagged)
	if err != nil || files != photos || folders < 2 || tagged == 0 || tagged == photos {
		t.Fatalf("files=%d folders=%d tagged=%d: %v", files, folders, tagged, err)
	}
}
