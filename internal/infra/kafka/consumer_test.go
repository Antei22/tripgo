package kafka

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/metric"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"

	"github.com/antei22/tripgo/internal/config"
)

const testCommandsTopic = "commands"

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }
func TestPartitionsRunIndependentlyAndCommitInOrder(t *testing.T) {
	ctrl := gomock.NewController(t)
	client := NewMockconsumerClient(ctrl)
	handler := NewMockrecordHandler(ctrl)
	c := &Consumer{client: client, handler: handler, config: config.MessagingConfig{Workers: 2, RequestTimeout: time.Second, DeliveryInterval: time.Second}, logger: slog.New(slog.NewJSONHandler(io.Discard, nil))}
	a0 := &kgo.Record{Topic: testCommandsTopic, Partition: 0, Offset: 0}
	a1 := &kgo.Record{Topic: testCommandsTopic, Partition: 0, Offset: 1}
	b0 := &kgo.Record{Topic: testCommandsTopic, Partition: 1, Offset: 0}
	started := make(chan struct{})
	release := make(chan struct{})
	var orderMu sync.Mutex
	var order []string
	first := handler.EXPECT().Handle(gomock.Any(), a0).DoAndReturn(func(context.Context, *kgo.Record) error {
		close(started)
		<-release
		orderMu.Lock()
		order = append(order, "a0")
		orderMu.Unlock()
		return nil
	})
	commitFirst := client.EXPECT().CommitRecords(gomock.Any(), a0).Return(nil).After(first)
	second := handler.EXPECT().Handle(gomock.Any(), a1).DoAndReturn(func(context.Context, *kgo.Record) error {
		orderMu.Lock()
		order = append(order, "a1")
		orderMu.Unlock()
		return nil
	}).After(commitFirst)
	client.EXPECT().CommitRecords(gomock.Any(), a1).Return(nil).After(second)
	other := handler.EXPECT().Handle(gomock.Any(), b0).DoAndReturn(func(context.Context, *kgo.Record) error { <-started; close(release); return nil })
	client.EXPECT().CommitRecords(gomock.Any(), b0).Return(nil).After(other)
	fetches := kgo.Fetches{{Topics: []kgo.FetchTopic{{Topic: testCommandsTopic, Partitions: []kgo.FetchPartition{{Partition: 0, Records: []*kgo.Record{a0, a1}}, {Partition: 1, Records: []*kgo.Record{b0}}}}}}}
	c.processBatch(t.Context(), t.Context(), fetches)
	if len(order) != 2 || order[0] != "a0" || order[1] != "a1" {
		t.Fatal(order)
	}
}

func TestFailedPartitionDoesNotDiscardOtherJobs(t *testing.T) {
	ctrl := gomock.NewController(t)
	client := NewMockconsumerClient(ctrl)
	handler := NewMockrecordHandler(ctrl)
	c := &Consumer{client: client, handler: handler, config: config.MessagingConfig{Workers: 1, RequestTimeout: time.Second}, logger: slog.New(slog.NewJSONHandler(io.Discard, nil))}
	failedRecord := &kgo.Record{Topic: testCommandsTopic, Partition: 0, Offset: 4, LeaderEpoch: 1}
	healthyRecord := &kgo.Record{Topic: testCommandsTopic, Partition: 1, Offset: 5}
	handler.EXPECT().Handle(gomock.Any(), failedRecord).Return(nil)
	client.EXPECT().CommitRecords(gomock.Any(), failedRecord).Return(kerr.IllegalGeneration)
	handled := handler.EXPECT().Handle(gomock.Any(), healthyRecord).Return(nil)
	client.EXPECT().CommitRecords(gomock.Any(), healthyRecord).Return(nil).After(handled)
	failed := c.processBatch(t.Context(), t.Context(), kgo.Fetches{{Topics: []kgo.FetchTopic{{Topic: testCommandsTopic, Partitions: []kgo.FetchPartition{
		{Partition: 0, Records: []*kgo.Record{failedRecord}}, {Partition: 1, Records: []*kgo.Record{healthyRecord}},
	}}}}})
	if len(failed[testCommandsTopic]) != 1 || failed[testCommandsTopic][0].Offset != 4 {
		t.Fatal(failed)
	}
}

func TestStopDrainsCurrentMessageBeforeClosing(t *testing.T) {
	ctrl := gomock.NewController(t)
	client := NewMockconsumerClient(ctrl)
	handler := NewMockrecordHandler(ctrl)
	registration, err := metricnoop.NewMeterProvider().Meter("test").RegisterCallback(func(context.Context, metric.Observer) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	c := &Consumer{
		client: client, handler: handler, registration: registration, done: make(chan struct{}),
		config: config.MessagingConfig{Workers: 1, BatchSize: 1, RequestTimeout: time.Second}, logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
	}
	record := &kgo.Record{Topic: testCommandsTopic, Offset: 1}
	client.EXPECT().PollRecords(gomock.Any(), 1).Return(kgo.Fetches{{Topics: []kgo.FetchTopic{{Topic: testCommandsTopic, Partitions: []kgo.FetchPartition{{Records: []*kgo.Record{record}}}}}}})
	started, release := make(chan struct{}), make(chan struct{})
	handled := handler.EXPECT().Handle(gomock.Any(), record).DoAndReturn(func(ctx context.Context, _ *kgo.Record) error {
		close(started)
		<-release
		if ctx.Err() != nil {
			t.Error("current command was cancelled during graceful shutdown")
		}
		return nil
	})
	committed := client.EXPECT().CommitRecords(gomock.Any(), record).Return(nil).After(handled)
	allowed := client.EXPECT().AllowRebalance().After(committed)
	client.EXPECT().CloseAllowingRebalance().After(allowed)
	c.Start(t.Context())
	<-started
	c.BeginStop()
	close(release)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := c.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestCommitFailureDoesNotRepeatBusinessHandler(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctrl := gomock.NewController(t)
		client := NewMockconsumerClient(ctrl)
		handler := NewMockrecordHandler(ctrl)
		c := &Consumer{client: client, handler: handler, config: config.MessagingConfig{Workers: 1, RequestTimeout: time.Second, DeliveryInterval: time.Second}, logger: slog.New(slog.NewJSONHandler(io.Discard, nil))}
		record := &kgo.Record{Topic: testCommandsTopic, Offset: 4}
		first := handler.EXPECT().Handle(gomock.Any(), record).Return(nil).Times(1)
		retry := client.EXPECT().CommitRecords(gomock.Any(), record).Return(errors.New("offline")).After(first)
		client.EXPECT().CommitRecords(gomock.Any(), record).Return(nil).After(retry)
		c.processBatch(t.Context(), t.Context(), kgo.Fetches{{Topics: []kgo.FetchTopic{{Topic: testCommandsTopic, Partitions: []kgo.FetchPartition{{Records: []*kgo.Record{record}}}}}}})
	})
}

func TestHandlerFailurePreventsCommit(t *testing.T) {
	ctrl := gomock.NewController(t)
	client := NewMockconsumerClient(ctrl)
	handler := NewMockrecordHandler(ctrl)
	c := &Consumer{client: client, handler: handler, config: config.MessagingConfig{Workers: 1}, logger: slog.Default()}
	record := &kgo.Record{Topic: testCommandsTopic}
	handler.EXPECT().Handle(gomock.Any(), record).Return(context.Canceled)
	c.processBatch(t.Context(), t.Context(), kgo.Fetches{{Topics: []kgo.FetchTopic{{Topic: testCommandsTopic, Partitions: []kgo.FetchPartition{{Records: []*kgo.Record{record}}}}}}})
}
