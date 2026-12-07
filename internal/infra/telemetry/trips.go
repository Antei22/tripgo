package telemetry

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
)

// RegisterActiveTrips observes persisted state, including trips created before restart.
func RegisterActiveTrips(pool *pgxpool.Pool, timeout time.Duration) (func() error, error) {
	meter := otel.Meter("trip-service/trips")
	gauge, err := meter.Int64ObservableGauge("tripgo.trips.active", metric.WithUnit("{trip}"))
	if err != nil {
		return nil, fmt.Errorf("create active trips gauge: %w", err)
	}
	registration, err := meter.RegisterCallback(func(ctx context.Context, observer metric.Observer) error {
		queryCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		var count int64
		if err := pool.QueryRow(queryCtx, "SELECT count(*) FROM trips WHERE status = $1", "active").Scan(&count); err != nil {
			return fmt.Errorf("count active trips: %w", err)
		}
		observer.ObserveInt64(gauge, count)
		return nil
	}, gauge)
	if err != nil {
		return nil, fmt.Errorf("register active trips gauge: %w", err)
	}
	return registration.Unregister, nil
}
