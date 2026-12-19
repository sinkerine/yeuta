package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/sinkerine/yeuta/internal/app"
	"github.com/sinkerine/yeuta/internal/catalog"
	"github.com/sinkerine/yeuta/internal/equipment"
	"github.com/sinkerine/yeuta/internal/httpapi"
	"github.com/sinkerine/yeuta/internal/ingest"
	"github.com/sinkerine/yeuta/internal/jobs"
	"github.com/sinkerine/yeuta/internal/storage"
)

const (
	jobLease      = 30 * time.Second
	shutdownLimit = 6 * time.Second
)

func runServer(ctx context.Context, cfg config, listener net.Listener) error {
	defer func() { _ = listener.Close() }()
	if err := cfg.validate(); err != nil {
		return err
	}
	dsnBytes, err := os.ReadFile(cfg.DatabaseURLFile)
	if err != nil {
		return errors.New("could not read the database URL file")
	}
	dsn := strings.TrimSpace(string(dsnBytes))
	if dsn == "" {
		return errors.New("the database URL file is empty")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return errors.New("invalid database connection configuration")
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		return errors.New("could not connect to the catalog database")
	}
	if err := catalog.Migrate(ctx, pool); err != nil {
		return errors.New("could not migrate the catalog database")
	}
	files, err := catalog.NewServerFiles(ctx, pool)
	if err != nil {
		return errors.New("could not initialize the server catalog")
	}
	roots := make([]catalog.RootConfig, 0, len(cfg.Roots))
	paths := make(map[string]string, len(cfg.Roots))
	var upload catalog.RootConfig
	for _, rc := range cfg.Roots {
		path, err := resolveConfigDir(rc.Path)
		if err != nil {
			return errors.New("could not resolve a library root")
		}
		root := catalog.RootConfig{Name: rc.Name, Path: path, ReadOnly: rc.ReadOnly, UploadTarget: rc.UploadTarget}
		roots = append(roots, root)
		paths[root.Name] = root.Path
		if root.UploadTarget {
			upload = root
		}
	}
	uploadRoot, err := storage.OpenRoot(upload.Path)
	if err != nil {
		return errors.New("could not open the upload target root")
	}
	defer func() { _ = uploadRoot.Close() }()
	if err := files.SyncRoots(ctx, roots); err != nil {
		return errors.New("could not synchronize library roots")
	}
	snapshot, err := equipment.Reload(cfg.EquipmentDir, nil)
	if err != nil {
		return errors.New("could not load equipment profiles")
	}
	profiles := equipment.NewActiveProfiles(snapshot)
	changes, err := catalog.StartChangeListener(ctx, dsn)
	if err != nil {
		return errors.New("could not start the catalog change listener")
	}
	defer changes.Close()
	queue := jobs.NewQueue(pool)
	watcher, err := ingest.NewWatcher(files, queue, profiles, ingest.WatchConfig{Roots: paths, Settle: time.Duration(cfg.Ingest.SettleSeconds) * time.Second, Rescan: time.Duration(cfg.Ingest.RescanMinutes) * time.Minute})
	if err != nil {
		return errors.New("could not configure the ingest watcher")
	}
	uploads := app.NewUploads(upload.Name, uploadRoot, files, watcher.OpenOriginal, profiles, files.HasOtherAvailableOriginal)
	httpServer := httpapi.NewServer(cfg.Listen, cfg.AllowedHosts, cfg.AllowedOrigins, func(mux *http.ServeMux) {
		httpapi.RegisterUploads(mux, uploads)
		httpapi.RegisterEvents(mux, changes)
	})

	background, cancelBackground := context.WithCancel(ctx)
	defer cancelBackground()
	var tasks sync.WaitGroup
	failures := make(chan error, 5)
	launch := func(message string, run func() error) {
		tasks.Go(func() {
			if err := run(); err != nil && !errors.Is(err, http.ErrServerClosed) && background.Err() == nil {
				failures <- errors.New(message)
			}
		})
	}
	launch("ingest watcher stopped", func() error { return watcher.Run(background) })
	// One scan and two hash slots; expensive work of either type cannot occupy
	// all slots and prevent the other type from making progress.
	for _, kind := range []string{ingest.ScanJob, ingest.HashJob, ingest.HashJob} {
		launch("ingest worker stopped", func() error {
			return queue.Work(background, kind, jobLease, func(ctx context.Context, input json.RawMessage) error { return watcher.HandleJob(ctx, kind, input) })
		})
	}
	launch("HTTP server stopped", func() error { return httpServer.Serve(listener) })
	slog.Info("yeutad serving")
	var runErr error
	select {
	case <-ctx.Done():
	case runErr = <-failures:
	}
	cancelBackground() // stop claims and leave unfinished jobs leased for recovery
	changes.Close()    // disconnect SSE before initiating the HTTP drain
	drain, cancelDrain := context.WithTimeout(context.Background(), shutdownLimit)
	defer cancelDrain()
	if err := httpServer.Shutdown(drain); err != nil {
		_ = httpServer.Close()
		runErr = errors.Join(runErr, errors.New("HTTP shutdown timed out"))
	}
	tasks.Wait()
	return runErr
}
