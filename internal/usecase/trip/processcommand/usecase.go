package processcommand

import (
	"context"
	"errors"
	"fmt"

	domain "github.com/antei22/tripgo/internal/domain/trip"
)

var errDuplicate = errors.New("command already processed")

type Service struct {
	creator creator
	inbox   inbox
	tx      transactionManager
}

func New(creator creator, inbox inbox, tx transactionManager) *Service {
	return &Service{creator: creator, inbox: inbox, tx: tx}
}

func (s *Service) Execute(ctx context.Context, command domain.CreateCommand) (bool, error) {
	if err := command.Validate(); err != nil {
		return false, err
	}
	err := s.tx.Do(ctx, func(ctx context.Context) error {
		if err := s.inbox.Lock(ctx, command.ID); err != nil {
			return err
		}
		exists, err := s.inbox.Exists(ctx, command.ID)
		if err != nil {
			return err
		}
		if exists {
			return errDuplicate
		}
		trip, err := s.creator.Create(ctx, command.Input)
		if err != nil {
			return fmt.Errorf("create commanded trip: %w", err)
		}
		inserted, err := s.inbox.Insert(ctx, command.ID, trip.ID)
		if err != nil {
			return err
		}
		// Roll back the entire transaction if another writer inserted the ID.
		if !inserted {
			return errDuplicate
		}
		return nil
	})
	if errors.Is(err, errDuplicate) {
		return true, nil
	}
	return false, err
}
