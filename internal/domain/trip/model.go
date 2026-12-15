package trip

import (
	"errors"
	"math"
	"time"

	"github.com/google/uuid"
)

type Status string

const (
	StatusActive    Status = "active"
	StatusCompleted Status = "completed"

	nonZeroUUIDReason = "must be a non-zero UUID"
)

var (
	ErrTripNotFound  = errors.New("trip not found")
	ErrTripCompleted = errors.New("trip already completed")
	ErrDriverBusy    = errors.New("driver already has an active trip")
)

type Coordinates struct {
	Latitude  float64
	Longitude float64
}

type Trip struct {
	ID             uuid.UUID
	UserID         uuid.UUID
	DriverID       uuid.UUID
	StartPoint     Coordinates
	EndPoint       Coordinates
	Price          int64
	Status         Status
	StartedAt      time.Time
	FinishedAt     *time.Time
	LastPositionAt *time.Time
}

type CreateInput struct {
	UserID     uuid.UUID
	DriverID   uuid.UUID
	StartPoint Coordinates
	EndPoint   Coordinates
	Price      int64
}

// Finish enforces the trip state transition.
func (t *Trip) Finish(at time.Time) error {
	if t.Status != StatusActive {
		return ErrTripCompleted
	}
	t.Status = StatusCompleted
	t.FinishedAt = &at
	return nil
}

// ValidationError describes a field that violates a trip rule.
type ValidationError struct{ Field, Reason string }

func (e *ValidationError) Error() string { return e.Field + ": " + e.Reason }
func (in CreateInput) Validate() error {
	const outOfRange = "out of range"
	switch {
	case in.UserID == uuid.Nil:
		return &ValidationError{Field: "user_id", Reason: nonZeroUUIDReason}
	case in.DriverID == uuid.Nil:
		return &ValidationError{Field: "driver_id", Reason: nonZeroUUIDReason}
	case in.Price < 0:
		return &ValidationError{Field: "price", Reason: "must be non-negative"}
	case !finiteRange(in.StartPoint.Latitude, -90, 90):
		return &ValidationError{Field: "start_point.latitude", Reason: outOfRange}
	case !finiteRange(in.StartPoint.Longitude, -180, 180):
		return &ValidationError{Field: "start_point.longitude", Reason: outOfRange}
	case !finiteRange(in.EndPoint.Latitude, -90, 90):
		return &ValidationError{Field: "end_point.latitude", Reason: outOfRange}
	case !finiteRange(in.EndPoint.Longitude, -180, 180):
		return &ValidationError{Field: "end_point.longitude", Reason: outOfRange}
	}
	return nil
}

func finiteRange(value, low, high float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value >= low && value <= high
}
