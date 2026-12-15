package positions

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"

	domain "github.com/antei22/tripgo/internal/domain/trip"
)

type Config struct {
	CheckInterval  time.Duration
	StaleAfter     time.Duration
	Workers        int
	QueueSize      int
	RequestTimeout time.Duration
}

type task struct {
	trip   domain.StaleTrip
	origin trace.SpanContext
}

type Pool struct {
	cfg        Config
	repository tripRepository
	gateway    pushGateway
	clock      clock
	logger     *slog.Logger
	tasks      chan *task
	// scanMu orders a completed scan against post-commit cancellation. A stale
	// SELECT snapshot cannot enqueue a trip after its cancellation has returned.
	scanMu        sync.Mutex
	mu            sync.Mutex
	pending       map[uuid.UUID]*task
	accepting     bool
	active        atomic.Int64
	metrics       *metrics
	cancelScan    context.CancelFunc
	cancelWorkers context.CancelFunc
	done          chan struct{}
	start         sync.Once
}

func New(cfg Config, repo tripRepository, gateway pushGateway, clock clock, logger *slog.Logger) (*Pool, error) {
	if cfg.CheckInterval <= 0 || cfg.StaleAfter <= 0 || cfg.Workers <= 0 || cfg.QueueSize <= 0 || cfg.RequestTimeout <= 0 {
		return nil, errors.New("position intervals, timeouts, workers and queue size must be positive")
	}
	p := &Pool{
		cfg:        cfg,
		repository: repo,
		gateway:    gateway,
		clock:      clock,
		logger:     logger,
		tasks:      make(chan *task, cfg.QueueSize),
		pending:    make(map[uuid.UUID]*task),
		done:       make(chan struct{}),
	}
	var err error
	p.metrics, err = newMetrics(p)
	if err != nil {
		return nil, err
	}
	return p, nil
}

// Start is called once by the composition root before serving HTTP.
func (p *Pool) Start(ctx context.Context) {
	p.start.Do(func() {
		scanCtx, cancelScan := context.WithCancel(ctx)
		workerCtx, cancelWorkers := context.WithCancel(ctx)
		p.cancelScan, p.cancelWorkers = cancelScan, cancelWorkers
		p.mu.Lock()
		p.accepting = true
		p.mu.Unlock()
		var workers sync.WaitGroup
		for i := 0; i < p.cfg.Workers; i++ {
			workers.Add(1)
			go func() {
				defer workers.Done()
				for job := range p.tasks {
					p.process(workerCtx, job)
				}
			}()
		}
		go func() {
			p.logger.InfoContext(scanCtx, "position scanner and workers started", "workers", p.cfg.Workers)
			p.scanLoop(scanCtx)
			p.mu.Lock()
			p.accepting = false
			close(p.tasks)
			p.mu.Unlock()
			workers.Wait()
			cancelWorkers()
			if err := p.metrics.registration.Unregister(); err != nil {
				p.logger.ErrorContext(ctx, "unregister position metrics", "error", err)
			}
			p.logger.InfoContext(ctx, "position scanner and workers stopped")
			close(p.done)
		}()
	})
}

// Stop first stops the producer and then drains the queue within the caller's
// shared shutdown budget. Only expiration interrupts in-flight HTTP requests.
func (p *Pool) Stop(ctx context.Context) error {
	p.cancelScan()
	select {
	case <-p.done:
		return nil
	case <-ctx.Done():
		p.cancelWorkers()
		<-p.done
		return fmt.Errorf("drain position workers: %w", ctx.Err())
	}
}

func (p *Pool) Cancel(id uuid.UUID) {
	p.scanMu.Lock()
	defer p.scanMu.Unlock()
	p.mu.Lock()
	delete(p.pending, id)
	p.mu.Unlock()
}

func (p *Pool) scanLoop(ctx context.Context) {
	ticker := p.clock.NewTicker(p.cfg.CheckInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C():
			if ctx.Err() != nil {
				return
			}
			p.scan(ctx)
		}
	}
}

func (p *Pool) scan(ctx context.Context) {
	p.scanMu.Lock()
	defer p.scanMu.Unlock()
	ctx, span := otel.Tracer("trip-service/positions").Start(ctx, "positions.scan")
	defer span.End()
	trips, err := p.repository.StaleTrips(ctx, p.clock.Now(), p.cfg.StaleAfter)
	if err != nil {
		if ctx.Err() == nil {
			p.logger.WarnContext(ctx, "scan stale trips failed", "error", err)
		}
		return
	}
	for _, tr := range trips {
		if ctx.Err() != nil {
			return
		}
		p.enqueue(ctx, &task{trip: tr, origin: span.SpanContext()})
	}
}

func (p *Pool) enqueue(ctx context.Context, job *task) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.accepting {
		return
	}
	result := "duplicate"
	if _, exists := p.pending[job.trip.ID]; !exists {
		// The worker also takes mu, so publishing and registry insertion are atomic.
		select {
		case p.tasks <- job:
			p.pending[job.trip.ID] = job
			result = "queued"
		default:
			result = "dropped"
			p.logger.WarnContext(ctx, "position queue full", "trip_id", job.trip.ID)
		}
	}
	p.metrics.check(ctx, result)
}

func (p *Pool) process(parent context.Context, job *task) {
	// NewRoot prevents an accidental parent relationship with the finished scan.
	ctx, span := otel.Tracer("trip-service/positions").Start(parent, "positions.process",
		trace.WithNewRoot(), trace.WithLinks(trace.Link{SpanContext: job.origin}))
	defer span.End()
	p.mu.Lock()
	current := p.pending[job.trip.ID] == job
	p.mu.Unlock()
	if !current {
		p.metrics.request(ctx, "cancelled")
		return
	}
	p.active.Add(1)
	started := p.clock.Now()
	result := "error"
	defer func() {
		p.active.Add(-1)
		p.mu.Lock()
		// A cancelled/replaced task must never remove a later task for this trip.
		if p.pending[job.trip.ID] == job {
			delete(p.pending, job.trip.ID)
		}
		p.mu.Unlock()
		p.metrics.request(ctx, result)
		p.metrics.duration.Record(ctx, p.clock.Now().Sub(started).Seconds(), resultOption(result))
	}()
	requestCtx, cancel := context.WithTimeout(ctx, p.cfg.RequestTimeout)
	defer cancel()
	if err := p.gateway.RequestPosition(requestCtx, job.trip.DriverID, job.trip.ID); err != nil {
		span.RecordError(err)
		p.logger.WarnContext(ctx, "request position failed", "trip_id", job.trip.ID, "error", err)
		return
	}
	result = "success"
}
