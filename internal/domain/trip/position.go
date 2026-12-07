package trip

import (
	"math"
	"time"

	"github.com/google/uuid"
)

type Position struct {
	ID          int64
	TripID      uuid.UUID
	Coordinates Coordinates
	RecordedAt  time.Time
}

type PositionInput struct {
	TripID      uuid.UUID
	Coordinates Coordinates
	RecordedAt  time.Time
}

// StaleTrip is a database snapshot, not an in-memory registry of active trips.
type StaleTrip struct {
	ID         uuid.UUID
	DriverID   uuid.UUID
	LastSeenAt time.Time
}

func (in PositionInput) Validate(now time.Time) error {
	switch {
	case in.TripID == uuid.Nil:
		return &ValidationError{Field: "trip_id", Reason: nonZeroUUIDReason}
	case math.IsNaN(in.Coordinates.Latitude) || math.IsInf(in.Coordinates.Latitude, 0) || in.Coordinates.Latitude < -90 || in.Coordinates.Latitude > 90:
		return &ValidationError{Field: "coordinates.latitude", Reason: "out of range"}
	case math.IsNaN(in.Coordinates.Longitude) || math.IsInf(in.Coordinates.Longitude, 0) || in.Coordinates.Longitude < -180 || in.Coordinates.Longitude > 180:
		return &ValidationError{Field: "coordinates.longitude", Reason: "out of range"}
	case in.RecordedAt.IsZero():
		return &ValidationError{Field: "recorded_at", Reason: "is required"}
	case in.RecordedAt.After(now.Add(time.Minute)):
		return &ValidationError{Field: "recorded_at", Reason: "must not be more than a minute in the future"}
	}
	return nil
}
