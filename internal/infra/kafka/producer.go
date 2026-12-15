package kafka

import (
	"context"
	"fmt"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	otelcodes "go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/antei22/tripgo/internal/config"
)

const instrumentationName = "trip-service/kafka"

type Producer struct {
	client   *kgo.Client
	timeout  time.Duration
	duration metric.Float64Histogram
}

func NewProducer(cfg config.MessagingConfig) (*Producer, error) {
	client, err := kgo.NewClient(kgo.SeedBrokers(cfg.Brokers...), kgo.DialTimeout(cfg.RequestTimeout),
		kgo.RequestTimeoutOverhead(cfg.RequestTimeout), kgo.ProduceRequestTimeout(cfg.RequestTimeout),
		kgo.RecordDeliveryTimeout(cfg.RequestTimeout))
	if err != nil {
		return nil, fmt.Errorf("create Kafka producer: %w", err)
	}
	duration, err := otel.Meter(instrumentationName).Float64Histogram("messaging.publish.duration", metric.WithUnit("s"))
	if err != nil {
		client.Close()
		return nil, err
	}
	return &Producer{client: client, timeout: cfg.RequestTimeout, duration: duration}, nil
}

func (p *Producer) Publish(ctx context.Context, record *kgo.Record) error {
	started := time.Now()
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	ctx, span := otel.Tracer(instrumentationName).Start(ctx, "publish", trace.WithSpanKind(trace.SpanKindProducer),
		trace.WithAttributes(attribute.String("messaging.destination.name", record.Topic)))
	defer span.End()
	// Each attempt gets its own record: franz-go owns records passed to Produce.
	out := *record
	out.Headers = append([]kgo.RecordHeader(nil), record.Headers...)
	carrier := propagation.MapCarrier{}
	otel.GetTextMapPropagator().Inject(ctx, carrier)
	for key, value := range carrier {
		out.Headers = append(out.Headers, kgo.RecordHeader{Key: key, Value: []byte(value)})
	}
	err := p.client.ProduceSync(ctx, &out).FirstErr()
	p.duration.Record(ctx, time.Since(started).Seconds(), metric.WithAttributes(attribute.String("messaging.destination.name", record.Topic)))
	if err != nil {
		span.RecordError(err)
		span.SetStatus(otelcodes.Error, "publish failed")
		return fmt.Errorf("publish to %s: %w", record.Topic, err)
	}
	return nil
}

func (p *Producer) Close() { p.client.Close() }
