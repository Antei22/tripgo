package listpositions

import (
	"context"

	"github.com/google/uuid"

	domain "github.com/antei22/tripgo/internal/domain/trip"
)

type usecase interface {
	List(context.Context, uuid.UUID) ([]domain.Position, error)
}
