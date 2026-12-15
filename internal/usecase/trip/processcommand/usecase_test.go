package processcommand_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/mock/gomock"

	domain "github.com/antei22/tripgo/internal/domain/trip"
	"github.com/antei22/tripgo/internal/usecase/trip/processcommand"
)

func TestProcessCommand(t *testing.T) {
	failure := errors.New("database failed")
	for _, tt := range []struct {
		name                 string
		exists, inserted     bool
		createErr, insertErr error
		duplicate            bool
		wantErr              error
	}{
		{"new", false, true, nil, nil, false, nil},
		{"duplicate", true, false, nil, nil, true, nil},
		{"concurrent duplicate", false, false, nil, nil, true, nil},
		{"driver busy", false, false, domain.ErrDriverBusy, nil, false, domain.ErrDriverBusy},
		{"inbox failure", false, false, nil, failure, false, failure},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			creator := NewMockcreator(ctrl)
			inbox := NewMockinbox(ctrl)
			tx := NewMocktransactionManager(ctrl)
			command := domain.CreateCommand{ID: uuid.New(), IssuedAt: time.Now(), Input: domain.CreateInput{UserID: uuid.New(), DriverID: uuid.New()}}
			trip := domain.Trip{ID: uuid.New()}
			rolledBack := false
			tx.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, fn func(context.Context) error) error {
				err := fn(ctx)
				rolledBack = err != nil
				return err
			})
			first := inbox.EXPECT().Lock(gomock.Any(), command.ID).Return(nil)
			inbox.EXPECT().Exists(gomock.Any(), command.ID).Return(tt.exists, nil).After(first)
			if !tt.exists {
				creator.EXPECT().Create(gomock.Any(), command.Input).Return(trip, tt.createErr)
				if tt.createErr == nil {
					inbox.EXPECT().Insert(gomock.Any(), command.ID, trip.ID).Return(tt.inserted, tt.insertErr)
				}
			}
			duplicate, err := processcommand.New(creator, inbox, tx).Execute(t.Context(), command)
			if duplicate != tt.duplicate || !errors.Is(err, tt.wantErr) {
				t.Fatalf("duplicate=%v err=%v", duplicate, err)
			}
			if (tt.duplicate || tt.wantErr != nil) && !rolledBack {
				t.Fatal("transaction was not rolled back")
			}
		})
	}
}

func TestInvalidCommandDoesNotStartTransaction(t *testing.T) {
	ctrl := gomock.NewController(t)
	service := processcommand.New(NewMockcreator(ctrl), NewMockinbox(ctrl), NewMocktransactionManager(ctrl))
	if _, err := service.Execute(t.Context(), domain.CreateCommand{}); err == nil {
		t.Fatal("invalid command accepted")
	}
}
