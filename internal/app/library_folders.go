package app

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/change"
	"github.com/sinkerine/yeuta/internal/ingest"
	"github.com/sinkerine/yeuta/internal/jobs"
)

type folderQuerier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

func normalizeFolder(f api.FolderRef) (api.FolderRef, error) {
	if f.Path == "" {
		f.Path = "."
	}
	if f.Root == "" || !fs.ValidPath(f.Path) || strings.ContainsAny(f.Path, "\\\x00") {
		return f, invalid("folder must be a relative path within a library root")
	}
	return f, nil
}

func (l *Library) ListLibraryFolders(ctx context.Context, req api.ListLibraryFoldersRequest) (api.ListLibraryFoldersResult, error) {
	folders, err := l.listFolders(ctx, l.pool, req.Folder)
	return api.ListLibraryFoldersResult{Folders: folders}, err
}

func (l *Library) listFolders(ctx context.Context, q folderQuerier, ref *api.FolderRef) ([]api.LibraryFolder, error) {
	root, path, recursive := "", ".", true
	if ref != nil {
		f, err := normalizeFolder(*ref)
		if err != nil {
			return nil, err
		}
		root, path, recursive = f.Root, f.Path, f.Recursive
	}
	// Aggregate each distinct photo once per ancestor. No per-folder queries or
	// prefix joins against the photo table, even if there are many subfolders.
	rows, err := q.Query(ctx, `WITH RECURSIVE roots AS (
   SELECT r.id,r.name,c.name AS computer FROM library_roots r JOIN computers c ON c.id=r.computer_id WHERE $1='' OR r.name=$1
 ), memberships AS (
   SELECT DISTINCT f.root_id, f.photo_id, coalesce(nullif(regexp_replace(f.rel_path,'/?[^/]+$',''),''),'.') AS path
   FROM photo_files f JOIN roots r ON r.id=f.root_id
   UNION
   SELECT root_id,photo_id,coalesce(nullif(regexp_replace(path,'/?[^/]+$',''),''),'.') FROM memberships WHERE path<>'.'
 ), counts AS (
   SELECT root_id,path,count(*) AS n FROM memberships GROUP BY root_id,path
 ), folder_paths AS (
   SELECT id AS root_id,'.'::text AS path FROM roots UNION SELECT root_id,path FROM counts
   UNION SELECT w.root_id,w.rel_path FROM watched_folders w JOIN roots r ON r.id=w.root_id
 ) SELECT r.name,f.path,r.computer,coalesce(c.n,0),coalesce(w.enabled,false),w.last_scan_at,coalesce(w.last_error,'')
 FROM folder_paths f JOIN roots r ON r.id=f.root_id LEFT JOIN counts c USING (root_id,path)
 LEFT JOIN watched_folders w ON (w.root_id,w.rel_path)=(f.root_id,f.path)
 WHERE f.path=$2 OR ($3 AND ($2='.' OR starts_with(f.path,$2||'/')))
 ORDER BY r.name,f.path`, root, path, recursive)
	if err != nil {
		return nil, err
	}
	folders, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (api.LibraryFolder, error) {
		var f api.LibraryFolder
		err := row.Scan(&f.Root, &f.Path, &f.Computer, &f.PhotoCount, &f.Watched, &f.LastScanAt, &f.LastError)
		if err == nil && l.problems != nil {
			f.Problems = l.problems(api.FolderRef{Root: f.Root, Path: f.Path})
		}
		return f, err
	})
	if err == nil && ref != nil && len(folders) == 0 {
		return nil, notFound("library folder not found")
	}
	return folders, err
}

func (l *Library) UpdateLibraryFolder(ctx context.Context, req api.UpdateLibraryFolderRequest) (api.UpdateLibraryFolderResult, error) {
	return applyChange(ctx, l.pool, req.WriteRequest, func(tx pgx.Tx) (api.UpdateLibraryFolderResult, error) {
		var result api.UpdateLibraryFolderResult
		f, err := normalizeFolder(req.Folder)
		if err != nil {
			return result, err
		}
		if req.Action != api.FolderActionWatch && req.Action != api.FolderActionUnwatch && req.Action != api.FolderActionRescan {
			return result, invalid("action must be watch, unwatch or rescan")
		}
		dir, ok := l.roots[f.Root]
		if !ok {
			return result, notFound("configured library root not found")
		}
		if req.Action != api.FolderActionUnwatch {
			root, err := os.OpenRoot(dir)
			if err != nil {
				return result, api.Error{Code: api.Unavailable, Message: "library root is not accessible"}
			}
			st, err := root.Stat(f.Path)
			_ = root.Close()
			if err != nil || !st.IsDir() {
				return result, invalid("folder is not an accessible directory inside the root")
			}
		}
		var rootID int64
		err = tx.QueryRow(ctx, `SELECT r.id FROM library_roots r JOIN computers c ON c.id=r.computer_id WHERE c.kind='server' AND r.name=$1`, f.Root).Scan(&rootID)
		if errors.Is(err, pgx.ErrNoRows) {
			return result, notFound("configured library root not found")
		}
		if err != nil {
			return result, err
		}
		if req.Action == api.FolderActionRescan {
			if _, err = tx.Exec(ctx, `INSERT INTO watched_folders(root_id,rel_path,enabled) VALUES($1,$2,false) ON CONFLICT DO NOTHING`, rootID, f.Path); err != nil {
				return result, err
			}
			f.Recursive = false
			input, err := json.Marshal(f)
			if err != nil {
				return result, err
			}
			id, err := jobs.EnqueueTx(ctx, tx, ingest.ScanJob, 0, input)
			if err != nil {
				return result, err
			}
			result.JobID = &id
		} else {
			if _, err = tx.Exec(ctx, `INSERT INTO watched_folders(root_id,rel_path,enabled) VALUES($1,$2,$3)
    ON CONFLICT(root_id,rel_path) DO UPDATE SET enabled=excluded.enabled`, rootID, f.Path, req.Action == api.FolderActionWatch); err != nil {
				return result, err
			}
			if _, err = jobs.EnqueueTx(ctx, tx, ingest.ScanJob, 0, json.RawMessage(`{}`)); err != nil {
				return result, err
			}
		}
		if err = change.Record(ctx, tx, api.ChangeEvent{Kind: api.ChangeFolder, IDs: []int64{rootID}, Fields: []string{"watched"}, ClientID: req.ClientID}); err != nil {
			return result, err
		}
		f.Recursive = false
		folders, err := l.listFolders(ctx, tx, &f)
		if err != nil {
			return result, err
		}
		result.Folder = folders[0]
		return result, nil
	}, req)
}
