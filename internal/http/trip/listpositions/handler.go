package listpositions

import (
	"log/slog"
	"net/http"

	api "github.com/antei22/tripgo/internal/generated"
	"github.com/antei22/tripgo/internal/http/common"
)

type Handler struct {
	service usecase
	logger  *slog.Logger
}

func New(service usecase, logger *slog.Logger) *Handler {
	return &Handler{service: service, logger: logger}
}

func (h *Handler) Handle(w http.ResponseWriter, r *http.Request, id api.TripId) {
	positions, err := h.service.List(r.Context(), id)
	if err != nil {
		common.WriteServiceError(w, r, err, h.logger)
		return
	}
	result := make([]api.TripPosition, 0, len(positions))
	for _, p := range positions {
		result = append(result, common.PositionToAPI(p))
	}
	common.WriteJSON(w, http.StatusOK, api.TripPositionsResponse{Positions: result})
}
