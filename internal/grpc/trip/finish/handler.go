package finish

import (
	"context"

	tripv1 "github.com/antei22/tripgo/internal/generated/trip/v1"
	"github.com/antei22/tripgo/internal/grpc/convert"
)

type Handler struct{ service usecase }

func New(service usecase) *Handler { return &Handler{service: service} }
func (h *Handler) FinishTrip(ctx context.Context, request *tripv1.FinishTripRequest) (*tripv1.Trip, error) {
	id, err := convert.ID(request.GetTripId(), "trip_id")
	if err != nil {
		return nil, err
	}
	result, err := h.service.Finish(ctx, id)
	if err != nil {
		return nil, err
	}
	return convert.Trip(result), nil
}
