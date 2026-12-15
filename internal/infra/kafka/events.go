package kafka

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	domain "github.com/antei22/tripgo/internal/domain/trip"
)

//go:generate go tool mockgen -source=events.go -destination=mocks_test.go -package=kafka
type recordPublisher interface {
	Publish(context.Context, *kgo.Record) error
}
type Events struct {
	producer  recordPublisher
	topic     string
	logger    *slog.Logger
	published metric.Int64Counter
}

func NewEvents(producer recordPublisher, topic string, logger *slog.Logger) (*Events, error) {
	published, err := otel.Meter(instrumentationName).Int64Counter("tripgo.events.published")
	if err != nil {
		return nil, fmt.Errorf("create event counter: %w", err)
	}
	return &Events{producer: producer, topic: topic, logger: logger, published: published}, nil
}

type completedEvent struct {
	EventID    uuid.UUID  `json:"event_id"`
	EventType  string     `json:"event_type"`
	TripID     uuid.UUID  `json:"trip_id"`
	UserID     uuid.UUID  `json:"user_id"`
	DriverID   uuid.UUID  `json:"driver_id"`
	Price      int64      `json:"price"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
	OccurredAt time.Time  `json:"occurred_at"`
}

// Completed records publication failure without undoing the committed trip.
func (e *Events) Completed(ctx context.Context, trip domain.Trip) {
	finishedAt := trip.FinishedAt
	if finishedAt != nil {
		utc := finishedAt.UTC()
		finishedAt = &utc
	}
	event := completedEvent{
		EventID: uuid.New(), EventType: "trip.completed", TripID: trip.ID, UserID: trip.UserID, DriverID: trip.DriverID,
		Price: trip.Price, StartedAt: trip.StartedAt.UTC(), FinishedAt: finishedAt, OccurredAt: time.Now().UTC(),
	}
	body, err := json.Marshal(event)
	if err == nil {
		err = e.producer.Publish(ctx, &kgo.Record{
			Topic: e.topic, Key: []byte(trip.ID.String()), Value: body,
			Headers: []kgo.RecordHeader{
				{Key: "event_type", Value: []byte(event.EventType)},
				{Key: "event_id", Value: []byte(event.EventID.String())},
				{Key: "content-type", Value: []byte("application/json")},
			},
		})
	}
	result := "ok"
	if err != nil {
		result = "error"
		e.logger.ErrorContext(ctx, "trip completion event lost", "trip_id", trip.ID, "event_id", event.EventID, "error", err)
	}
	e.published.Add(ctx, 1, metric.WithAttributes(attribute.String("event_type", event.EventType), attribute.String("result", result)))
}
