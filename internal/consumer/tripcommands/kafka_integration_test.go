//go:build integration

package tripcommands_test

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/antei22/tripgo/internal/config"
	"github.com/antei22/tripgo/internal/consumer/tripcommands"
	"github.com/antei22/tripgo/internal/database"
	"github.com/antei22/tripgo/internal/infra/kafka"
	"github.com/antei22/tripgo/internal/repository/processedcommands"
	repository "github.com/antei22/tripgo/internal/repository/trip"
	"github.com/antei22/tripgo/internal/usecase/trip/create"
	"github.com/antei22/tripgo/internal/usecase/trip/processcommand"
)

// Completion signals come from the real handler, with no polling or sleeps.
type observedHandler struct {
	handler *tripcommands.Handler
	done    chan error
}

func (h observedHandler) Handle(ctx context.Context, record *kgo.Record) error {
	err := h.handler.Handle(ctx, record)
	select {
	case h.done <- err:
	case <-ctx.Done():
	}
	return err
}

func TestRealKafkaCommandCreatesOneTripAndDLQDoesNotBlock(t *testing.T) {
	if os.Getenv("BROKER_BROKERS") == "" || os.Getenv("DATABASE_URL") == "" {
		t.Fatal("BROKER_BROKERS and DATABASE_URL are required")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	id := uuid.NewString()
	cfg := config.MessagingConfig{
		Brokers: strings.Split(os.Getenv("BROKER_BROKERS"), ","), CommandsTopic: "tripgo-test-" + id,
		DLQTopic: "tripgo-test-dlq-" + id, EventsTopic: "tripgo-test-events-" + id, Group: "tripgo-test-group-" + id,
		RequestTimeout: 5 * time.Second, DeliveryInterval: time.Millisecond * 50, Workers: 2, BatchSize: 10,
	}
	adminClient, err := kgo.NewClient(kgo.SeedBrokers(cfg.Brokers...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(adminClient.Close)
	admin := kadm.NewClient(adminClient)
	topics, err := admin.CreateTopics(ctx, 1, 1, nil, cfg.CommandsTopic, cfg.DLQTopic)
	if err != nil {
		t.Fatal(err)
	}
	if err := topics.Error(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		if _, err := admin.DeleteTopics(cleanupCtx, cfg.CommandsTopic, cfg.DLQTopic); err != nil {
			t.Error(err)
		}
		if _, err := admin.DeleteGroups(cleanupCtx, cfg.Group); err != nil {
			t.Error(err)
		}
	})
	pool, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	producer, err := kafka.NewProducer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(producer.Close)
	tx := database.NewManager(pool, 5*time.Second)
	service := processcommand.New(create.NewService(repository.NewRepository(pool, 5*time.Second), tx), processedcommands.New(pool, 5*time.Second), tx)
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	handler, err := tripcommands.New(service, producer, cfg.DLQTopic, cfg.DeliveryInterval, logger)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 8)
	consumer, err := kafka.NewConsumer(cfg, observedHandler{handler: handler, done: done}, logger)
	if err != nil {
		t.Fatal(err)
	}
	consumer.Start(ctx)
	t.Cleanup(func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer stopCancel()
		if err := consumer.Stop(stopCtx); err != nil {
			t.Error(err)
		}
	})
	record := validMessage(t)
	record.Topic = cfg.CommandsTopic
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), "DELETE FROM trips WHERE driver_id=$1", string(record.Key)); err != nil {
			t.Error(err)
		}
	})
	publish := func(message *kgo.Record) {
		t.Helper()
		if err := producer.Publish(ctx, message); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	publish(record)
	publish(record)
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM trips WHERE driver_id=$1", string(record.Key)).Scan(&count); err != nil || count != 1 {
		t.Fatalf("trip count=%d err=%v", count, err)
	}
	broken := *record
	broken.Value = []byte("{invalid")
	publish(&broken)
	next := validMessage(t)
	next.Topic = cfg.CommandsTopic
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), "DELETE FROM trips WHERE driver_id=$1", string(next.Key)); err != nil {
			t.Error(err)
		}
	})
	publish(next)
	dlqReader, err := kgo.NewClient(kgo.SeedBrokers(cfg.Brokers...), kgo.ConsumeTopics(cfg.DLQTopic))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dlqReader.Close)
	messages := dlqReader.PollRecords(ctx, 1)
	if messages.NumRecords() != 1 {
		t.Fatalf("DLQ messages=%d errors=%v", messages.NumRecords(), messages.Errors())
	}
	if string(messages.Records()[0].Value) != string(broken.Value) {
		t.Fatal("DLQ payload changed")
	}
}
