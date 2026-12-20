package catalog

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io/fs"
	"path"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/change"
	"github.com/sinkerine/yeuta/internal/host"
)

// Files implements the host catalog for a specific computer's originals.
type Files struct {
	pool       *pgxpool.Pool
	computerID string
}

var _ host.Catalog = (*Files)(nil)

// NewServerFiles binds file operations to the server row seeded by Migrate.
func NewServerFiles(ctx context.Context, pool *pgxpool.Pool) (*Files, error) {
	f := &Files{pool: pool}
	if err := pool.QueryRow(ctx, `SELECT id::text FROM computers WHERE kind='server'`).Scan(&f.computerID); err != nil {
		return nil, err
	}
	return f, nil
}

func (f *Files) WatchedFolders(ctx context.Context) ([]host.WatchedFolder, error) {
	rows, err := f.pool.Query(ctx, `SELECT r.name,w.rel_path,w.enabled,w.last_scan_at,coalesce(w.last_error,'')
  FROM watched_folders w JOIN library_roots r ON r.id=w.root_id
  WHERE r.computer_id=$1 ORDER BY r.name,w.rel_path`, f.computerID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (host.WatchedFolder, error) {
		var watch host.WatchedFolder
		err := row.Scan(&watch.Folder.Root, &watch.Folder.Path, &watch.Enabled, &watch.LastScanAt, &watch.LastError)
		return watch, err
	})
}

func (f *Files) RecordScan(ctx context.Context, folder api.FolderRef, at time.Time, reason string) error {
	return pgx.BeginFunc(ctx, f.pool, func(tx pgx.Tx) error {
		rootID, err := f.rootID(ctx, tx, folder.Root)
		if err != nil {
			return err
		}
		var changed bool
		err = tx.QueryRow(ctx, `WITH updated AS (
   UPDATE watched_folders SET last_scan_at=$3,last_error=NULLIF($4,'')
   WHERE root_id=$1 AND rel_path=$2 AND (last_scan_at,last_error) IS DISTINCT FROM ($3,NULLIF($4,''))
   RETURNING 1
  ) SELECT EXISTS (SELECT 1 FROM updated) FROM watched_folders WHERE root_id=$1 AND rel_path=$2`,
			rootID, folder.Path, at, reason).Scan(&changed)
		if errors.Is(err, pgx.ErrNoRows) {
			return api.Error{Code: api.NotFound, Message: "watched folder not found"}
		}
		if err != nil || !changed {
			return err
		}
		return recordChange(ctx, tx, api.ChangeFolder, []int64{rootID}, "last_scan_at", "last_error")
	})
}

func recordChange(ctx context.Context, tx pgx.Tx, kind api.ChangeKind, ids []int64, fields ...string) error {
	if len(ids) == 0 {
		return nil
	}
	return change.Record(ctx, tx, api.ChangeEvent{Kind: kind, IDs: ids, Fields: fields})
}

func (f *Files) ObservedFiles(ctx context.Context, folder api.FolderRef) ([]host.File, error) {
	prefix := folder.Path
	if prefix == "." {
		prefix = ""
	}
	if prefix != "" {
		if !validRelPath(prefix) {
			return nil, api.Error{Code: api.InvalidArgument, Message: "invalid scan folder"}
		}
		prefix += "/"
	}
	return f.queryFiles(ctx, `SELECT p.id,p.photo_id,r.name,p.rel_path,p.size,p.mtime,EXISTS (SELECT 1 FROM photos WHERE id=p.photo_id AND content_hash IS NOT NULL)
  FROM photo_files p JOIN library_roots r ON r.id=p.root_id
  WHERE r.computer_id=$1 AND r.name=$2 AND p.available AND starts_with(p.rel_path,$3)
  AND ($4 OR strpos(substr(p.rel_path,length($3)+1),'/')=0) ORDER BY p.rel_path`, f.computerID, folder.Root, prefix, folder.Recursive)
}

func validRelPath(value string) bool {
	return value != "." && fs.ValidPath(value) && !strings.ContainsAny(value, "\\\x00")
}

func (f *Files) queryFiles(ctx context.Context, sql string, args ...any) ([]host.File, error) {
	rows, err := f.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (host.File, error) {
		var file host.File
		err := row.Scan(&file.ID, &file.PhotoID, &file.Key.Root, &file.Key.RelPath, &file.Size, &file.MTime, &file.HasContentHash)
		return file, err
	})
}

func lockQuickKey(ctx context.Context, tx pgx.Tx, key []byte) error {
	// PostgreSQL takes 64-bit advisory keys. A collision here merely serializes
	// unrelated contenders; candidate lookup still uses all 32 bytes.
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(binary.BigEndian.Uint64(key)))
	return err
}

func (f *Files) ObserveFile(ctx context.Context, o host.Observation) (host.ObserveResult, error) {
	if !validRelPath(o.Key.RelPath) || o.Size < 0 || o.MTime.IsZero() {
		return host.ObserveResult{}, api.Error{Code: api.InvalidArgument, Message: "invalid file observation"}
	}
	var result host.ObserveResult
	err := pgx.BeginFunc(ctx, f.pool, func(tx pgx.Tx) error {
		if err := lockQuickKey(ctx, tx, o.QuickKey[:]); err != nil {
			return err
		}
		rootID, err := f.rootID(ctx, tx, o.Key.Root)
		if err != nil {
			return err
		}
		file, err := observedVersion(ctx, tx, rootID, o)
		if err != nil {
			return err
		}
		if file.ID != 0 {
			result.File = file
			return nil
		}
		photoID, candidates, err := findIdentity(ctx, tx, o)
		if err != nil {
			return err
		}
		if len(candidates) > 0 {
			result.Compare = candidates
			return nil
		}
		if photoID == 0 {
			photoID, err = insertPhoto(ctx, tx, o)
			if err != nil {
				return err
			}
		}
		result.File = host.File{Key: o.Key}
		var previousPhotoID *int64
		err = tx.QueryRow(ctx, `INSERT INTO photo_files(photo_id,root_id,rel_path,file_name,size,mtime)
   VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (root_id,rel_path) DO UPDATE SET
   photo_id=excluded.photo_id,size=excluded.size,mtime=excluded.mtime,available=true,last_seen_at=now()
   RETURNING new.id,new.photo_id,new.size,new.mtime,old.photo_id,
   EXISTS (SELECT 1 FROM photos WHERE id=$1 AND content_hash IS NOT NULL)`, photoID, rootID, o.Key.RelPath, path.Base(o.Key.RelPath), o.Size, o.MTime).
			Scan(&result.File.ID, &result.File.PhotoID, &result.File.Size, &result.File.MTime, &previousPhotoID, &result.File.HasContentHash)
		if err != nil {
			return err
		}
		ids := []int64{photoID}
		if previousPhotoID != nil && *previousPhotoID != photoID {
			ids = append(ids, *previousPhotoID)
		}
		return recordChange(ctx, tx, api.ChangePhoto, ids)
	})
	if err != nil {
		return host.ObserveResult{}, err
	}
	return result, nil
}

func (f *Files) rootID(ctx context.Context, tx pgx.Tx, name string) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx, `SELECT id FROM library_roots WHERE computer_id=$1 AND name=$2`, f.computerID, name).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, api.Error{Code: api.NotFound, Message: "root is not available on this computer"}
	}
	return id, err
}

func observedVersion(ctx context.Context, tx pgx.Tx, rootID int64, o host.Observation) (host.File, error) {
	file := host.File{Key: o.Key}
	var hash []byte
	var available bool
	err := tx.QueryRow(ctx, `SELECT f.id,f.photo_id,f.size,f.mtime,p.content_hash,f.available
  FROM photo_files f JOIN photos p ON p.id=f.photo_id
  WHERE f.root_id=$1 AND f.rel_path=$2 AND f.size=$3 AND f.mtime=$4 AND p.quick_key=$5
  AND (f.available OR p.content_hash IS NULL)
  FOR UPDATE OF f`, rootID, o.Key.RelPath, o.Size, o.MTime, o.QuickKey[:]).Scan(&file.ID, &file.PhotoID, &file.Size, &file.MTime, &hash, &available)
	if errors.Is(err, pgx.ErrNoRows) {
		return host.File{}, nil
	}
	if err != nil {
		return host.File{}, err
	}
	file.HasContentHash = hash != nil
	if o.ContentHash != nil {
		if len(hash) > 0 && !bytes.Equal(hash, o.ContentHash[:]) {
			return host.File{}, nil
		}
		if len(hash) == 0 {
			if _, err := tx.Exec(ctx, `UPDATE photos SET content_hash=$1 WHERE id=$2`, o.ContentHash[:], file.PhotoID); err != nil {
				return host.File{}, err
			}
			file.HasContentHash = true
			if available {
				if err := recordChange(ctx, tx, api.ChangePhoto, []int64{file.PhotoID}, "content_hash"); err != nil {
					return host.File{}, err
				}
			}
		}
	}
	if !available {
		if _, err := tx.Exec(ctx, `UPDATE photo_files SET available=true,last_seen_at=now() WHERE id=$1`, file.ID); err != nil {
			return host.File{}, err
		}
		if err := recordChange(ctx, tx, api.ChangePhoto, []int64{file.PhotoID}); err != nil {
			return host.File{}, err
		}
		return file, nil
	}
	_, err = tx.Exec(ctx, `UPDATE photo_files SET last_seen_at=now() WHERE id=$1`, file.ID)
	return file, err
}

func findIdentity(ctx context.Context, tx pgx.Tx, o host.Observation) (int64, []host.HashCandidate, error) {
	rows, err := tx.Query(ctx, `SELECT id,content_hash FROM photos WHERE quick_key=$1 ORDER BY id`, o.QuickKey[:])
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	var candidates []host.HashCandidate
	var unresolved bool
	for rows.Next() {
		var c host.HashCandidate
		var hash []byte
		if err := rows.Scan(&c.PhotoID, &hash); err != nil {
			return 0, nil, err
		}
		if hash == nil {
			unresolved = true
		} else {
			value := [32]byte(hash)
			if o.ContentHash != nil && *o.ContentHash == value {
				return c.PhotoID, nil, nil
			}
			c.ContentHash = &value
		}
		candidates = append(candidates, c)
	}
	if err := rows.Err(); err != nil {
		return 0, nil, err
	}
	if o.ContentHash == nil || unresolved {
		return 0, candidates, nil
	}
	return 0, nil, nil
}

func insertPhoto(ctx context.Context, tx pgx.Tx, o host.Observation) (int64, error) {
	m := o.Metadata
	var hash []byte
	if o.ContentHash != nil {
		hash = o.ContentHash[:]
	}
	exif := m.EXIF
	if len(exif) == 0 {
		exif = []byte(`{}`)
	}
	orientation := map[string]int{"landscape": 1, "portrait": 2, "square": 3}[m.Orientation]
	var id int64
	err := tx.QueryRow(ctx, `INSERT INTO photos(quick_key,content_hash,captured_at,captured_local,camera_make,camera_model,
  lens_name,lens_id,iso,aperture,shutter_seconds,focal_mm,orientation,width,height,exif,camera_profile_id,lens_profile_id,
  develop_status,error) VALUES ($1,$2,$3,NULLIF($4,'')::timestamp,NULLIF($5,''),NULLIF($6,''),NULLIF($7,''),
  NULLIF($8,''),NULLIF($9,0),NULLIF($10,0),NULLIF($11,0),NULLIF($12,0),NULLIF($13,0),NULLIF($14,0),NULLIF($15,0),
  $16,NULLIF($17,''),NULLIF($18,''),COALESCE(NULLIF($19,''),'no_profile'),NULLIF($20,'')) RETURNING id`,
		o.QuickKey[:], hash, m.CapturedAt, m.CapturedLocal, m.CameraMake, m.CameraModel, m.LensName, m.LensID, m.ISO, m.Aperture,
		m.ShutterSeconds, m.FocalMM, orientation, m.Width, m.Height, exif, o.CameraProfileID, o.LensProfileID, o.DevelopStatus, o.Error).Scan(&id)
	return id, err
}

func staleVersion() error {
	return api.Error{Code: api.Conflict, Message: "file observation is stale"}
}

func (f *Files) RecordContentHash(ctx context.Context, file host.File, hash [32]byte) (int64, error) {
	err := pgx.BeginFunc(ctx, f.pool, func(tx pgx.Tx) error {
		var key []byte
		err := tx.QueryRow(ctx, `SELECT quick_key FROM photos WHERE id=$1`, file.PhotoID).Scan(&key)
		if errors.Is(err, pgx.ErrNoRows) {
			return staleVersion()
		}
		if err != nil {
			return err
		}
		if err := lockQuickKey(ctx, tx, key); err != nil {
			return err
		}
		// Lock the file row so path reassignment cannot race this version check.
		var id int64
		err = tx.QueryRow(ctx, `SELECT p.id FROM photo_files p JOIN library_roots r ON r.id=p.root_id
   WHERE p.id=$1 AND p.photo_id=$2 AND p.size=$3 AND p.mtime=$4 AND r.computer_id=$5 AND r.name=$6
   AND p.rel_path=$7 AND p.available FOR UPDATE OF p`, file.ID, file.PhotoID, file.Size, file.MTime, f.computerID, file.Key.Root, file.Key.RelPath).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return staleVersion()
		}
		if err != nil {
			return err
		}
		var recorded []byte
		if err := tx.QueryRow(ctx, `SELECT content_hash FROM photos WHERE id=$1`, file.PhotoID).Scan(&recorded); err != nil {
			return err
		}
		if recorded != nil {
			if !bytes.Equal(recorded, hash[:]) {
				return api.Error{Code: api.Conflict, Message: "photo content hash does not match"}
			}
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE photos SET content_hash=$1 WHERE id=$2`, hash[:], file.PhotoID); err != nil {
			return err
		}
		return recordChange(ctx, tx, api.ChangePhoto, []int64{file.PhotoID}, "content_hash")
	})
	if err != nil {
		return 0, err
	}
	return file.PhotoID, nil
}

func (f *Files) MarkMissing(ctx context.Context, file host.File) error {
	return pgx.BeginFunc(ctx, f.pool, func(tx pgx.Tx) error {
		var available bool
		err := tx.QueryRow(ctx, `SELECT p.available FROM photo_files p JOIN library_roots r ON r.id=p.root_id
   WHERE p.id=$1 AND p.photo_id=$2 AND p.size=$3 AND p.mtime=$4 AND r.computer_id=$5
   AND r.name=$6 AND p.rel_path=$7 FOR UPDATE OF p`, file.ID, file.PhotoID, file.Size, file.MTime, f.computerID, file.Key.Root, file.Key.RelPath).Scan(&available)
		if errors.Is(err, pgx.ErrNoRows) {
			return staleVersion()
		}
		if err != nil || !available {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE photo_files SET available=false WHERE id=$1`, file.ID); err != nil {
			return err
		}
		return recordChange(ctx, tx, api.ChangePhoto, []int64{file.PhotoID}, "availability")
	})
}

func (f *Files) LocalFiles(ctx context.Context, photoID int64) ([]host.File, error) {
	files, err := f.queryFiles(ctx, `SELECT p.id,p.photo_id,r.name,p.rel_path,p.size,p.mtime,EXISTS (SELECT 1 FROM photos WHERE id=p.photo_id AND content_hash IS NOT NULL)
  FROM photo_files p JOIN library_roots r ON r.id=p.root_id WHERE p.photo_id=$1 AND p.available
  AND r.computer_id=$2 ORDER BY p.id`, photoID, f.computerID)
	if err != nil || len(files) > 0 {
		return files, err
	}
	var other string
	err = f.pool.QueryRow(ctx, `SELECT c.name FROM photo_files p JOIN library_roots r ON r.id=p.root_id
  JOIN computers c ON c.id=r.computer_id WHERE p.photo_id=$1 AND p.available AND c.id<>$2
  ORDER BY c.name LIMIT 1`, photoID, f.computerID).Scan(&other)
	if err == nil {
		return nil, api.Error{Code: api.Unavailable, Message: "original is available on another computer", Details: other}
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	return nil, api.Error{Code: api.Unavailable, Message: "no available original"}
}

// HasOtherAvailableOriginal excludes only the just-uploaded server path.
func (f *Files) HasOtherAvailableOriginal(ctx context.Context, photoID int64, uploaded host.FileKey) (bool, error) {
	var exists bool
	err := f.pool.QueryRow(ctx, `SELECT EXISTS (
        SELECT 1 FROM photo_files f JOIN library_roots r ON r.id=f.root_id
        WHERE f.photo_id=$1 AND f.available
          AND NOT (r.computer_id=$2 AND r.name=$3 AND f.rel_path=$4)
    )`, photoID, f.computerID, uploaded.Root, uploaded.RelPath).Scan(&exists)
	return exists, err
}
