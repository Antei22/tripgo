package createposition_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/mock/gomock"

	domain "github.com/antei22/tripgo/internal/domain/trip"
	"github.com/antei22/tripgo/internal/usecase/trip/createposition"
)

func TestCreatePositionTransactionAndCancellation(t *testing.T) {
	const (
		stageLock      = "lock"
		stageCompleted = "completed"
		stageInsert    = "insert"
	)
	failure := errors.New("database unavailable")
	tests := []struct {
		name  string
		stage string
		want  error
	}{
		{"success", "success", nil},
		{"missing", stageLock, domain.ErrTripNotFound},
		{stageCompleted, stageCompleted, domain.ErrTripCompleted},
		{"insert fails", stageInsert, failure},
		{"update fails", "update", failure},
		{"commit fails", "commit", failure},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			repo, tx, pending := NewMocktripRepository(ctrl), NewMocktransactionManager(ctrl), NewMockpendingRequests(ctrl)
			now := time.Now().UTC()
			in := domain.PositionInput{TripID: uuid.New(), RecordedAt: now}
			want := domain.Position{ID: 42, TripID: in.TripID, RecordedAt: in.RecordedAt}
			var committed bool
			tx.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, fn func(context.Context) error) error {
				if err := fn(ctx); err != nil {
					return err
				}
				if tt.stage == "commit" {
					return failure
				}
				committed = true
				return nil
			})
			tr := domain.Trip{ID: in.TripID, Status: domain.StatusActive}
			var lockErr error
			if tt.stage == stageLock {
				lockErr = domain.ErrTripNotFound
			}
			if tt.stage == stageCompleted {
				tr.Status = domain.StatusCompleted
			}
			repo.EXPECT().GetForUpdate(gomock.Any(), in.TripID).Return(tr, lockErr)
			if tt.stage != stageLock && tt.stage != stageCompleted {
				var insertErr error
				if tt.stage == stageInsert {
					insertErr = failure
				}
				repo.EXPECT().AddPosition(gomock.Any(), in).Return(want, insertErr)
				if tt.stage != stageInsert {
					var updateErr error
					if tt.stage == "update" {
						updateErr = failure
					}
					repo.EXPECT().UpdateLastPosition(gomock.Any(), in.TripID, now).Return(updateErr)
				}
			}
			if tt.want == nil {
				pending.EXPECT().Cancel(in.TripID).Do(func(uuid.UUID) {
					if !committed {
						t.Error("cancelled before commit")
					}
				})
			}
			service, err := createposition.NewService(repo, tx, pending, func() time.Time { return now })
			if err != nil {
				t.Fatal(err)
			}
			got, err := service.Create(t.Context(), in)
			if !errors.Is(err, tt.want) {
				t.Fatalf("error=%v, want %v", err, tt.want)
			}
			if tt.want == nil && got != want {
				t.Fatalf("position=%+v", got)
			}
		})
	}
}

func TestInvalidPositionDoesNotStartTransaction(t *testing.T) {
	ctrl := gomock.NewController(t)
	now := time.Now().UTC()
	service, err := createposition.NewService(NewMocktripRepository(ctrl), NewMocktransactionManager(ctrl), NewMockpendingRequests(ctrl), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.Create(t.Context(), domain.PositionInput{TripID: uuid.New(), RecordedAt: now.Add(2 * time.Minute)})
	var validation *domain.ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("expected validation: %v", err)
	}
}
