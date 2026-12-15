package publishcompletion

import (
	"context"

	"github.com/google/uuid"

	domain "github.com/antei22/tripgo/internal/domain/trip"
)

//go:generate go tool mockgen -source=contract.go -destination=mocks_test.go -package=publishcompletion_test
type finisher interface {
	Finish(context.Context, uuid.UUID) (domain.Trip, error)
}

// The publisher handles and records delivery failures; completion is best effort.
type publisher interface {
	Completed(context.Context, domain.Trip)
}
