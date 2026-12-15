package kafka

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.uber.org/mock/gomock"

	domain "github.com/antei22/tripgo/internal/domain/trip"
)

func TestCompletedEventAndFailureMetric(t *testing.T) {
	for _, failure := range []error{nil, errors.New("broker unavailable")} {
		ctrl := gomock.NewController(t)
		publisher := NewMockrecordPublisher(ctrl)
		reader := sdkmetric.NewManualReader()
		provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
		otel.SetMeterProvider(provider)
		t.Cleanup(func() {
			otel.SetMeterProvider(metricnoop.NewMeterProvider())
			_ = provider.Shutdown(context.Background())
		})
		events, err := NewEvents(publisher, "events", slog.New(slog.NewJSONHandler(io.Discard, nil)))
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().In(time.FixedZone("UTC+3", 10800))
		trip := domain.Trip{ID: uuid.New(), UserID: uuid.New(), DriverID: uuid.New(), Price: 1450, Status: domain.StatusCompleted, StartedAt: now.Add(-time.Hour), FinishedAt: &now}
		publisher.EXPECT().Publish(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, record *kgo.Record) error {
			if record.Topic != "events" || string(record.Key) != trip.ID.String() {
				t.Fatalf("wrong routing: %+v", record)
			}
			var event completedEvent
			if err := json.Unmarshal(record.Value, &event); err != nil {
				t.Fatal(err)
			}
			headers := make(map[string]string)
			for _, header := range record.Headers {
				headers[header.Key] = string(header.Value)
			}
			if event.EventID == uuid.Nil || headers["event_id"] != event.EventID.String() || headers["event_type"] != "trip.completed" || headers["content-type"] != "application/json" {
				t.Fatal("invalid event headers")
			}
			if event.TripID != trip.ID || event.UserID != trip.UserID || event.DriverID != trip.DriverID || event.Price != 1450 || event.FinishedAt == nil || !event.FinishedAt.Equal(now) || event.OccurredAt.IsZero() {
				t.Fatalf("event=%+v", event)
			}
			assertEventTimestampsUTC(t, event, trip.StartedAt)
			return failure
		})
		events.Completed(t.Context(), trip)
		var data metricdata.ResourceMetrics
		if err := reader.Collect(t.Context(), &data); err != nil {
			t.Fatal(err)
		}
		expected := "ok"
		if failure != nil {
			expected = "error"
		}
		found := false
		for _, scope := range data.ScopeMetrics {
			for _, m := range scope.Metrics {
				if m.Name == "tripgo.events.published" {
					sum := m.Data.(metricdata.Sum[int64])
					for _, point := range sum.DataPoints {
						result, _ := point.Attributes.Value("result")
						if result.AsString() == expected && point.Value == 1 {
							found = true
						}
					}
				}
			}
		}
		if !found {
			t.Fatalf("missing publication metric result=%s", expected)
		}
	}
}

func assertEventTimestampsUTC(t *testing.T, event completedEvent, startedAt time.Time) {
	t.Helper()
	if event.FinishedAt == nil || !event.StartedAt.Equal(startedAt) || event.StartedAt.Location() != time.UTC || event.FinishedAt.Location() != time.UTC || event.OccurredAt.Location() != time.UTC {
		t.Fatal("event timestamps must preserve their instants and use UTC")
	}
}
