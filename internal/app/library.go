package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/catalog"
	"github.com/sinkerine/yeuta/internal/equipment"
	"github.com/sinkerine/yeuta/internal/host"
)

type Library struct {
	pool                  *pgxpool.Pool
	roots                 map[string]string
	equipmentDir          string
	cacheDir              string
	profiles              *equipment.ActiveProfiles
	openThumbnailOriginal func(host.FileKey) (thumbnailOriginal, error)
	problems              func(api.FolderRef) []api.FolderProblem
	reloadMu              sync.Mutex
	thumbnailMu           sync.Mutex
	thumbnailFlights      map[string]*thumbnailFlight
	thumbnailSlots        chan struct{}
}

func NewLibrary(pool *pgxpool.Pool, roots map[string]string, equipmentDir, cacheDir string, profiles *equipment.ActiveProfiles, openOriginal func(host.FileKey) (*os.File, error), problems func(api.FolderRef) []api.FolderProblem) *Library {
	return &Library{
		pool: pool, roots: roots, equipmentDir: equipmentDir, cacheDir: cacheDir, profiles: profiles, problems: problems,
		openThumbnailOriginal: func(key host.FileKey) (thumbnailOriginal, error) { return openOriginal(key) },
		thumbnailFlights:      make(map[string]*thumbnailFlight),
		// Each decoder can allocate a full camera preview. Limit simultaneous
		// allocations even on hosts with many CPUs.
		thumbnailSlots: make(chan struct{}, min(runtime.GOMAXPROCS(0), 4)),
	}
}

func invalid(message string) error  { return api.Error{Code: api.InvalidArgument, Message: message} }
func notFound(message string) error { return api.Error{Code: api.NotFound, Message: message} }

// applyChange serializes replay by UUID and stores successful results in the
// same transaction as the mutation. The caller owns any in-memory publication.
func applyChange[T any](ctx context.Context, pool *pgxpool.Pool, req api.WriteRequest, apply func(pgx.Tx) (T, error)) (result T, err error) {
	if err = req.ValidateClientID(); err != nil {
		return
	}
	var id pgtype.UUID
	if req.ChangeID != "" && id.Scan(req.ChangeID) != nil {
		return result, invalid("change_id must be a UUID")
	}
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if id.Valid {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1::uuid::text, 52937))`, id); err != nil {
				return err
			}
			var raw []byte
			err := tx.QueryRow(ctx, `SELECT result FROM applied_changes WHERE change_id=$1`, id).Scan(&raw)
			if err == nil {
				return json.Unmarshal(raw, &result)
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		var err error
		result, err = apply(tx)
		if err != nil || !id.Valid {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO applied_changes(change_id,computer_id,result) SELECT $1,id,$2 FROM computers WHERE kind='server'`, id, result)
		return err
	})
	return
}

func (l *Library) ListEquipment(_ context.Context, _ api.ListEquipmentRequest) (api.ListEquipmentResult, error) {
	return l.profiles.Snapshot().List(), nil
}

func (l *Library) ReloadEquipment(ctx context.Context, req api.ReloadEquipmentRequest) (api.ReloadEquipmentResult, error) {
	l.reloadMu.Lock()
	defer l.reloadMu.Unlock()
	// Build inside the change callback: a replay never rereads the profile files.
	var candidate *equipment.Profiles
	returnResult := api.ReloadEquipmentResult{}
	err := l.profiles.Update(func() (published *equipment.Profiles, err error) {
		returnResult, err = applyChange(ctx, l.pool, req, func(tx pgx.Tx) (api.ReloadEquipmentResult, error) {
			var err error
			candidate, err = equipment.Reload(l.equipmentDir, l.profiles.Snapshot())
			if err != nil {
				return api.ReloadEquipmentResult{}, err
			}
			if _, err = catalog.RematchEquipmentTx(ctx, tx, candidate); err != nil {
				return api.ReloadEquipmentResult{}, err
			}
			return candidate.List(), nil
		})
		return candidate, err
	})
	return returnResult, err
}
