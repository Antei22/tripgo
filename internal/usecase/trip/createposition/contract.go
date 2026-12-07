package createposition

import (
	"context"
	"time"

	"github.com/google/uuid"

	domain "github.com/antei22/tripgo/internal/domain/trip"
)

//go:generate go tool mockgen -source=contract.go -destination=mocks_test.go -package=createposition_test
type tripRepository interface {
	GetForUpdate(context.Context, uuid.UUID) (domain.Trip, error)
	AddPosition(context.Context, domain.PositionInput) (domain.Position, error)
	UpdateLastPosition(context.Context, uuid.UUID, time.Time) error
}

type transactionManager interface {
	Do(context.Context, func(context.Context) error) error
}

type pendingRequests interface {
	Cancel(uuid.UUID)
}
