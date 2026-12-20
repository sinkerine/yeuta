package app

import (
	"context"
	"os"
	"runtime"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/sinkerine/yeuta/api"
	"github.com/sinkerine/yeuta/internal/catalog"
	"github.com/sinkerine/yeuta/internal/change"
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
			if err = change.Record(ctx, tx, api.ChangeEvent{Kind: api.ChangeEquipment, IDs: []int64{}, ClientID: req.ClientID}); err != nil {
				return api.ReloadEquipmentResult{}, err
			}
			return candidate.List(), nil
		})
		return candidate, err
	})
	return returnResult, err
}
