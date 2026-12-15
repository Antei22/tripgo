package grpcserver

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	otelcodes "go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/antei22/tripgo/internal/grpc/domainerror"
)

type observer struct {
	logger   *slog.Logger
	duration metric.Float64Histogram
}

func newObserver(logger *slog.Logger) (*observer, error) {
	duration, err := otel.Meter("trip-service/grpc").Float64Histogram("rpc.server.duration", metric.WithUnit("s"))
	if err != nil {
		return nil, fmt.Errorf("create RPC server metric: %w", err)
	}
	return &observer{logger: logger, duration: duration}, nil
}

func (o *observer) intercept(ctx context.Context, request any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
	started := time.Now()
	md, _ := metadata.FromIncomingContext(ctx)
	carrier := propagation.MapCarrier{}
	for key, values := range md {
		if len(values) > 0 {
			carrier[key] = values[0]
		}
	}
	ctx = otel.GetTextMapPropagator().Extract(ctx, carrier)
	ctx, span := otel.Tracer("trip-service/grpc").Start(ctx, info.FullMethod, trace.WithSpanKind(trace.SpanKindServer))
	defer span.End()
	response, err := next(ctx, request)
	mapped := err
	if _, ok := status.FromError(err); !ok {
		mapped = domainerror.From(err)
	}
	code := status.Code(mapped)
	attrs := []attribute.KeyValue{attribute.String("rpc.method", info.FullMethod), attribute.Int("rpc.grpc.status_code", int(code))}
	span.SetAttributes(attrs...)
	o.duration.Record(ctx, time.Since(started).Seconds(), metric.WithAttributes(attrs...))
	if err != nil {
		span.RecordError(err)
		span.SetStatus(otelcodes.Error, code.String())
		if code == codes.Internal {
			o.logger.ErrorContext(ctx, "gRPC request failed", "method", info.FullMethod, "error", err)
		} else {
			o.logger.InfoContext(ctx, "gRPC request rejected", "method", info.FullMethod, "grpc_code", code.String())
		}
	} else {
		message := "gRPC request completed"
		switch info.FullMethod {
		case "/tripgo.trip.v1.TripService/CreateTrip":
			message = "trip created"
		case "/tripgo.trip.v1.TripService/FinishTrip":
			message = "trip completed"
		}
		o.logger.InfoContext(ctx, message, "method", info.FullMethod, "grpc_code", code.String())
	}
	return response, mapped
}

func recoverPanic() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, request any, _ *grpc.UnaryServerInfo, next grpc.UnaryHandler) (response any, err error) {
		defer func() {
			if recovered := recover(); recovered != nil {
				// The outer observer logs the error once.
				err = fmt.Errorf("recovered gRPC panic: %v", recovered)
				response = nil
			}
		}()
		return next(ctx, request)
	}
}
