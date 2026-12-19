package fixtures

import (
	"context"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const CatalogPhotoCount = 100_000

// LoadCatalog loads a fresh migrated catalog with varied filter data, without
// creating files. It reserves photo IDs and uses COPY in one transaction.
func LoadCatalog(ctx context.Context, pool *pgxpool.Pool, seed uint64) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var root int64
	err = tx.QueryRow(ctx, `INSERT INTO library_roots (computer_id,name,path)
  SELECT id,'generated','/generated' FROM computers WHERE name='server' RETURNING id`).Scan(&root)
	if err != nil {
		return fmt.Errorf("seed root: %w", err)
	}
	rows, err := tx.Query(ctx, `SELECT nextval(pg_get_serial_sequence('photos','id')) FROM generate_series(1,$1::integer)`, CatalogPhotoCount)
	if err != nil {
		return fmt.Errorf("reserve photo IDs: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return fmt.Errorf("reserve photo IDs: %w", err)
	}
	random := rand.New(rand.NewPCG(seed, 0))
	flags := [...]string{"none", "pick", "reject"}
	labels := [...]string{"none", "red", "yellow", "green", "blue", "purple"}
	cameras := [...]string{"Example A", "Example B", "Example C"}
	lenses := [...]string{"24mm", "35mm", "50mm", "85mm"}
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	_, err = tx.CopyFrom(ctx, pgx.Identifier{"photos"}, []string{"id", "quick_key", "rating", "flag", "color_label", "captured_at", "captured_local",
		"camera_make", "camera_model", "lens_name", "iso", "aperture", "shutter_seconds", "focal_mm", "orientation", "width", "height", "imported_at", "edited_at"},
		pgx.CopyFromSlice(len(ids), func(i int) ([]any, error) {
			captured := base.Add(time.Duration(random.IntN(365*24*60)) * time.Minute)
			imported := captured.Add(time.Hour)
			var edited *time.Time
			if random.IntN(4) == 0 {
				value := imported.Add(time.Hour)
				edited = &value
			}
			width, height := 6000, 4000
			if random.IntN(3) == 0 {
				width, height = height, width
			}
			quick := make([]byte, 32)
			little.PutUint64(quick, seed)
			little.PutUint64(quick[8:], uint64(i))
			focal := [...]float64{24, 35, 50, 85}
			lens := random.IntN(len(lenses))
			return []any{ids[i], quick, random.IntN(6), flags[random.IntN(len(flags))], labels[random.IntN(len(labels))], captured, captured,
				"Yeuta", cameras[random.IntN(len(cameras))], lenses[lens], 100 << random.IntN(7), 2 + float64(random.IntN(12))/2,
				1 / float64(int(25)<<random.IntN(7)), focal[lens], 1, width, height, imported, edited}, nil
		}))
	if err != nil {
		return fmt.Errorf("copy photos: %w", err)
	}
	_, err = tx.CopyFrom(ctx, pgx.Identifier{"photo_files"}, []string{"photo_id", "root_id", "rel_path", "file_name", "size", "mtime", "available", "last_seen_at"},
		pgx.CopyFromSlice(len(ids), func(i int) ([]any, error) {
			name := fmt.Sprintf("frame-%06d.arw", i)
			return []any{ids[i], root, fmt.Sprintf("folder-%02d/%s", i%24, name), name, 50_000_000 + i, base, i%37 != 0, base}, nil
		}))
	if err != nil {
		return fmt.Errorf("copy photo files: %w", err)
	}
	tagNames := [...]string{"city", "coast", "forest", "portrait"}
	var tags [len(tagNames)]int64
	for i, name := range tagNames {
		if err := tx.QueryRow(ctx, `INSERT INTO tags (name) VALUES ($1) RETURNING id`, name).Scan(&tags[i]); err != nil {
			return fmt.Errorf("seed tags: %w", err)
		}
	}
	_, err = tx.CopyFrom(ctx, pgx.Identifier{"photo_tags"}, []string{"photo_id", "tag_id"},
		pgx.CopyFromSlice(len(ids)/2, func(i int) ([]any, error) { return []any{ids[2*i], tags[i%len(tags)]}, nil }))
	if err != nil {
		return fmt.Errorf("copy photo tags: %w", err)
	}
	return tx.Commit(ctx)
}
