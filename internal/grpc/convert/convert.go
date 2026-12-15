package convert

import (
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	domain "github.com/antei22/tripgo/internal/domain/trip"
	tripv1 "github.com/antei22/tripgo/internal/generated/trip/v1"
)

func ID(raw, field string) (uuid.UUID, error) {
	id, err := uuid.Parse(raw)
	if err != nil || id == uuid.Nil {
		return uuid.Nil, Invalid(field, "must be a non-zero UUID")
	}
	return id, nil
}

func Invalid(field, reason string) error {
	return &domain.ValidationError{Field: field, Reason: reason}
}

func Coordinates(in *tripv1.Coordinates, field string) (domain.Coordinates, error) {
	if in == nil {
		return domain.Coordinates{}, Invalid(field, "is required")
	}
	return domain.Coordinates{Latitude: in.Latitude, Longitude: in.Longitude}, nil
}

func Time(in *timestamppb.Timestamp, field string) (time.Time, error) {
	if in == nil {
		return time.Time{}, Invalid(field, "is required")
	}
	if err := in.CheckValid(); err != nil {
		return time.Time{}, Invalid(field, "invalid timestamp")
	}
	return in.AsTime(), nil
}

func Timestamp(in time.Time) *timestamppb.Timestamp {
	if in.IsZero() {
		return nil
	}
	return timestamppb.New(in)
}

func optionalTime(in *time.Time) *timestamppb.Timestamp {
	if in == nil {
		return nil
	}
	return Timestamp(*in)
}

func Trip(in domain.Trip) *tripv1.Trip {
	state := tripv1.TripStatus_TRIP_STATUS_UNSPECIFIED
	switch in.Status {
	case domain.StatusActive:
		state = tripv1.TripStatus_TRIP_STATUS_ACTIVE
	case domain.StatusCompleted:
		state = tripv1.TripStatus_TRIP_STATUS_COMPLETED
	}
	return &tripv1.Trip{
		Id: in.ID.String(), UserId: in.UserID.String(), DriverId: in.DriverID.String(),
		StartPoint: coordinatesToProto(in.StartPoint), EndPoint: coordinatesToProto(in.EndPoint),
		Price: in.Price, Status: state, StartedAt: Timestamp(in.StartedAt),
		FinishedAt: optionalTime(in.FinishedAt), LastPositionAt: optionalTime(in.LastPositionAt),
	}
}

func Position(in domain.Position) *tripv1.Position {
	return &tripv1.Position{
		Id: in.ID, TripId: in.TripID.String(),
		Coordinates: coordinatesToProto(in.Coordinates), RecordedAt: Timestamp(in.RecordedAt),
	}
}

func coordinatesToProto(in domain.Coordinates) *tripv1.Coordinates {
	return &tripv1.Coordinates{Latitude: in.Latitude, Longitude: in.Longitude}
}

func CreateInput(in *tripv1.CreateTripRequest) (domain.CreateInput, error) {
	if in == nil {
		return domain.CreateInput{}, Invalid("request", "is required")
	}
	user, err := ID(in.UserId, "user_id")
	if err != nil {
		return domain.CreateInput{}, err
	}
	driver, err := ID(in.DriverId, "driver_id")
	if err != nil {
		return domain.CreateInput{}, err
	}
	start, err := Coordinates(in.StartPoint, "start_point")
	if err != nil {
		return domain.CreateInput{}, err
	}
	end, err := Coordinates(in.EndPoint, "end_point")
	if err != nil {
		return domain.CreateInput{}, err
	}
	return domain.CreateInput{UserID: user, DriverID: driver, StartPoint: start, EndPoint: end, Price: in.Price}, nil
}

func PositionInput(in *tripv1.AddPositionRequest) (domain.PositionInput, error) {
	if in == nil {
		return domain.PositionInput{}, Invalid("request", "is required")
	}
	id, err := ID(in.TripId, "trip_id")
	if err != nil {
		return domain.PositionInput{}, err
	}
	point, err := Coordinates(in.Coordinates, "coordinates")
	if err != nil {
		return domain.PositionInput{}, err
	}
	at, err := Time(in.RecordedAt, "recorded_at")
	if err != nil {
		return domain.PositionInput{}, err
	}
	return domain.PositionInput{TripID: id, Coordinates: point, RecordedAt: at}, nil
}
