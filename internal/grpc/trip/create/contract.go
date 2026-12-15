package create

import (
	"context"

	domain "github.com/antei22/tripgo/internal/domain/trip"
)

type usecase interface {
	Create(context.Context, domain.CreateInput) (domain.Trip, error)
}
