package catalog_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/sinkerine/yeuta/internal/catalog"
	"github.com/sinkerine/yeuta/internal/equipment"
	"github.com/sinkerine/yeuta/tests/fixtures"
	"github.com/sinkerine/yeuta/tests/testdb"
)

func TestRematchEquipment(t *testing.T) {
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, testdb.Open(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := catalog.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if err := fixtures.LoadCatalog(ctx, pool, 17); err != nil {
		t.Fatal(err)
	}
	const setup = `UPDATE photos SET camera_make = ' YEUTA ', camera_model = 'example a',
    lens_name = CASE WHEN id = 5 THEN 'unknown' ELSE ' 35MM ' END,
    lens_profile_override = CASE WHEN id = 1 THEN 'manual' END,
    develop_status = CASE id WHEN 2 THEN 'corrupt' WHEN 3 THEN 'unsupported_raw' ELSE 'no_profile' END,
    error = CASE WHEN id IN (2,3) THEN 'original reason' END`
	if _, err := pool.Exec(ctx, setup); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	p, err := equipment.Reload(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	write := func(file, data string) {
		t.Helper()
		path := filepath.Join(dir, file)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const camera = "id = 'synthetic'\nversion = 1\nenabled = true\nraw_extensions = ['arw']\n[match]\nmake = 'Yeuta'\nmodel = 'Example A'\n"
	write("cameras/synthetic.toml", camera)
	write("lenses/synthetic.toml", "id = 'auto'\nversion = 1\nenabled = true\n[match]\nlens_name = '35mm'\ncamera = 'synthetic'\n")
	p, err = equipment.Reload(dir, p)
	if err != nil {
		t.Fatal(err)
	}
	rematch := func(want int64) {
		t.Helper()
		got, err := catalog.RematchEquipment(ctx, pool, p)
		if got != want || err != nil {
			t.Fatalf("rematched %d, want %d: %v", got, want, err)
		}
	}
	rematch(fixtures.CatalogPhotoCount)
	assert := func(id int, camera, lens, override, status, reason string, revision int64) {
		t.Helper()
		var c, l, o, s, e string
		var r int64
		err := pool.QueryRow(ctx, `SELECT coalesce(camera_profile_id, ''), coalesce(lens_profile_id, ''), coalesce(lens_profile_override, ''), develop_status, coalesce(error, ''), revision FROM photos WHERE id=$1`, id).Scan(&c, &l, &o, &s, &e, &r)
		if err != nil || c != camera || l != lens || o != override || s != status || e != reason || r != revision {
			t.Fatalf("photo %d: got %q %q %q %q %q revision %d: %v", id, c, l, o, s, e, r, err)
		}
	}
	assert(1, "synthetic", "manual", "manual", "ready", "", 1)
	assert(2, "synthetic", "auto", "", "corrupt", "original reason", 1)
	assert(3, "synthetic", "auto", "", "unsupported_raw", "original reason", 1)
	assert(4, "synthetic", "auto", "", "ready", "", 1)
	assert(5, "synthetic", "", "", "ready", "", 1)
	rematch(0)
	if err := os.Remove(filepath.Join(dir, "cameras/synthetic.toml")); err != nil {
		t.Fatal(err)
	}
	p, err = equipment.Reload(dir, p)
	if err != nil {
		t.Fatal(err)
	}
	rematch(fixtures.CatalogPhotoCount)
	assert(1, "", "manual", "manual", "no_profile", "no matching camera profile", 2)
	assert(2, "", "", "", "corrupt", "original reason", 2)
	assert(3, "", "", "", "unsupported_raw", "original reason", 2)
	assert(4, "", "", "", "no_profile", "no matching camera profile", 2)
}
