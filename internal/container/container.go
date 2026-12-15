package container

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"

	"github.com/antei22/tripgo/internal/config"
	"github.com/antei22/tripgo/internal/consumer/tripcommands"
	"github.com/antei22/tripgo/internal/database"
	"github.com/antei22/tripgo/internal/gateway/push"
	grpcadd "github.com/antei22/tripgo/internal/grpc/trip/addposition"
	grpccreate "github.com/antei22/tripgo/internal/grpc/trip/create"
	grpcfinish "github.com/antei22/tripgo/internal/grpc/trip/finish"
	grpcget "github.com/antei22/tripgo/internal/grpc/trip/get"
	grpclist "github.com/antei22/tripgo/internal/grpc/trip/listpositions"
	"github.com/antei22/tripgo/internal/grpcserver"
	"github.com/antei22/tripgo/internal/httpserver"
	"github.com/antei22/tripgo/internal/infra/kafka"
	"github.com/antei22/tripgo/internal/infra/telemetry"
	"github.com/antei22/tripgo/internal/repository/processedcommands"
	repository "github.com/antei22/tripgo/internal/repository/trip"
	"github.com/antei22/tripgo/internal/usecase/trip/create"
	"github.com/antei22/tripgo/internal/usecase/trip/createposition"
	"github.com/antei22/tripgo/internal/usecase/trip/finish"
	"github.com/antei22/tripgo/internal/usecase/trip/get"
	"github.com/antei22/tripgo/internal/usecase/trip/listpositions"
	"github.com/antei22/tripgo/internal/usecase/trip/processcommand"
	"github.com/antei22/tripgo/internal/usecase/trip/publishcompletion"
	"github.com/antei22/tripgo/internal/worker/positions"
)

type App struct {
	Server          *http.Server
	GRPC            *grpc.Server
	Health          *health.Server
	GRPCListener    net.Listener
	Positions       *positions.Pool
	Commands        *kafka.Consumer
	pool            *pgxpool.Pool
	push            *push.Gateway
	producer        *kafka.Producer
	unregisterTrips func() error
}

func New(ctx context.Context, cfg config.Config, logger *slog.Logger) (app *App, resultErr error) {
	var cleanup []func()
	defer func() {
		if resultErr != nil {
			for i := len(cleanup) - 1; i >= 0; i-- {
				cleanup[i]()
			}
		}
	}()
	gateway, err := push.New(cfg.Positions.PushGRPCAddr, cfg.Positions.RequestTimeout, logger)
	if err != nil {
		return nil, err
	}
	cleanup = append(cleanup, gateway.Close)
	pool, err := database.Open(ctx, cfg.Database)
	if err != nil {
		return nil, err
	}
	cleanup = append(cleanup, pool.Close)
	unregisterTrips, err := telemetry.RegisterActiveTrips(pool, cfg.Database.QueryTimeout)
	if err != nil {
		return nil, err
	}
	cleanup = append(cleanup, func() { _ = unregisterTrips() })
	producer, err := kafka.NewProducer(cfg.Messaging)
	if err != nil {
		return nil, err
	}
	cleanup = append(cleanup, producer.Close)
	events, err := kafka.NewEvents(producer, cfg.Messaging.EventsTopic, logger)
	if err != nil {
		return nil, err
	}

	repo := repository.NewRepository(pool, cfg.Database.QueryTimeout)
	tx := database.NewManager(pool, cfg.Database.QueryTimeout)
	creator := create.NewService(repo, tx)
	getter := get.NewService(repo)
	finisher := publishcompletion.New(finish.NewService(repo, tx), events)
	lister := listpositions.NewService(repo)
	pending := &pendingPositions{}
	saver, err := createposition.NewService(repo, tx, pending, time.Now)
	if err != nil {
		return nil, err
	}
	grpcHandler := grpcserver.NewHandler(grpccreate.New(creator), grpcget.New(getter), grpcfinish.New(finisher), grpcadd.New(saver), grpclist.New(lister))
	grpcServer, healthServer, err := grpcserver.New(grpcHandler, logger)
	if err != nil {
		return nil, err
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.GRPCAddr)
	if err != nil {
		return nil, err
	}
	cleanup = append(cleanup, func() { _ = listener.Close() })
	commandService := processcommand.New(creator, processedcommands.New(pool, cfg.Database.QueryTimeout), tx)
	commandHandler, err := tripcommands.New(commandService, producer, cfg.Messaging.DLQTopic, cfg.Messaging.DeliveryInterval, logger)
	if err != nil {
		return nil, err
	}
	consumer, err := kafka.NewConsumer(cfg.Messaging, commandHandler, logger)
	if err != nil {
		return nil, err
	}
	cleanup = append(cleanup, func() { _ = consumer.Close() })
	worker, err := positions.New(positions.Config{
		CheckInterval: cfg.Positions.CheckInterval, StaleAfter: cfg.Positions.StaleAfter,
		Workers: cfg.Positions.Workers, QueueSize: cfg.Positions.QueueSize, RequestTimeout: cfg.Positions.RequestTimeout,
	}, repo, gateway, positions.SystemClock{}, logger)
	if err != nil {
		return nil, err
	}
	pending.pool = worker

	handler := httpserver.NewHandler(creator, getter, finisher, saver, lister, pool, cfg.Database.QueryTimeout, logger)
	server := &http.Server{
		Addr: cfg.HTTP.Addr, Handler: httpserver.NewRouter(handler),
		ReadTimeout: cfg.HTTP.ReadTimeout, ReadHeaderTimeout: cfg.HTTP.ReadHeaderTimeout,
		WriteTimeout: cfg.HTTP.WriteTimeout, IdleTimeout: cfg.HTTP.IdleTimeout,
	}
	return &App{
		Server: server, GRPC: grpcServer, Health: healthServer, GRPCListener: listener,
		Positions: worker, Commands: consumer, pool: pool, push: gateway, producer: producer, unregisterTrips: unregisterTrips,
	}, nil
}

type pendingPositions struct{ pool *positions.Pool }

func (p *pendingPositions) Cancel(id uuid.UUID) { p.pool.Cancel(id) }

// Shutdown shares one deadline across transports, consumers and the position pool.
func (a *App) Shutdown(ctx context.Context) error {
	a.Health.Shutdown()
	a.Commands.BeginStop()
	httpDone := make(chan error, 1)
	go func() {
		err := a.Server.Shutdown(ctx)
		if err != nil {
			err = errors.Join(err, a.Server.Close())
		}
		httpDone <- err
	}()
	grpcDone := make(chan struct{})
	go func() { a.GRPC.GracefulStop(); close(grpcDone) }()
	select {
	case <-grpcDone:
	case <-ctx.Done():
		a.GRPC.Stop()
		<-grpcDone
	}
	httpErr := <-httpDone
	consumerErr := a.Commands.Stop(ctx)
	workerErr := a.Positions.Stop(ctx)
	metricErr := a.unregisterTrips()
	a.producer.Close()
	a.push.Close()
	a.pool.Close()
	return errors.Join(httpErr, consumerErr, workerErr, metricErr, ctx.Err())
}
