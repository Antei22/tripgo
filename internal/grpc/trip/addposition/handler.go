package addposition

import (
	"context"

	tripv1 "github.com/antei22/tripgo/internal/generated/trip/v1"
	"github.com/antei22/tripgo/internal/grpc/convert"
)

type Handler struct{ service usecase }

func New(service usecase) *Handler { return &Handler{service: service} }
func (h *Handler) AddPosition(ctx context.Context, request *tripv1.AddPositionRequest) (*tripv1.Position, error) {
	input, err := convert.PositionInput(request)
	if err != nil {
		return nil, err
	}
	result, err := h.service.Create(ctx, input)
	if err != nil {
		return nil, err
	}
	return convert.Position(result), nil
}
