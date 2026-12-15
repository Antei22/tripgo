package grpcserver_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthv1 "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/timestamppb"

	domain "github.com/antei22/tripgo/internal/domain/trip"
	tripv1 "github.com/antei22/tripgo/internal/generated/trip/v1"
	"github.com/antei22/tripgo/internal/grpc/trip/addposition"
	"github.com/antei22/tripgo/internal/grpc/trip/create"
	"github.com/antei22/tripgo/internal/grpc/trip/finish"
	"github.com/antei22/tripgo/internal/grpc/trip/get"
	"github.com/antei22/tripgo/internal/grpc/trip/listpositions"
	"github.com/antei22/tripgo/internal/grpcserver"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

type harness struct {
	creator  *Mockcreator
	getter   *Mockgetter
	finisher *Mockfinisher
	saver    *Mocksaver
	lister   *Mocklister
	client   tripv1.TripServiceClient
	conn     *grpc.ClientConn
	trip     domain.Trip
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	ctrl := gomock.NewController(t)
	h := &harness{
		creator: NewMockcreator(ctrl), getter: NewMockgetter(ctrl), finisher: NewMockfinisher(ctrl), saver: NewMocksaver(ctrl), lister: NewMocklister(ctrl),
		trip: domain.Trip{ID: uuid.New(), UserID: uuid.New(), DriverID: uuid.New(), Status: domain.StatusActive, Price: 1450, StartedAt: time.Now().UTC()},
	}
	handler := grpcserver.NewHandler(create.New(h.creator), get.New(h.getter), finish.New(h.finisher), addposition.New(h.saver), listpositions.New(h.lister))
	server, _, err := grpcserver.New(handler, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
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
	h.conn, err = grpc.NewClient("passthrough:///test", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.conn.Close() })
	h.client = tripv1.NewTripServiceClient(h.conn)
	return h
}

func TestAllMethodsAndErrors(t *testing.T) {
	cases := []struct {
		name string
		err  error
		code codes.Code
	}{
		{"success", nil, codes.OK},
		{"validation", &domain.ValidationError{Field: "price", Reason: "invalid"}, codes.InvalidArgument},
		{"not found", domain.ErrTripNotFound, codes.NotFound},
		{"completed", domain.ErrTripCompleted, codes.FailedPrecondition},
		{"busy", domain.ErrDriverBusy, codes.AlreadyExists},
		{"internal", errors.New("private database details"), codes.Internal},
	}
	for _, method := range []string{"create", "get", "finish", "position", "list"} {
		for _, tt := range cases {
			t.Run(method+"/"+tt.name, func(t *testing.T) {
				h := newHarness(t)
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				err := h.call(ctx, t, method, tt.err)
				if status.Code(err) != tt.code {
					t.Fatalf("code=%s error=%v", status.Code(err), err)
				}
				if tt.code == codes.Internal && status.Convert(err).Message() != "internal server error" {
					t.Fatal("internal details leaked")
				}
			})
		}
	}
}

func (h *harness) call(ctx context.Context, t *testing.T, method string, serviceErr error) error {
	t.Helper()
	switch method {
	case "create":
		h.creator.EXPECT().Create(gomock.Any(), gomock.Any()).Return(h.trip, serviceErr)
		out, err := h.client.CreateTrip(ctx, &tripv1.CreateTripRequest{UserId: h.trip.UserID.String(), DriverId: h.trip.DriverID.String(), StartPoint: &tripv1.Coordinates{}, EndPoint: &tripv1.Coordinates{}, Price: h.trip.Price})
		if err == nil && (out.Id != h.trip.ID.String() || out.Price != h.trip.Price) {
			t.Fatal("incorrect create response")
		}
		return err
	case "get":
		h.getter.EXPECT().Get(gomock.Any(), h.trip.ID).Return(h.trip, serviceErr)
		out, err := h.client.GetTrip(ctx, &tripv1.GetTripRequest{TripId: h.trip.ID.String()})
		if err == nil && out.Id != h.trip.ID.String() {
			t.Fatal("incorrect get response")
		}
		return err
	case "finish":
		h.finisher.EXPECT().Finish(gomock.Any(), h.trip.ID).Return(h.trip, serviceErr)
		out, err := h.client.FinishTrip(ctx, &tripv1.FinishTripRequest{TripId: h.trip.ID.String()})
		if err == nil && out.Id != h.trip.ID.String() {
			t.Fatal("incorrect finish response")
		}
		return err
	case "position":
		position := domain.Position{ID: 7, TripID: h.trip.ID, RecordedAt: h.trip.StartedAt}
		h.saver.EXPECT().Create(gomock.Any(), gomock.Any()).Return(position, serviceErr)
		out, err := h.client.AddPosition(ctx, &tripv1.AddPositionRequest{TripId: h.trip.ID.String(), Coordinates: &tripv1.Coordinates{}, RecordedAt: timestamppb.New(h.trip.StartedAt)})
		if err == nil && (out.Id != position.ID || out.TripId != position.TripID.String()) {
			t.Fatal("incorrect position response")
		}
		return err
	default:
		h.lister.EXPECT().List(gomock.Any(), h.trip.ID).Return([]domain.Position{{ID: 7, TripID: h.trip.ID}}, serviceErr)
		out, err := h.client.ListPositions(ctx, &tripv1.ListPositionsRequest{TripId: h.trip.ID.String()})
		if err == nil && (len(out.Positions) != 1 || out.Positions[0].Id != 7) {
			t.Fatal("incorrect route")
		}
		return err
	}
}

func TestInvalidRequestAndHealth(t *testing.T) {
	h := newHarness(t)
	_, err := h.client.GetTrip(t.Context(), &tripv1.GetTripRequest{TripId: "invalid"})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatal(err)
	}
	health, err := healthv1.NewHealthClient(h.conn).Check(t.Context(), &healthv1.HealthCheckRequest{Service: "tripgo.trip.v1.TripService"})
	if err != nil || health.Status != healthv1.HealthCheckResponse_SERVING {
		t.Fatalf("health=%v error=%v", health, err)
	}
}

func TestRecover(t *testing.T) {
	h := newHarness(t)
	h.getter.EXPECT().Get(gomock.Any(), h.trip.ID).DoAndReturn(func(context.Context, uuid.UUID) (domain.Trip, error) { panic("private panic") })
	_, err := h.client.GetTrip(t.Context(), &tripv1.GetTripRequest{TripId: h.trip.ID.String()})
	if status.Code(err) != codes.Internal {
		t.Fatal(err)
	}
}
