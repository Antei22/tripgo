package tripcommands

import (
	"encoding/json"
	"fmt"
	"mime"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"

	domain "github.com/antei22/tripgo/internal/domain/trip"
)

type coordinates struct {
	Latitude  *float64 `json:"latitude"`
	Longitude *float64 `json:"longitude"`
}
type command struct {
	ID       uuid.UUID    `json:"command_id"`
	UserID   uuid.UUID    `json:"user_id"`
	DriverID uuid.UUID    `json:"driver_id"`
	Start    *coordinates `json:"start_point"`
	End      *coordinates `json:"end_point"`
	Price    *int64       `json:"price"`
	IssuedAt time.Time    `json:"issued_at"`
}

func decode(record *kgo.Record) (domain.CreateCommand, error) {
	contentType := ""
	for _, header := range record.Headers {
		if header.Key == "content-type" {
			contentType = string(header.Value)
		}
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil || mediaType != "application/json" {
		return domain.CreateCommand{}, fmt.Errorf("content-type must be application/json")
	}
	var body command
	if err := json.Unmarshal(record.Value, &body); err != nil {
		return domain.CreateCommand{}, fmt.Errorf("decode command: %w", err)
	}
	if body.Start == nil || body.End == nil || body.Start.Latitude == nil || body.Start.Longitude == nil || body.End.Latitude == nil || body.End.Longitude == nil || body.Price == nil {
		return domain.CreateCommand{}, fmt.Errorf("command is missing coordinates or price")
	}
	if string(record.Key) != body.DriverID.String() {
		return domain.CreateCommand{}, fmt.Errorf("message key must equal driver_id")
	}
	out := domain.CreateCommand{ID: body.ID, IssuedAt: body.IssuedAt, Input: domain.CreateInput{
		UserID: body.UserID, DriverID: body.DriverID, Price: *body.Price,
		StartPoint: domain.Coordinates{Latitude: *body.Start.Latitude, Longitude: *body.Start.Longitude},
		EndPoint:   domain.Coordinates{Latitude: *body.End.Latitude, Longitude: *body.End.Longitude},
	}}
	if err := out.Validate(); err != nil {
		return domain.CreateCommand{}, err
	}
	return out, nil
}
