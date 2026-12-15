package tripcommands_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"

	"github.com/antei22/tripgo/internal/consumer/tripcommands"
	domain "github.com/antei22/tripgo/internal/domain/trip"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }
func validMessage(t *testing.T) *kgo.Record {
	t.Helper()
	driver := uuid.NewString()
	body := map[string]any{
		"command_id": uuid.NewString(), "user_id": uuid.NewString(), "driver_id": driver, "price": 1450,
		"start_point": map[string]float64{"latitude": 59.93, "longitude": 30.31},
		"end_point":   map[string]float64{"latitude": 59.94, "longitude": 30.32},
		"issued_at":   time.Now().UTC().Format(time.RFC3339), "future_field": "ignored",
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return &kgo.Record{
		Topic: "commands", Partition: 2, Offset: 42, Key: []byte(driver), Value: raw,
		Headers: []kgo.RecordHeader{{Key: "content-type", Value: []byte("application/json")}, {Key: "custom", Value: []byte("preserved")}},
	}
}

func newHandler(t *testing.T, service *Mockusecase, publisher *Mockpublisher) *tripcommands.Handler {
	t.Helper()
	handler, err := tripcommands.New(service, publisher, "dlq", time.Second, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

func TestValidAndDuplicate(t *testing.T) {
	for _, duplicate := range []bool{false, true} {
		ctrl := gomock.NewController(t)
		service := NewMockusecase(ctrl)
		publisher := NewMockpublisher(ctrl)
		record := validMessage(t)
		service.EXPECT().Execute(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, command domain.CreateCommand) (bool, error) {
			if command.ID == uuid.Nil || command.Input.DriverID.String() != string(record.Key) || command.Input.Price != 1450 {
				t.Fatalf("command=%+v", command)
			}
			return duplicate, nil
		})
		if err := newHandler(t, service, publisher).Handle(t.Context(), record); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDLQPreservesOriginalAndNextMessageIsProcessed(t *testing.T) {
	ctrl := gomock.NewController(t)
	service := NewMockusecase(ctrl)
	publisher := NewMockpublisher(ctrl)
	record := validMessage(t)
	record.Value = []byte("{broken")
	publisher.EXPECT().Publish(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, dlq *kgo.Record) error {
		if dlq.Topic != "dlq" || string(dlq.Key) != string(record.Key) || string(dlq.Value) != string(record.Value) {
			t.Fatal("original message changed")
		}
		headers := make(map[string]string)
		for _, header := range dlq.Headers {
			headers[header.Key] = string(header.Value)
		}
		for _, name := range []string{"dlq.reason", "dlq.error", "dlq.original_topic", "dlq.original_partition", "dlq.original_offset", "dlq.occurred_at"} {
			if headers[name] == "" {
				t.Fatalf("missing %s", name)
			}
		}
		if headers["dlq.original_topic"] != "commands" || headers["dlq.original_partition"] != "2" || headers["dlq.original_offset"] != "42" || headers["custom"] != "preserved" {
			t.Fatal(headers)
		}
		if _, err := time.Parse(time.RFC3339Nano, headers["dlq.occurred_at"]); err != nil {
			t.Fatal(err)
		}
		return nil
	})
	handler := newHandler(t, service, publisher)
	if err := handler.Handle(t.Context(), record); err != nil {
		t.Fatal(err)
	}
	service.EXPECT().Execute(gomock.Any(), gomock.Any()).Return(false, nil)
	if err := handler.Handle(t.Context(), validMessage(t)); err != nil {
		t.Fatal(err)
	}
}

func TestDLQOutageDoesNotRetryBusinessCommand(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctrl := gomock.NewController(t)
		service := NewMockusecase(ctrl)
		publisher := NewMockpublisher(ctrl)
		service.EXPECT().Execute(gomock.Any(), gomock.Any()).Return(false, domain.ErrDriverBusy).Times(1)
		gomock.InOrder(
			publisher.EXPECT().Publish(gomock.Any(), gomock.Any()).Return(errors.New("offline")),
			publisher.EXPECT().Publish(gomock.Any(), gomock.Any()).Return(nil),
		)
		if err := newHandler(t, service, publisher).Handle(t.Context(), validMessage(t)); err != nil {
			t.Fatal(err)
		}
	})
}

func TestMissingFieldsAndBadKeyGoToDLQ(t *testing.T) {
	for _, kind := range []string{"key", "missing", "content type", "negative price"} {
		t.Run(kind, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			service := NewMockusecase(ctrl)
			publisher := NewMockpublisher(ctrl)
			record := validMessage(t)
			switch kind {
			case "key":
				record.Key = []byte(uuid.NewString())
			case "missing":
				record.Value = []byte("{}")
			case "content type":
				record.Headers = nil
			case "negative price":
				var body map[string]any
				if err := json.Unmarshal(record.Value, &body); err != nil {
					t.Fatal(err)
				}
				body["price"] = -1
				var err error
				record.Value, err = json.Marshal(body)
				if err != nil {
					t.Fatal(err)
				}
			}
			publisher.EXPECT().Publish(gomock.Any(), gomock.Any()).Return(nil)
			if err := newHandler(t, service, publisher).Handle(t.Context(), record); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestFailedDLQDoesNotAcknowledge(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctrl := gomock.NewController(t)
		service := NewMockusecase(ctrl)
		publisher := NewMockpublisher(ctrl)
		record := validMessage(t)
		record.Value = []byte("broken")
		ctx, cancel := context.WithCancel(t.Context())
		publisher.EXPECT().Publish(gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, *kgo.Record) error { cancel(); return errors.New("offline") })
		if err := newHandler(t, service, publisher).Handle(ctx, record); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	})
}
