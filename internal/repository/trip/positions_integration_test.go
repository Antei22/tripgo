//go:build integration

package trip_test

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/antei22/tripgo/internal/database"
	domain "github.com/antei22/tripgo/internal/domain/trip"
	repository "github.com/antei22/tripgo/internal/repository/trip"
	"github.com/antei22/tripgo/internal/usecase/trip/createposition"
	"github.com/antei22/tripgo/internal/usecase/trip/finish"
	"github.com/antei22/tripgo/internal/usecase/trip/listpositions"
)

// Integration-only cancellation sink: no background component is involved here.
type cancelledTrips struct {
	mu  sync.Mutex
	ids []uuid.UUID
}

func (p *cancelledTrips) Cancel(id uuid.UUID) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ids = append(p.ids, id)
}

func positionDB(t *testing.T) (*pgxpool.Pool, *repository.Repository, *database.Manager) {
	t.Helper()
	if os.Getenv("DATABASE_URL") == "" {
		t.Fatal("DATABASE_URL is required")
	}
	pool, err := pgxpool.New(t.Context(), os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool, repository.NewRepository(pool, 5*time.Second), database.NewManager(pool, 5*time.Second)
}

func seedTrip(t *testing.T, pool *pgxpool.Pool, repo *repository.Repository, now time.Time) domain.Trip {
	t.Helper()
	tr := domain.Trip{ID: uuid.New(), UserID: uuid.New(), DriverID: uuid.New(), Status: domain.StatusActive, StartedAt: now}
	if err := repo.Create(t.Context(), tr); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), "DELETE FROM trips WHERE id=$1", tr.ID); err != nil {
			t.Error(err)
		}
	})
	return tr
}

func TestPositionsAreAtomicAndChronological(t *testing.T) {
	pool, repo, tx := positionDB(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	tr := seedTrip(t, pool, repo, now.Add(-time.Hour))
	pending := &cancelledTrips{}
	service, err := createposition.NewService(repo, tx, pending, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range []time.Time{now, now.Add(-time.Minute), now} {
		if _, err := service.Create(t.Context(), domain.PositionInput{TripID: tr.ID, RecordedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := repo.Get(t.Context(), tr.ID)
	if err != nil || got.LastPositionAt == nil || !got.LastPositionAt.Equal(now) {
		t.Fatalf("trip=%+v error=%v", got, err)
	}
	route, err := listpositions.NewService(repo).List(t.Context(), tr.ID)
	if err != nil || len(route) != 3 {
		t.Fatalf("route=%+v error=%v", route, err)
	}
	if !route[0].RecordedAt.Before(route[1].RecordedAt) || route[1].ID >= route[2].ID {
		t.Fatal("route is not ordered by recorded_at,id")
	}
	rollback := errors.New("rollback")
	err = tx.Do(t.Context(), func(ctx context.Context) error {
		in := domain.PositionInput{TripID: tr.ID, RecordedAt: now.Add(time.Second)}
		if _, err := repo.AddPosition(ctx, in); err != nil {
			return err
		}
		if err := repo.UpdateLastPosition(ctx, tr.ID, in.RecordedAt); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	route, err = repo.Positions(t.Context(), tr.ID)
	if err != nil || len(route) != 3 {
		t.Fatalf("rollback route=%+v error=%v", route, err)
	}
	got, err = repo.Get(t.Context(), tr.ID)
	if err != nil || !got.LastPositionAt.Equal(now) {
		t.Fatalf("rollback time=%v error=%v", got.LastPositionAt, err)
	}
	if _, err := finish.NewService(repo, tx).Finish(t.Context(), tr.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Create(t.Context(), domain.PositionInput{TripID: tr.ID, RecordedAt: now}); !errors.Is(err, domain.ErrTripCompleted) {
		t.Fatalf("completed: %v", err)
	}
	if len(pending.ids) != 3 {
		t.Fatalf("cancellations=%d", len(pending.ids))
	}
}

func TestStaleTripsSelection(t *testing.T) {
	pool, repo, _ := positionDB(t)
	// Isolate the assertion from any pre-existing trips in the developer database.
	now := time.Now().UTC().Truncate(time.Microsecond)
	oldest := seedTrip(t, pool, repo, now.Add(-4*time.Minute))
	stalePosition := seedTrip(t, pool, repo, now.Add(-3*time.Minute))
	fresh := seedTrip(t, pool, repo, now.Add(-time.Hour))
	boundary := seedTrip(t, pool, repo, now.Add(-time.Minute))
	startedRecently := seedTrip(t, pool, repo, now)
	completed := seedTrip(t, pool, repo, now.Add(-time.Hour))
	if err := repo.UpdateLastPosition(t.Context(), stalePosition.ID, now.Add(-2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateLastPosition(t.Context(), fresh.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), "UPDATE trips SET status='completed',finished_at=$2 WHERE id=$1", completed.ID, now); err != nil {
		t.Fatal(err)
	}
	result, err := repo.StaleTrips(t.Context(), now, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	indices := make(map[uuid.UUID]int)
	for i, tr := range result {
		indices[tr.ID] = i
	}
	a, aok := indices[oldest.ID]
	b, bok := indices[stalePosition.ID]
	if !aok || !bok || a >= b {
		t.Fatalf("stale ordering: %+v", result)
	}
	for _, tr := range []domain.Trip{fresh, boundary, startedRecently, completed} {
		if _, ok := indices[tr.ID]; ok {
			t.Fatalf("unexpected stale trip: %v", tr.ID)
		}
	}
}

func TestConcurrentPositionsKeepNewestTime(t *testing.T) {
	pool, repo, tx := positionDB(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	tr := seedTrip(t, pool, repo, now.Add(-time.Hour))
	service, err := createposition.NewService(repo, tx, &cancelledTrips{}, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := service.Create(t.Context(), domain.PositionInput{TripID: tr.ID, RecordedAt: now.Add(-time.Duration(i) * time.Second)})
			results <- err
		}(i)
	}
	wg.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal(err)
		}
	}
	got, err := repo.Get(t.Context(), tr.ID)
	if err != nil || got.LastPositionAt == nil || !got.LastPositionAt.Equal(now) {
		t.Fatalf("newest time=%v error=%v", got.LastPositionAt, err)
	}
}
