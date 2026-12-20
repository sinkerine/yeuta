package catalog

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/sinkerine/yeuta/api"
)

// RootConfig describes one root already validated by the configuration loader.
type RootConfig struct {
	Name         string
	Path         string
	ReadOnly     bool
	UploadTarget bool
}

// SyncRoots mirrors the server's configured roots and preserves root IDs and
// file history. Removed roots with historical references stay in the database,
// but no longer have available files or qualify as upload targets.
func (f *Files) SyncRoots(ctx context.Context, roots []RootConfig) error {
	names := make([]string, 0, len(roots))
	seen := make(map[string]bool, len(roots))
	for _, root := range roots {
		if root.Name == "" || !filepath.IsAbs(root.Path) || seen[root.Name] {
			return fmt.Errorf("invalid or duplicate configured root %q", root.Name)
		}
		seen[root.Name] = true
		names = append(names, root.Name)
	}
	return pgx.BeginFunc(ctx, f.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT id FROM computers WHERE id=$1 FOR UPDATE`, f.computerID); err != nil {
			return err
		}
		var photoIDs, rootIDs []int64
		for _, root := range roots {
			// Do not use observations from an old directory until the new one is scanned.
			ids, err := changedIDs(ctx, tx, `UPDATE photo_files p SET available=false FROM library_roots r
    WHERE p.root_id=r.id AND r.computer_id=$1 AND r.name=$2 AND r.path<>$3 AND p.available RETURNING p.photo_id`, f.computerID, root.Name, root.Path)
			if err != nil {
				return err
			}
			photoIDs = append(photoIDs, ids...)
			var id int64
			err = tx.QueryRow(ctx, `INSERT INTO library_roots(computer_id,name,path,read_only,is_upload_target)
    VALUES ($1,$2,$3,$4,$5) ON CONFLICT (name) DO UPDATE SET
    path=excluded.path, read_only=excluded.read_only, is_upload_target=excluded.is_upload_target
    WHERE library_roots.computer_id=excluded.computer_id AND
    (library_roots.path,library_roots.read_only,library_roots.is_upload_target)
      IS DISTINCT FROM (excluded.path,excluded.read_only,excluded.is_upload_target)
    RETURNING id`, f.computerID, root.Name, root.Path, root.ReadOnly, root.UploadTarget).Scan(&id)
			if errors.Is(err, pgx.ErrNoRows) {
				id, err = f.rootID(ctx, tx, root.Name)
				if err != nil {
					return fmt.Errorf("cannot sync unchanged or conflicting root %q: %w", root.Name, err)
				}
			} else if err != nil {
				return err
			} else {
				rootIDs = append(rootIDs, id)
			}
			if root.UploadTarget {
				tag, err := tx.Exec(ctx, `INSERT INTO watched_folders(root_id,rel_path,enabled) VALUES ($1,'.',true) ON CONFLICT DO NOTHING`, id)
				if err != nil {
					return err
				}
				if tag.RowsAffected() != 0 {
					rootIDs = append(rootIDs, id)
				}
			}
		}
		ids, err := changedIDs(ctx, tx, `UPDATE photo_files p SET available=false FROM library_roots r
   WHERE p.root_id=r.id AND r.computer_id=$1 AND NOT (r.name=ANY($2::text[])) AND p.available RETURNING p.photo_id`, f.computerID, names)
		if err != nil {
			return err
		}
		photoIDs = append(photoIDs, ids...)
		// Delete unreferenced roots first so an ID isn't reported for both disable and delete.
		ids, err = changedIDs(ctx, tx, `DELETE FROM library_roots r WHERE r.computer_id=$1 AND NOT (r.name=ANY($2::text[]))
   AND NOT EXISTS (SELECT 1 FROM photo_files p WHERE p.root_id=r.id)
   AND NOT EXISTS (SELECT 1 FROM watched_folders w WHERE w.root_id=r.id) RETURNING r.id`, f.computerID, names)
		if err != nil {
			return err
		}
		rootIDs = append(rootIDs, ids...)
		ids, err = changedIDs(ctx, tx, `UPDATE library_roots SET read_only=true,is_upload_target=false
   WHERE computer_id=$1 AND NOT (name=ANY($2::text[])) AND (NOT read_only OR is_upload_target) RETURNING id`, f.computerID, names)
		if err != nil {
			return err
		}
		rootIDs = append(rootIDs, ids...)
		slices.Sort(photoIDs)
		if err := recordChange(ctx, tx, api.ChangePhoto, slices.Compact(photoIDs), "availability"); err != nil {
			return err
		}
		slices.Sort(rootIDs)
		return recordChange(ctx, tx, api.ChangeFolder, slices.Compact(rootIDs))
	})
}

func changedIDs(ctx context.Context, tx pgx.Tx, sql string, args ...any) ([]int64, error) {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}
