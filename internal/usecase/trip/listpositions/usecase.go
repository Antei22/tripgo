package listpositions

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	domain "github.com/antei22/tripgo/internal/domain/trip"
)

type Service struct{ repository tripRepository }

func NewService(repo tripRepository) *Service { return &Service{repository: repo} }

func (s *Service) List(ctx context.Context, tripID uuid.UUID) ([]domain.Position, error) {
	if _, err := s.repository.Get(ctx, tripID); err != nil {
		return nil, fmt.Errorf("get route trip: %w", err)
	}
	result, err := s.repository.Positions(ctx, tripID)
	if err != nil {
		return nil, fmt.Errorf("get route: %w", err)
	}
	return result, nil
}
