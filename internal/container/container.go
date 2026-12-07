package container

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/antei22/tripgo/internal/config"
	"github.com/antei22/tripgo/internal/database"
	"github.com/antei22/tripgo/internal/gateway/push"
	"github.com/antei22/tripgo/internal/httpserver"
	"github.com/antei22/tripgo/internal/infra/telemetry"
	repository "github.com/antei22/tripgo/internal/repository/trip"
	"github.com/antei22/tripgo/internal/usecase/trip/create"
	"github.com/antei22/tripgo/internal/usecase/trip/createposition"
	"github.com/antei22/tripgo/internal/usecase/trip/finish"
	"github.com/antei22/tripgo/internal/usecase/trip/get"
	"github.com/antei22/tripgo/internal/usecase/trip/listpositions"
	"github.com/antei22/tripgo/internal/worker/positions"
)

type App struct {
	Server          *http.Server
	Positions       *positions.Pool
	pool            *pgxpool.Pool
	push            *push.Gateway
	unregisterTrips func() error
}

func New(ctx context.Context, cfg config.Config, logger *slog.Logger) (*App, error) {
	gateway, err := push.New(cfg.Positions.PushURL, cfg.Positions.RequestTimeout)
	if err != nil {
		return nil, err
	}
	pool, err := database.Open(ctx, cfg.Database)
	if err != nil {
		gateway.Close()
		return nil, err
	}
	cleanup := func() { gateway.Close(); pool.Close() }
	unregisterTrips, err := telemetry.RegisterActiveTrips(pool, cfg.Database.QueryTimeout)
	if err != nil {
		cleanup()
		return nil, err
	}
	cleanup = func() {
		if err := unregisterTrips(); err != nil {
			logger.ErrorContext(ctx, "unregister active trips metric", "error", err)
		}
		gateway.Close()
		pool.Close()
	}
	repo := repository.NewRepository(pool, cfg.Database.QueryTimeout)
	tx := database.NewManager(pool, cfg.Database.QueryTimeout)
	creator := create.NewService(repo, tx)
	getter := get.NewService(repo)
	finisher := finish.NewService(repo, tx)
	// Fill the cancellation target before starting any goroutines or HTTP.
	pending := &pendingPositions{}
	saver, err := createposition.NewService(repo, tx, pending, time.Now)
	if err != nil {
		cleanup()
		return nil, err
	}
	worker, err := positions.New(positions.Config{
		CheckInterval: cfg.Positions.CheckInterval, StaleAfter: cfg.Positions.StaleAfter,
		Workers: cfg.Positions.Workers, QueueSize: cfg.Positions.QueueSize, RequestTimeout: cfg.Positions.RequestTimeout,
	}, repo, gateway, positions.SystemClock{}, logger)
	if err != nil {
		cleanup()
		return nil, err
	}
	pending.pool = worker
	handler := httpserver.NewHandler(creator, getter, finisher, saver, listpositions.NewService(repo), pool, cfg.Database.QueryTimeout, logger)
	server := &http.Server{Addr: cfg.HTTP.Addr, Handler: httpserver.NewRouter(handler), ReadTimeout: cfg.HTTP.ReadTimeout, ReadHeaderTimeout: cfg.HTTP.ReadHeaderTimeout, WriteTimeout: cfg.HTTP.WriteTimeout, IdleTimeout: cfg.HTTP.IdleTimeout}
	return &App{Server: server, Positions: worker, pool: pool, push: gateway, unregisterTrips: unregisterTrips}, nil
}

type pendingPositions struct{ pool *positions.Pool }

func (p *pendingPositions) Cancel(id uuid.UUID) { p.pool.Cancel(id) }

// Shutdown uses one deadline for HTTP, scanner shutdown and queue draining.
func (a *App) Shutdown(ctx context.Context) error {
	httpErr := a.Server.Shutdown(ctx)
	if httpErr != nil {
		httpErr = errors.Join(httpErr, a.Server.Close())
	}
	workerErr := a.Positions.Stop(ctx)
	metricErr := a.unregisterTrips()
	a.push.Close()
	a.pool.Close()
	return errors.Join(httpErr, workerErr, metricErr)
}
