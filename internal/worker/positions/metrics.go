package positions

import (
	"context"
	"errors"
	"fmt"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type metrics struct {
	checks       metric.Int64Counter
	requests     metric.Int64Counter
	duration     metric.Float64Histogram
	registration metric.Registration
}

func resultOption(result string) metric.MeasurementOption {
	return metric.WithAttributes(attribute.String("result", result))
}

func (m *metrics) check(ctx context.Context, result string) {
	m.checks.Add(ctx, 1, resultOption(result))
}

func (m *metrics) request(ctx context.Context, result string) {
	m.requests.Add(ctx, 1, resultOption(result))
}

func newMetrics(p *Pool) (*metrics, error) {
	meter := otel.Meter("trip-service/positions")
	checks, e1 := meter.Int64Counter("tripgo.stale_checks")
	requests, e2 := meter.Int64Counter("tripgo.position_requests")
	duration, e3 := meter.Float64Histogram("tripgo.position_requests.duration", metric.WithUnit("s"))
	queue, e4 := meter.Int64ObservableGauge("tripgo.position_requests.queue.size")
	active, e5 := meter.Int64ObservableGauge("tripgo.position_requests.workers.active")
	if err := errors.Join(e1, e2, e3, e4, e5); err != nil {
		return nil, fmt.Errorf("create position metrics: %w", err)
	}
	registration, err := meter.RegisterCallback(func(_ context.Context, observer metric.Observer) error {
		observer.ObserveInt64(queue, int64(len(p.tasks)))
		observer.ObserveInt64(active, p.active.Load())
		return nil
	}, queue, active)
	if err != nil {
		return nil, fmt.Errorf("register position gauges: %w", err)
	}
	return &metrics{checks: checks, requests: requests, duration: duration, registration: registration}, nil
}
