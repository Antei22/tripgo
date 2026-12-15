package trip

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/antei22/tripgo/internal/database"
	domain "github.com/antei22/tripgo/internal/domain/trip"
)

func (repo *Repository) AddPosition(ctx context.Context, in domain.PositionInput) (domain.Position, error) {
	queryCtx, cancel := context.WithTimeout(ctx, repo.queryTimeout)
	defer cancel()
	result := domain.Position{TripID: in.TripID, Coordinates: in.Coordinates, RecordedAt: in.RecordedAt}
	err := database.Executor(queryCtx, repo.pool).QueryRow(queryCtx, `
        INSERT INTO trip_positions (trip_id, latitude, longitude, recorded_at)
        VALUES ($1, $2, $3, $4) RETURNING id`,
		in.TripID, in.Coordinates.Latitude, in.Coordinates.Longitude, in.RecordedAt).Scan(&result.ID)
	if err != nil {
		return domain.Position{}, fmt.Errorf("insert position: %w", err)
	}
	return result, nil
}

func (repo *Repository) UpdateLastPosition(ctx context.Context, tripID uuid.UUID, at time.Time) error {
	queryCtx, cancel := context.WithTimeout(ctx, repo.queryTimeout)
	defer cancel()
	// PostgreSQL GREATEST ignores NULL. Delayed coordinates never move time backwards.
	_, err := database.Executor(queryCtx, repo.pool).Exec(queryCtx, `
        UPDATE trips SET last_position_at = GREATEST(last_position_at, $2::timestamptz),
            updated_at = now() WHERE id = $1`, tripID, at)
	if err != nil {
		return fmt.Errorf("update last position: %w", err)
	}
	return nil
}

func (repo *Repository) Positions(ctx context.Context, tripID uuid.UUID) ([]domain.Position, error) {
	queryCtx, cancel := context.WithTimeout(ctx, repo.queryTimeout)
	defer cancel()
	rows, err := database.Executor(queryCtx, repo.pool).Query(queryCtx, `
        SELECT id, trip_id, latitude, longitude, recorded_at FROM trip_positions
        WHERE trip_id = $1 ORDER BY recorded_at, id`, tripID)
	if err != nil {
		return nil, fmt.Errorf("query positions: %w", err)
	}
	defer rows.Close()
	result := make([]domain.Position, 0)
	for rows.Next() {
		var p domain.Position
		if err := rows.Scan(&p.ID, &p.TripID, &p.Coordinates.Latitude, &p.Coordinates.Longitude, &p.RecordedAt); err != nil {
			return nil, fmt.Errorf("scan position: %w", err)
		}
		result = append(result, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read positions: %w", err)
	}
	return result, nil
}

func (repo *Repository) StaleTrips(ctx context.Context, now time.Time, staleAfter time.Duration) ([]domain.StaleTrip, error) {
	queryCtx, cancel := context.WithTimeout(ctx, repo.queryTimeout)
	defer cancel()
	rows, err := database.Executor(queryCtx, repo.pool).Query(queryCtx, `
        SELECT id, driver_id, COALESCE(last_position_at, started_at)
        FROM trips WHERE status = 'active'
          AND COALESCE(last_position_at, started_at) < $1::timestamptz - $2::interval
        ORDER BY COALESCE(last_position_at, started_at), id`, now, pgtype.Interval{Microseconds: staleAfter.Microseconds(), Valid: true})
	if err != nil {
		return nil, fmt.Errorf("query stale trips: %w", err)
	}
	defer rows.Close()
	result := make([]domain.StaleTrip, 0)
	for rows.Next() {
		var tr domain.StaleTrip
		if err := rows.Scan(&tr.ID, &tr.DriverID, &tr.LastSeenAt); err != nil {
			return nil, fmt.Errorf("scan stale trip: %w", err)
		}
		result = append(result, tr)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read stale trips: %w", err)
	}
	return result, nil
}
