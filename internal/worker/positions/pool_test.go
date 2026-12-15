package positions_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"

	domain "github.com/antei22/tripgo/internal/domain/trip"
	"github.com/antei22/tripgo/internal/worker/positions"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

type harness struct {
	pool    *positions.Pool
	repo    *MocktripRepository
	gateway *MockpushGateway
	ticks   chan time.Time
	ready   chan struct{}
	reader  *sdkmetric.ManualReader
}

func newHarness(t *testing.T, workers, queue int) *harness {
	t.Helper()
	ctrl := gomock.NewController(t)
	h := &harness{repo: NewMocktripRepository(ctrl), gateway: NewMockpushGateway(ctrl), ticks: make(chan time.Time), ready: make(chan struct{}, 32)}
	clock := NewMockclock(ctrl)
	ticker := NewMockTicker(ctrl)
	clock.EXPECT().Now().Return(time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)).AnyTimes()
	clock.EXPECT().NewTicker(time.Second).Return(ticker)
	ticker.EXPECT().C().DoAndReturn(func() <-chan time.Time {
		select {
		case h.ready <- struct{}{}:
		default:
		}
		return h.ticks
	}).AnyTimes()
	ticker.EXPECT().Stop()
	h.reader = sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(h.reader))
	otel.SetMeterProvider(provider)
	t.Cleanup(func() {
		otel.SetMeterProvider(noop.NewMeterProvider())
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	var err error
	h.pool, err = positions.New(positions.Config{CheckInterval: time.Second, StaleAfter: time.Minute, Workers: workers, QueueSize: queue, RequestTimeout: time.Second},
		h.repo, h.gateway, clock, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	h.pool.Start(t.Context())
	t.Cleanup(func() { stop(t, h.pool) })
	receive(t, h.ready)
	return h
}

func receive[T any](t *testing.T, channel <-chan T) T {
	t.Helper()
	select {
	case value := <-channel:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for concurrent operation")
	}
	var zero T
	return zero
}

func stop(t *testing.T, pool *positions.Pool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := pool.Stop(ctx); err != nil {
		t.Error(err)
	}
}

func stale() domain.StaleTrip { return domain.StaleTrip{ID: uuid.New(), DriverID: uuid.New()} }

func (h *harness) tick(t *testing.T, trips ...domain.StaleTrip) {
	t.Helper()
	h.repo.EXPECT().StaleTrips(gomock.Any(), gomock.Any(), time.Minute).Return(trips, nil)
	select {
	case h.ticks <- time.Now():
	case <-time.After(5 * time.Second):
		t.Fatal("scanner did not receive tick")
	}
	// C is evaluated again only after the previous synchronous scan has ended.
	receive(t, h.ready)
}

func (h *harness) count(t *testing.T, name, result string) int64 {
	t.Helper()
	var data metricdata.ResourceMetrics
	if err := h.reader.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != name {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("unexpected metric type: %T", m.Data)
			}
			for _, point := range sum.DataPoints {
				for _, a := range point.Attributes.ToSlice() {
					if string(a.Key) == "result" && a.Value.AsString() == result {
						return point.Value
					}
				}
			}
		}
	}
	return 0
}

func TestDuplicateAndOverflowDoNotBlockScanner(t *testing.T) {
	h := newHarness(t, 1, 1)
	first, second, third := stale(), stale(), stale()
	entered, release := make(chan struct{}), make(chan struct{})
	h.gateway.EXPECT().RequestPosition(gomock.Any(), first.DriverID, first.ID).DoAndReturn(func(ctx context.Context, _, _ uuid.UUID) error {
		close(entered)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	h.gateway.EXPECT().RequestPosition(gomock.Any(), second.DriverID, second.ID).Return(nil)
	h.tick(t, first)
	receive(t, entered)
	h.tick(t, first, second, third)
	for result, want := range map[string]int64{"queued": 2, "duplicate": 1, "dropped": 1} {
		if got := h.count(t, "tripgo.stale_checks", result); got != want {
			t.Errorf("%s=%d, want %d", result, got, want)
		}
	}
	close(release)
	stop(t, h.pool)
	if got := h.count(t, "tripgo.position_requests", "success"); got != 2 {
		t.Errorf("success=%d", got)
	}
}

func TestCancelQueuedTaskDoesNotSendPush(t *testing.T) {
	h := newHarness(t, 1, 1)
	first, cancelled := stale(), stale()
	entered, release := make(chan struct{}), make(chan struct{})
	h.gateway.EXPECT().RequestPosition(gomock.Any(), first.DriverID, first.ID).DoAndReturn(func(ctx context.Context, _, _ uuid.UUID) error {
		close(entered)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	h.tick(t, first)
	receive(t, entered)
	h.tick(t, cancelled)
	h.pool.Cancel(cancelled.ID)
	close(release)
	stop(t, h.pool)
	if h.count(t, "tripgo.position_requests", "cancelled") != 1 {
		t.Fatal("cancelled task was not counted")
	}
}

func TestWorkersSurviveErrors(t *testing.T) {
	h := newHarness(t, 1, 8)
	var calls atomic.Int64
	h.gateway.EXPECT().RequestPosition(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, uuid.UUID, uuid.UUID) error {
		if calls.Add(1) == 1 {
			return errors.New("unavailable")
		}
		return nil
	}).Times(2)
	h.tick(t, stale(), stale())
	stop(t, h.pool)
	if calls.Load() != 2 || h.count(t, "tripgo.position_requests", "error") != 1 || h.count(t, "tripgo.position_requests", "success") != 1 {
		t.Fatal("worker did not continue after a failed task")
	}
}

func TestFixedConcurrency(t *testing.T) {
	const workers, total = 4, 20
	h := newHarness(t, workers, total)
	entered, release := make(chan struct{}, total), make(chan struct{})
	completed := make(chan struct{}, total)
	var active, maximum atomic.Int64
	h.gateway.EXPECT().RequestPosition(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, _, _ uuid.UUID) error {
		n := active.Add(1)
		for old := maximum.Load(); n > old && !maximum.CompareAndSwap(old, n); old = maximum.Load() {
		}
		defer active.Add(-1)
		entered <- struct{}{}
		select {
		case <-release:
			completed <- struct{}{}
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}).Times(total)
	trips := make([]domain.StaleTrip, total)
	for i := range trips {
		trips[i] = stale()
	}
	h.tick(t, trips...)
	for i := 0; i < workers; i++ {
		receive(t, entered)
	}
	if maximum.Load() != workers {
		t.Fatalf("concurrency=%d", maximum.Load())
	}
	close(release)
	for i := 0; i < total; i++ {
		receive(t, completed)
	}
	stop(t, h.pool)
	if maximum.Load() > workers {
		t.Fatalf("max concurrency=%d", maximum.Load())
	}
}

func TestCancelledParentStopsScannerAndWorkers(t *testing.T) {
	ctrl := gomock.NewController(t)
	repo, gateway, clock, ticker := NewMocktripRepository(ctrl), NewMockpushGateway(ctrl), NewMockclock(ctrl), NewMockTicker(ctrl)
	clock.EXPECT().NewTicker(time.Second).Return(ticker)
	ticker.EXPECT().C().Return((<-chan time.Time)(make(chan time.Time))).AnyTimes()
	ticker.EXPECT().Stop()
	pool, err := positions.New(positions.Config{CheckInterval: time.Second, StaleAfter: time.Minute, Workers: 2, QueueSize: 4, RequestTimeout: time.Second}, repo, gateway, clock, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	pool.Start(ctx)
	cancel()
	stop(t, pool)
}
