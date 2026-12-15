package push

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	otelcodes "go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pushv1 "github.com/antei22/tripgo/internal/generated/push/v1"
)

type Gateway struct {
	conn    *grpc.ClientConn
	client  pushClient
	timeout time.Duration
}

func New(address string, timeout time.Duration, logger *slog.Logger) (*Gateway, error) {
	if address == "" || timeout <= 0 {
		return nil, fmt.Errorf("push gRPC address and positive timeout are required")
	}
	duration, err := otel.Meter("trip-service/push").Float64Histogram("rpc.client.duration", metric.WithUnit("s"))
	if err != nil {
		return nil, fmt.Errorf("create RPC client metric: %w", err)
	}
	conn, err := grpc.NewClient(address, grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithUnaryInterceptor(clientObserver(logger, duration)))
	if err != nil {
		return nil, fmt.Errorf("create push gRPC client: %w", err)
	}
	return &Gateway{conn: conn, client: pushv1.NewPushServiceClient(conn), timeout: timeout}, nil
}

func (g *Gateway) RequestPosition(ctx context.Context, driverID, tripID uuid.UUID) error {
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	_, err := g.client.SendPush(ctx, &pushv1.SendPushRequest{
		RequestId: uuid.NewString(), RecipientId: driverID.String(),
		Kind: pushv1.PushKind_PUSH_KIND_REQUEST_POSITION, Data: map[string]string{"trip_id": tripID.String()},
	})
	if err != nil {
		return fmt.Errorf("request driver position over gRPC: %w", err)
	}
	return nil
}

func (g *Gateway) Close() { _ = g.conn.Close() }

func clientObserver(logger *slog.Logger, duration metric.Float64Histogram) grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, request, response any, conn *grpc.ClientConn, next grpc.UnaryInvoker, options ...grpc.CallOption) error {
		started := time.Now()
		ctx, span := otel.Tracer("trip-service/push").Start(ctx, method, trace.WithSpanKind(trace.SpanKindClient))
		defer span.End()
		carrier := propagation.MapCarrier{}
		otel.GetTextMapPropagator().Inject(ctx, carrier)
		md, _ := metadata.FromOutgoingContext(ctx)
		md = md.Copy()
		for key, value := range carrier {
			md.Set(key, value)
		}
		ctx = metadata.NewOutgoingContext(ctx, md)
		err := next(ctx, method, request, response, conn, options...)
		code := status.Code(err)
		attrs := []attribute.KeyValue{attribute.String("rpc.method", method), attribute.Int("rpc.grpc.status_code", int(code))}
		span.SetAttributes(attrs...)
		duration.Record(ctx, time.Since(started).Seconds(), metric.WithAttributes(attrs...))
		if err != nil {
			span.RecordError(err)
			span.SetStatus(otelcodes.Error, code.String())
			// The worker logs the operation error; here we distinguish transport status.
			logger.DebugContext(ctx, "push gRPC status", "grpc_code", code.String())
		}
		return err
	}
}
