package push

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	pushv1 "github.com/antei22/tripgo/internal/generated/push/v1"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }
func TestRequestPositionPayloadAndTimeout(t *testing.T) {
	ctrl := gomock.NewController(t)
	client := NewMockpushClient(ctrl)
	driver, trip := uuid.New(), uuid.New()
	client.EXPECT().SendPush(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, in *pushv1.SendPushRequest, _ ...grpc.CallOption) (*pushv1.SendPushResponse, error) {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > time.Second {
			t.Fatal("missing request timeout")
		}
		if in.RecipientId != driver.String() || in.Kind != pushv1.PushKind_PUSH_KIND_REQUEST_POSITION || in.Data["trip_id"] != trip.String() {
			t.Fatal(in)
		}
		if id, err := uuid.Parse(in.RequestId); err != nil || id == uuid.Nil {
			t.Fatal("invalid request ID")
		}
		return &pushv1.SendPushResponse{}, nil
	})
	gateway := &Gateway{client: client, timeout: time.Second}
	if err := gateway.RequestPosition(t.Context(), driver, trip); err != nil {
		t.Fatal(err)
	}
}

type pushServer struct {
	pushv1.UnimplementedPushServiceServer
	code codes.Code
}

func (s *pushServer) SendPush(ctx context.Context, _ *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	if len(md.Get("traceparent")) == 0 {
		return nil, status.Error(codes.Internal, "trace context missing")
	}
	return nil, status.Error(s.code, "stub error")
}

func TestTransportStatusesAndTracePropagation(t *testing.T) {
	previous := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTextMapPropagator(previous) })
	for _, code := range []codes.Code{codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted} {
		t.Run(code.String(), func(t *testing.T) {
			server := grpc.NewServer()
			pushv1.RegisterPushServiceServer(server, &pushServer{code: code})
			listener := bufconn.Listen(1024 * 1024)
			done := make(chan error, 1)
			go func() { done <- server.Serve(listener) }()
			t.Cleanup(func() {
				server.Stop()
				_ = listener.Close()
				if err := <-done; err != nil && !errors.Is(err, grpc.ErrServerStopped) {
					t.Error(err)
				}
			})
			duration, err := otel.Meter("test/push").Float64Histogram("rpc.client.duration")
			if err != nil {
				t.Fatal(err)
			}
			conn, err := grpc.NewClient("passthrough:///push-test", grpc.WithTransportCredentials(insecure.NewCredentials()),
				grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }),
				grpc.WithUnaryInterceptor(clientObserver(slog.New(slog.NewJSONHandler(io.Discard, nil)), duration)))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = conn.Close() })
			gateway := &Gateway{conn: conn, client: pushv1.NewPushServiceClient(conn), timeout: time.Second}
			traceID, _ := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
			spanID, _ := trace.SpanIDFromHex("00f067aa0ba902b7")
			ctx := trace.ContextWithSpanContext(t.Context(), trace.NewSpanContext(trace.SpanContextConfig{TraceID: traceID, SpanID: spanID, TraceFlags: trace.FlagsSampled}))
			if err := gateway.RequestPosition(ctx, uuid.New(), uuid.New()); status.Code(err) != code {
				t.Fatalf("code=%s err=%v", status.Code(err), err)
			}
		})
	}
}
