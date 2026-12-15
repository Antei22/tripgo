package get

import (
	"context"

	"github.com/google/uuid"

	domain "github.com/antei22/tripgo/internal/domain/trip"
)

type usecase interface {
	Get(context.Context, uuid.UUID) (domain.Trip, error)
}
