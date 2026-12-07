package listpositions

import (
	"context"

	"github.com/google/uuid"

	domain "github.com/antei22/tripgo/internal/domain/trip"
)

type tripRepository interface {
	Get(context.Context, uuid.UUID) (domain.Trip, error)
	Positions(context.Context, uuid.UUID) ([]domain.Position, error)
}
