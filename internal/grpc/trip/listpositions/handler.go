package listpositions

import (
	"context"

	tripv1 "github.com/antei22/tripgo/internal/generated/trip/v1"
	"github.com/antei22/tripgo/internal/grpc/convert"
)

type Handler struct{ service usecase }

func New(service usecase) *Handler { return &Handler{service: service} }
func (h *Handler) ListPositions(ctx context.Context, request *tripv1.ListPositionsRequest) (*tripv1.ListPositionsResponse, error) {
	id, err := convert.ID(request.GetTripId(), "trip_id")
	if err != nil {
		return nil, err
	}
	result, err := h.service.List(ctx, id)
	if err != nil {
		return nil, err
	}
	out := &tripv1.ListPositionsResponse{Positions: make([]*tripv1.Position, 0, len(result))}
	for _, point := range result {
		out.Positions = append(out.Positions, convert.Position(point))
	}
	return out, nil
}
