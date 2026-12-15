package tripcommands

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	otelcodes "go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

type Handler struct {
	service   usecase
	publisher publisher
	topic     string
	interval  time.Duration
	logger    *slog.Logger
	consumed  metric.Int64Counter
}

func New(service usecase, publisher publisher, topic string, interval time.Duration, logger *slog.Logger) (*Handler, error) {
	consumed, err := otel.Meter("trip-service/kafka").Int64Counter("tripgo.commands.consumed")
	if err != nil {
		return nil, fmt.Errorf("create command counter: %w", err)
	}
	return &Handler{service: service, publisher: publisher, topic: topic, interval: interval, logger: logger, consumed: consumed}, nil
}

// Handle returns nil only after business processing or a confirmed DLQ write.
// A failed business command is never executed again here.
func (h *Handler) Handle(ctx context.Context, record *kgo.Record) error {
	carrier := propagation.MapCarrier{}
	for _, header := range record.Headers {
		carrier[header.Key] = string(header.Value)
	}
	ctx = otel.GetTextMapPropagator().Extract(ctx, carrier)
	ctx, span := otel.Tracer("trip-service/kafka").Start(ctx, "consume", trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithAttributes(attribute.String("messaging.destination.name", record.Topic)))
	defer span.End()
	command, err := decode(record)
	reason := "invalid_command"
	result := "ok"
	if err == nil {
		var duplicate bool
		duplicate, err = h.service.Execute(ctx, command)
		reason = "processing_failed"
		if duplicate {
			result = "duplicate"
		}
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(otelcodes.Error, "command rejected")
		dlq := deadLetter(record, h.topic, reason, err)
		if deliveryErr := h.deliverDLQ(ctx, dlq); deliveryErr != nil {
			return deliveryErr
		}
		h.logger.ErrorContext(ctx, "command sent to DLQ", "reason", reason, "error", err,
			"topic", record.Topic, "partition", record.Partition, "offset", record.Offset)
		result = "dlq"
	} else if result == "ok" {
		h.logger.InfoContext(ctx, "trip created from command", "command_id", command.ID)
	}
	h.consumed.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
	return nil
}

func (h *Handler) deliverDLQ(ctx context.Context, record *kgo.Record) error {
	warned := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := h.publisher.Publish(ctx, record); err == nil {
			return nil
		} else if !warned {
			h.logger.WarnContext(ctx, "DLQ unavailable; retaining command without committing offset", "error", err)
			warned = true
		}
		timer := time.NewTimer(h.interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func deadLetter(record *kgo.Record, topic, reason string, cause error) *kgo.Record {
	// Preserve bytes, key, timestamp and existing headers. Partition selection is new.
	out := &kgo.Record{
		Topic: topic, Key: record.Key, Value: record.Value, Timestamp: record.Timestamp,
		Headers: append([]kgo.RecordHeader(nil), record.Headers...),
	}
	detail := cause.Error()
	out.Headers = append(out.Headers, []kgo.RecordHeader{
		{Key: "dlq.reason", Value: []byte(reason)},
		{Key: "dlq.error", Value: []byte(detail)},
		{Key: "dlq.original_topic", Value: []byte(record.Topic)},
		{Key: "dlq.original_partition", Value: []byte(strconv.FormatInt(int64(record.Partition), 10))},
		{Key: "dlq.original_offset", Value: []byte(strconv.FormatInt(record.Offset, 10))},
		{Key: "dlq.occurred_at", Value: []byte(time.Now().UTC().Format(time.RFC3339Nano))},
	}...)
	return out
}
