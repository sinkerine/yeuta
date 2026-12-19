package catalog

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/equipment"
)

type equipmentMatch struct {
	Make     string `json:"make"`
	Model    string `json:"model"`
	Lens     string `json:"lens"`
	CameraID string `json:"camera_id"`
	LensID   string `json:"lens_id"`
}

// RematchEquipment recomputes automatic matches in one transaction. The caller
// coordinates reload with ingest so it cannot publish using a stale snapshot.
func RematchEquipment(ctx context.Context, pool *pgxpool.Pool, profiles *equipment.Profiles) (int64, error) {
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return 0, fmt.Errorf("begin equipment rematch: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	count, err := RematchEquipmentTx(ctx, tx, profiles)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit equipment rematch: %w", err)
	}
	return count, nil
}

// RematchEquipmentTx lets the caller record the write result atomically.
func RematchEquipmentTx(ctx context.Context, tx pgx.Tx, profiles *equipment.Profiles) (int64, error) {
	// Match each distinct EXIF tuple once in Go, using the same Unicode rules as ingest.
	rows, err := tx.Query(ctx, `SELECT DISTINCT coalesce(camera_make, '') COLLATE "C",
   coalesce(camera_model, '') COLLATE "C", coalesce(lens_name, '') COLLATE "C" FROM photos`)
	if err != nil {
		return 0, fmt.Errorf("query equipment metadata: %w", err)
	}
	matches, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (equipmentMatch, error) {
		var m equipmentMatch
		if err := row.Scan(&m.Make, &m.Model, &m.Lens); err != nil {
			return m, err
		}
		m.CameraID, m.LensID = profiles.Match(m.Make, m.Model, m.Lens)
		return m, nil
	})
	if err != nil {
		return 0, fmt.Errorf("read equipment metadata: %w", err)
	}
	if len(matches) == 0 {
		return 0, nil
	}
	data, err := json.Marshal(matches)
	if err != nil {
		return 0, fmt.Errorf("encode equipment matches: %w", err)
	}
	rows, err = tx.Query(ctx, `
 WITH matches AS (
  SELECT * FROM jsonb_to_recordset($1::jsonb) AS m(make text, model text, lens text, camera_id text, lens_id text)
 ), resolved AS (
  SELECT p.id, nullif(m.camera_id, '') AS camera_id,
   coalesce(p.lens_profile_override, nullif(m.lens_id, '')) AS lens_id,
   CASE WHEN p.develop_status IN ('corrupt', 'unsupported_raw') THEN p.develop_status
        WHEN m.camera_id = '' THEN 'no_profile' ELSE 'ready' END AS status,
   CASE WHEN p.develop_status IN ('corrupt', 'unsupported_raw') THEN p.error
        WHEN m.camera_id = '' THEN $2::text END AS reason
  FROM photos p JOIN matches m
   ON coalesce(p.camera_make, '') COLLATE "C" = m.make
  AND coalesce(p.camera_model, '') COLLATE "C" = m.model
  AND coalesce(p.lens_name, '') COLLATE "C" = m.lens
 )
 UPDATE photos p SET camera_profile_id = r.camera_id, lens_profile_id = r.lens_id,
  develop_status = r.status, error = r.reason, revision = p.revision + 1
 FROM resolved r WHERE p.id = r.id AND
  (p.camera_profile_id, p.lens_profile_id, p.develop_status, p.error)
  IS DISTINCT FROM (r.camera_id, r.lens_id, r.status, r.reason) RETURNING p.id`, data, equipment.NoCameraProfileReason)
	if err != nil {
		return 0, fmt.Errorf("update equipment matches: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return 0, fmt.Errorf("read rematched photo IDs: %w", err)
	}
	if err := recordChange(ctx, tx, api.ChangePhoto, ids, "camera_profile_id", "lens_profile_id", "develop_status", "error", "revision"); err != nil {
		return 0, err
	}
	return int64(len(ids)), nil
}
