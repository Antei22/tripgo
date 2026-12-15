package publishcompletion_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"go.uber.org/mock/gomock"

	domain "github.com/antei22/tripgo/internal/domain/trip"
	"github.com/antei22/tripgo/internal/usecase/trip/publishcompletion"
)

func TestPublishAfterSuccessfulFinishOnly(t *testing.T) {
	for _, failure := range []error{nil, domain.ErrTripCompleted} {
		ctrl := gomock.NewController(t)
		finisher := NewMockfinisher(ctrl)
		publisher := NewMockpublisher(ctrl)
		trip := domain.Trip{ID: uuid.New(), Status: domain.StatusCompleted}
		first := finisher.EXPECT().Finish(gomock.Any(), trip.ID).Return(trip, failure)
		if failure == nil {
			publisher.EXPECT().Completed(gomock.Any(), trip).After(first)
		}
		result, err := publishcompletion.New(finisher, publisher).Finish(t.Context(), trip.ID)
		if !errors.Is(err, failure) {
			t.Fatal(err)
		}
		if err == nil && result.ID != trip.ID {
			t.Fatal("trip changed")
		}
	}
}
