package create

import (
	"context"

	tripv1 "github.com/antei22/tripgo/internal/generated/trip/v1"
	"github.com/antei22/tripgo/internal/grpc/convert"
)

type Handler struct{ service usecase }

func New(service usecase) *Handler { return &Handler{service: service} }
func (h *Handler) CreateTrip(ctx context.Context, request *tripv1.CreateTripRequest) (*tripv1.Trip, error) {
	input, err := convert.CreateInput(request)
	if err != nil {
		return nil, err
	}
	result, err := h.service.Create(ctx, input)
	if err != nil {
		return nil, err
	}
	return convert.Trip(result), nil
}
