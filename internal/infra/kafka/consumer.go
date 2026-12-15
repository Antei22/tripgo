package kafka

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"

	"github.com/antei22/tripgo/internal/config"
)

//go:generate go tool mockgen -source=consumer.go -destination=consumer_mocks_test.go -package=kafka
type recordHandler interface {
	Handle(context.Context, *kgo.Record) error
}
type consumerClient interface {
	PollRecords(context.Context, int) kgo.Fetches
	CommitRecords(context.Context, ...*kgo.Record) error
	AllowRebalance()
	SetOffsets(map[string]map[int32]kgo.EpochOffset)
	ForceRebalance()
	CloseAllowingRebalance()
}

type Consumer struct {
	client       consumerClient
	handler      recordHandler
	config       config.MessagingConfig
	logger       *slog.Logger
	registration metric.Registration
	cancelFetch  context.CancelFunc
	cancelWork   context.CancelFunc
	done         chan struct{}
}

func NewConsumer(cfg config.MessagingConfig, handler recordHandler, logger *slog.Logger) (*Consumer, error) {
	client, err := kgo.NewClient(kgo.SeedBrokers(cfg.Brokers...), kgo.ConsumerGroup(cfg.Group), kgo.ConsumeTopics(cfg.CommandsTopic),
		kgo.DisableAutoCommit(), kgo.BlockRebalanceOnPoll(), kgo.DialTimeout(cfg.RequestTimeout),
		kgo.RequestTimeoutOverhead(cfg.RequestTimeout), kgo.FetchMaxWait(cfg.RequestTimeout))
	if err != nil {
		return nil, fmt.Errorf("create Kafka consumer: %w", err)
	}
	c := &Consumer{client: client, handler: handler, config: cfg, logger: logger, done: make(chan struct{})}
	if err := c.registerLag(client); err != nil {
		client.CloseAllowingRebalance()
		return nil, err
	}
	return c, nil
}

func (c *Consumer) Start(ctx context.Context) {
	workCtx, cancelWork := context.WithCancel(ctx)
	fetchCtx, cancelFetch := context.WithCancel(ctx)
	c.cancelWork, c.cancelFetch = cancelWork, cancelFetch
	go func() { defer close(c.done); c.run(fetchCtx, workCtx) }()
}

func (c *Consumer) run(fetchCtx, workCtx context.Context) {
	c.logger.InfoContext(workCtx, "Kafka consumer started")
	defer c.logger.InfoContext(workCtx, "Kafka consumer stopped")
	defer c.client.CloseAllowingRebalance()
	for fetchCtx.Err() == nil {
		fetches := c.client.PollRecords(fetchCtx, c.config.BatchSize)
		if fetchCtx.Err() != nil {
			return
		}
		for _, failure := range fetches.Errors() {
			c.logger.WarnContext(workCtx, "Kafka fetch failed; waiting for broker recovery", "error", failure.Err)
		}
		failed := c.processBatch(fetchCtx, workCtx, fetches)
		if len(failed) > 0 {
			c.client.SetOffsets(failed)
		}
		c.client.AllowRebalance()
		if len(failed) > 0 {
			c.client.ForceRebalance()
			if !wait(fetchCtx, c.config.DeliveryInterval) {
				return
			}
		}
		if len(fetches.Errors()) > 0 && !wait(fetchCtx, c.config.DeliveryInterval) {
			return
		}
	}
}

func (c *Consumer) processBatch(fetchCtx, workCtx context.Context, fetches kgo.Fetches) map[string]map[int32]kgo.EpochOffset {
	failed := make(map[string]map[int32]kgo.EpochOffset)
	var failedMu sync.Mutex
	rememberFailure := func(record *kgo.Record, err error) {
		failedMu.Lock()
		defer failedMu.Unlock()
		if failed[record.Topic] == nil {
			failed[record.Topic] = make(map[int32]kgo.EpochOffset)
		}
		failed[record.Topic][record.Partition] = kgo.EpochOffset{Epoch: record.LeaderEpoch, Offset: record.Offset}
		if workCtx.Err() == nil {
			c.logger.WarnContext(workCtx, "partition requires redelivery after rebalance", "error", err)
		}
	}
	// One job is an entire partition; no two workers process it concurrently.
	var jobsList [][]*kgo.Record
	fetches.EachPartition(func(partition kgo.FetchTopicPartition) {
		if len(partition.Records) > 0 {
			jobsList = append(jobsList, partition.Records)
		}
	})
	jobs := make(chan []*kgo.Record, len(jobsList))
	for _, records := range jobsList {
		jobs <- records
	}
	close(jobs)
	var workers sync.WaitGroup
	for range min(c.config.Workers, len(jobsList)) {
		workers.Go(func() {
			for records := range jobs {
				if record, err := c.processPartition(fetchCtx, workCtx, records); record != nil {
					rememberFailure(record, err)
				}
			}
		})
	}
	workers.Wait()
	return failed
}

func (c *Consumer) processPartition(fetchCtx, workCtx context.Context, records []*kgo.Record) (*kgo.Record, error) {
	for _, record := range records {
		if fetchCtx.Err() != nil || workCtx.Err() != nil {
			return nil, workCtx.Err()
		}
		if err := c.handler.Handle(workCtx, record); err != nil {
			return record, err
		}
		// No later offset in this partition can pass an uncommitted one.
		if err := c.commit(workCtx, record); err != nil {
			return record, err
		}
	}
	return nil, nil
}

func (c *Consumer) commit(ctx context.Context, record *kgo.Record) error {
	warned := false
	for {
		callCtx, cancel := context.WithTimeout(ctx, c.config.RequestTimeout)
		err := c.client.CommitRecords(callCtx, record)
		cancel()
		if err == nil {
			return nil
		}
		if errors.Is(err, kerr.IllegalGeneration) || errors.Is(err, kerr.UnknownMemberID) || errors.Is(err, kerr.RebalanceInProgress) || errors.Is(err, kerr.FencedInstanceID) {
			return err
		}
		if !warned {
			c.logger.WarnContext(ctx, "offset commit failed; retaining processed result", "error", err)
			warned = true
		}
		if !wait(ctx, c.config.DeliveryInterval) {
			return ctx.Err()
		}
	}
}

func (c *Consumer) BeginStop() { c.cancelFetch() }

// Close releases a consumer when application construction fails before Start.
func (c *Consumer) Close() error {
	c.client.CloseAllowingRebalance()
	return c.registration.Unregister()
}

func (c *Consumer) Stop(ctx context.Context) error {
	c.BeginStop()
	select {
	case <-c.done:
		c.cancelWork()
		return c.registration.Unregister()
	case <-ctx.Done():
		c.cancelWork()
		<-c.done
		return errors.Join(ctx.Err(), c.registration.Unregister())
	}
}

func (c *Consumer) registerLag(client *kgo.Client) error {
	gauge, err := otel.Meter(instrumentationName).Int64ObservableGauge("tripgo.consumer.lag")
	if err != nil {
		return err
	}
	admin := kadm.NewClient(client)
	c.registration, err = otel.Meter(instrumentationName).RegisterCallback(func(ctx context.Context, observer metric.Observer) error {
		ctx, cancel := context.WithTimeout(ctx, c.config.RequestTimeout)
		defer cancel()
		groups, err := admin.Lag(ctx, c.config.Group)
		if err != nil {
			return err
		}
		group, ok := groups[c.config.Group]
		if !ok {
			return fmt.Errorf("consumer group not found")
		}
		if err := group.Error(); err != nil {
			return err
		}
		observer.ObserveInt64(gauge, group.Lag.Total())
		return nil
	}, gauge)
	return err
}

func wait(ctx context.Context, interval time.Duration) bool {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
