package httpserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/mock/gomock"

	domain "github.com/antei22/tripgo/internal/domain/trip"
	"github.com/antei22/tripgo/internal/httpserver"
)

func TestPositionHandlers(t *testing.T) {
	id := uuid.New()
	path := "/api/v1/trips/" + id.String() + "/positions"
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	valid := `{"coordinates":{"latitude":59.93,"longitude":30.33},"recorded_at":"2026-12-04T12:00:00Z"}`
	tests := []struct {
		name, method, path, body string
		status                   int
		code                     string
		serviceErr               error
		call                     bool
	}{
		{name: "save", method: http.MethodPost, path: path, body: valid, status: 201, call: true},
		{name: "missing trip", method: http.MethodPost, path: path, body: valid, status: 404, code: tripNotFound, serviceErr: domain.ErrTripNotFound, call: true},
		{name: "completed", method: http.MethodPost, path: path, body: valid, status: 409, code: "trip_completed", serviceErr: domain.ErrTripCompleted, call: true},
		{name: "missing body", method: http.MethodPost, path: path, body: `{}`, status: 400, code: invalidRequest},
		{name: "null coordinate", method: http.MethodPost, path: path, body: strings.Replace(valid, "59.93", "null", 1), status: 400, code: invalidRequest},
		{name: "invalid time", method: http.MethodPost, path: path, body: strings.Replace(valid, "2026-12-04T12:00:00Z", "yesterday", 1), status: 400, code: invalidRequest},
		{name: "future", method: http.MethodPost, path: path, body: strings.Replace(valid, "12:00:00", "12:02:00", 1), status: 400, code: invalidRequest, call: true},
		{name: "out of range", method: http.MethodPost, path: path, body: strings.Replace(valid, "59.93", "91", 1), status: 400, code: invalidRequest, call: true},
		{name: "unknown field", method: http.MethodPost, path: path, body: strings.Replace(valid, `"latitude"`, `"unknown":0,"latitude"`, 1), status: 400, code: invalidRequest},
		{name: "two objects", method: http.MethodPost, path: path, body: valid + valid, status: 400, code: invalidRequest},
		{name: "invalid uuid", method: http.MethodPost, path: "/api/v1/trips/wrong/positions", body: valid, status: 400, code: invalidRequest},
		{name: "empty route", method: http.MethodGet, path: path, status: 200},
		{name: "missing route", method: http.MethodGet, path: path, status: 404, code: tripNotFound, serviceErr: domain.ErrTripNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			saver, lister := NewMockcreatePositionService(ctrl), NewMocklistPositionsService(ctrl)
			if tt.call {
				saver.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, in domain.PositionInput) (domain.Position, error) {
					if in.TripID != id {
						t.Errorf("trip=%v", in.TripID)
					}
					if err := in.Validate(now); err != nil {
						return domain.Position{}, err
					}
					return domain.Position{ID: 42, TripID: id, Coordinates: in.Coordinates, RecordedAt: in.RecordedAt}, tt.serviceErr
				})
			}
			if tt.method == http.MethodGet {
				lister.EXPECT().List(gomock.Any(), id).Return(nil, tt.serviceErr)
			}
			handler := httpserver.NewRouter(httpserver.NewHandler(NewMockcreateService(ctrl), NewMockgetService(ctrl), NewMockfinishService(ctrl), saver, lister, NewMockpinger(ctrl), time.Second, slog.New(slog.NewJSONHandler(io.Discard, nil))))
			request := httptest.NewRequest(tt.method, tt.path, bytes.NewBufferString(tt.body))
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != tt.status {
				t.Fatalf("HTTP %d: %s", response.Code, response.Body)
			}
			if tt.code != "" {
				var body struct {
					Code string `json:"code"`
				}
				if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || body.Code != tt.code {
					t.Fatalf("problem=%s error=%v", response.Body, err)
				}
			}
			if tt.name == "empty route" && strings.TrimSpace(response.Body.String()) != `{"positions":[]}` {
				t.Fatal(response.Body.String())
			}
		})
	}
}
