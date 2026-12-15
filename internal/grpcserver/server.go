package grpcserver

import (
	"context"
	"log/slog"

	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthv1 "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"

	tripv1 "github.com/antei22/tripgo/internal/generated/trip/v1"
	"github.com/antei22/tripgo/internal/grpc/trip/addposition"
	"github.com/antei22/tripgo/internal/grpc/trip/create"
	"github.com/antei22/tripgo/internal/grpc/trip/finish"
	"github.com/antei22/tripgo/internal/grpc/trip/get"
	"github.com/antei22/tripgo/internal/grpc/trip/listpositions"
)

type Handler struct {
	tripv1.UnimplementedTripServiceServer
	creator  *create.Handler
	getter   *get.Handler
	finisher *finish.Handler
	saver    *addposition.Handler
	lister   *listpositions.Handler
}

func NewHandler(creator *create.Handler, getter *get.Handler, finisher *finish.Handler, saver *addposition.Handler, lister *listpositions.Handler) *Handler {
	return &Handler{creator: creator, getter: getter, finisher: finisher, saver: saver, lister: lister}
}

func New(handler *Handler, logger *slog.Logger) (*grpc.Server, *health.Server, error) {
	observer, err := newObserver(logger)
	if err != nil {
		return nil, nil, err
	}
	server := grpc.NewServer(grpc.ChainUnaryInterceptor(observer.intercept, recoverPanic()))
	tripv1.RegisterTripServiceServer(server, handler)
	healthServer := health.NewServer()
	healthServer.SetServingStatus("", healthv1.HealthCheckResponse_SERVING)
	healthServer.SetServingStatus(tripv1.TripService_ServiceDesc.ServiceName, healthv1.HealthCheckResponse_SERVING)
	healthv1.RegisterHealthServer(server, healthServer)
	reflection.Register(server)
	return server, healthServer, nil
}

func (h *Handler) CreateTrip(ctx context.Context, in *tripv1.CreateTripRequest) (*tripv1.Trip, error) {
	return h.creator.CreateTrip(ctx, in)
}

func (h *Handler) GetTrip(ctx context.Context, in *tripv1.GetTripRequest) (*tripv1.Trip, error) {
	return h.getter.GetTrip(ctx, in)
}

func (h *Handler) FinishTrip(ctx context.Context, in *tripv1.FinishTripRequest) (*tripv1.Trip, error) {
	return h.finisher.FinishTrip(ctx, in)
}

func (h *Handler) AddPosition(ctx context.Context, in *tripv1.AddPositionRequest) (*tripv1.Position, error) {
	return h.saver.AddPosition(ctx, in)
}

func (h *Handler) ListPositions(ctx context.Context, in *tripv1.ListPositionsRequest) (*tripv1.ListPositionsResponse, error) {
	return h.lister.ListPositions(ctx, in)
}
