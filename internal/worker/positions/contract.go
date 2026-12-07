package positions

import (
	"context"
	"time"

	"github.com/google/uuid"

	domain "github.com/antei22/tripgo/internal/domain/trip"
)

//go:generate go tool mockgen -source=contract.go -destination=mocks_test.go -package=positions_test
type tripRepository interface {
	StaleTrips(context.Context, time.Time, time.Duration) ([]domain.StaleTrip, error)
}

type pushGateway interface {
	RequestPosition(context.Context, uuid.UUID, uuid.UUID) error
}

type clock interface {
	Now() time.Time
	NewTicker(time.Duration) Ticker
}

type Ticker interface {
	C() <-chan time.Time
	Stop()
}
