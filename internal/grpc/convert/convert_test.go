package convert_test

import (
	"math"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	domain "github.com/antei22/tripgo/internal/domain/trip"
	tripv1 "github.com/antei22/tripgo/internal/generated/trip/v1"
	"github.com/antei22/tripgo/internal/grpc/convert"
)

func TestRoundTrip(t *testing.T) {
	now := time.Now().UTC()
	trip := domain.Trip{
		ID: uuid.New(), UserID: uuid.New(), DriverID: uuid.New(), Price: 1450, Status: domain.StatusCompleted,
		StartPoint: domain.Coordinates{Latitude: 59.93, Longitude: 30.31}, EndPoint: domain.Coordinates{Latitude: 59.94, Longitude: 30.32},
		StartedAt: now.Add(-time.Hour), FinishedAt: &now, LastPositionAt: &now,
	}
	wire := convert.Trip(trip)
	input, err := convert.CreateInput(&tripv1.CreateTripRequest{UserId: wire.UserId, DriverId: wire.DriverId, Price: wire.Price, StartPoint: wire.StartPoint, EndPoint: wire.EndPoint})
	if err != nil || input.UserID != trip.UserID || input.DriverID != trip.DriverID || input.Price != trip.Price || input.StartPoint != trip.StartPoint || input.EndPoint != trip.EndPoint {
		t.Fatalf("input=%+v err=%v", input, err)
	}
	if !wire.StartedAt.AsTime().Equal(trip.StartedAt) || !wire.FinishedAt.AsTime().Equal(now) || wire.Status != tripv1.TripStatus_TRIP_STATUS_COMPLETED {
		t.Fatal("trip conversion failed")
	}
	point := domain.Position{ID: 1, TripID: trip.ID, Coordinates: trip.StartPoint, RecordedAt: now}
	p := convert.Position(point)
	back, err := convert.PositionInput(&tripv1.AddPositionRequest{TripId: p.TripId, Coordinates: p.Coordinates, RecordedAt: p.RecordedAt})
	if err != nil || back.TripID != point.TripID || back.Coordinates != point.Coordinates || !back.RecordedAt.Equal(now) {
		t.Fatalf("position=%+v err=%v", back, err)
	}
}

func TestAbsentAndInvalidFields(t *testing.T) {
	if got := convert.Trip(domain.Trip{}); got.StartedAt != nil || got.FinishedAt != nil || got.LastPositionAt != nil || got.Status != tripv1.TripStatus_TRIP_STATUS_UNSPECIFIED {
		t.Fatal(got)
	}
	zero := time.Time{}
	if got := convert.Trip(domain.Trip{FinishedAt: &zero, LastPositionAt: &zero}); got.FinishedAt != nil || got.LastPositionAt != nil {
		t.Fatal(got)
	}
	if _, err := convert.CreateInput(nil); err == nil {
		t.Fatal("nil create accepted")
	}
	if _, err := convert.PositionInput(nil); err == nil {
		t.Fatal("nil position accepted")
	}
	if _, err := convert.Coordinates(nil, "point"); err == nil {
		t.Fatal("nil coordinates accepted")
	}
	if _, err := convert.Time(nil, "time"); err == nil {
		t.Fatal("nil time accepted")
	}
	if _, err := convert.Time(&timestamppb.Timestamp{Seconds: math.MaxInt64}, "time"); err == nil {
		t.Fatal("invalid time accepted")
	}
	in := domain.CreateInput{UserID: uuid.New(), DriverID: uuid.New(), StartPoint: domain.Coordinates{Latitude: math.NaN()}}
	if err := in.Validate(); err == nil {
		t.Fatal("NaN accepted")
	}
}
