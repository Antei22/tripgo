package createposition

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"

	domain "github.com/antei22/tripgo/internal/domain/trip"
)

type Service struct {
	repository tripRepository
	tx         transactionManager
	pending    pendingRequests
	now        func() time.Time
	saved      metric.Int64Counter
}

func NewService(repo tripRepository, tx transactionManager, pending pendingRequests, now func() time.Time) (*Service, error) {
	saved, err := otel.Meter("trip-service/positions").Int64Counter("tripgo.positions.saved")
	if err != nil {
		return nil, fmt.Errorf("create positions counter: %w", err)
	}
	return &Service{repository: repo, tx: tx, pending: pending, now: now, saved: saved}, nil
}

func (s *Service) Create(ctx context.Context, in domain.PositionInput) (domain.Position, error) {
	if err := in.Validate(s.now()); err != nil {
		return domain.Position{}, err
	}
	var result domain.Position
	err := s.tx.Do(ctx, func(ctx context.Context) error {
		tr, err := s.repository.GetForUpdate(ctx, in.TripID)
		if err != nil {
			return fmt.Errorf("lock trip for position: %w", err)
		}
		if tr.Status != domain.StatusActive {
			return domain.ErrTripCompleted
		}
		result, err = s.repository.AddPosition(ctx, in)
		if err != nil {
			return fmt.Errorf("save position: %w", err)
		}
		if err := s.repository.UpdateLastPosition(ctx, in.TripID, in.RecordedAt); err != nil {
			return fmt.Errorf("advance trip position time: %w", err)
		}
		return nil
	})
	if err != nil {
		return domain.Position{}, err
	}
	// Cancel only after commit: rolled-back writes must not suppress a push.
	s.pending.Cancel(in.TripID)
	s.saved.Add(ctx, 1)
	return result, nil
}
