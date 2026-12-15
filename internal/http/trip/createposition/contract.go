package createposition

import (
	"context"

	domain "github.com/antei22/tripgo/internal/domain/trip"
)

type usecase interface {
	Create(context.Context, domain.PositionInput) (domain.Position, error)
}
