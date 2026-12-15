package createposition

import (
	"log/slog"
	"net/http"
	"time"

	domain "github.com/antei22/tripgo/internal/domain/trip"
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
	if !common.HasJSONContentType(r) {
		common.WriteInvalidRequest(w, r, "Content-Type must be application/json")
		return
	}
	var body struct {
		Coordinates *struct {
			Latitude  *float64 `json:"latitude"`
			Longitude *float64 `json:"longitude"`
		} `json:"coordinates"`
		RecordedAt *time.Time `json:"recorded_at"`
	}
	if err := common.DecodeJSON(w, r, &body); err != nil || body.Coordinates == nil || body.Coordinates.Latitude == nil || body.Coordinates.Longitude == nil || body.RecordedAt == nil {
		common.WriteInvalidRequest(w, r, "Request body contains invalid position data")
		return
	}
	position, err := h.service.Create(r.Context(), domain.PositionInput{
		TripID: id, Coordinates: domain.Coordinates{Latitude: *body.Coordinates.Latitude, Longitude: *body.Coordinates.Longitude},
		RecordedAt: body.RecordedAt.UTC(),
	})
	if err != nil {
		common.WriteServiceError(w, r, err, h.logger)
		return
	}
	common.WriteJSON(w, http.StatusCreated, common.PositionToAPI(position))
}
