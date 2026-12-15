package publishcompletion

import (
	"context"

	"github.com/google/uuid"

	domain "github.com/antei22/tripgo/internal/domain/trip"
)

type Service struct {
	finisher  finisher
	publisher publisher
}

func New(finisher finisher, publisher publisher) *Service {
	return &Service{finisher: finisher, publisher: publisher}
}

func (s *Service) Finish(ctx context.Context, id uuid.UUID) (domain.Trip, error) {
	trip, err := s.finisher.Finish(ctx, id)
	if err != nil {
		return domain.Trip{}, err
	}
	s.publisher.Completed(ctx, trip)
	return trip, nil
}
