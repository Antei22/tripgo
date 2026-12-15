//go:build integration

package processedcommands_test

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
	"github.com/antei22/tripgo/internal/repository/processedcommands"
	repository "github.com/antei22/tripgo/internal/repository/trip"
	"github.com/antei22/tripgo/internal/usecase/trip/create"
	"github.com/antei22/tripgo/internal/usecase/trip/processcommand"
)

func TestConcurrentDuplicateAndConflict(t *testing.T) {
	if os.Getenv("DATABASE_URL") == "" {
		t.Fatal("DATABASE_URL is required")
	}
	pool, err := pgxpool.New(t.Context(), os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	tx := database.NewManager(pool, 5*time.Second)
	repo := repository.NewRepository(pool, 5*time.Second)
	service := processcommand.New(create.NewService(repo, tx), processedcommands.New(pool, 5*time.Second), tx)
	command := domain.CreateCommand{ID: uuid.New(), IssuedAt: time.Now().UTC(), Input: domain.CreateInput{UserID: uuid.New(), DriverID: uuid.New(), Price: 1450}}
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), "DELETE FROM trips WHERE driver_id=$1", command.Input.DriverID); err != nil {
			t.Error(err)
		}
	})
	start := make(chan struct{})
	results := make(chan bool, 8)
	failures := make(chan error, 8)
	var workers sync.WaitGroup
	for range 8 {
		workers.Go(func() {
			<-start
			duplicate, err := service.Execute(t.Context(), command)
			results <- duplicate
			failures <- err
		})
	}
	close(start)
	workers.Wait()
	close(results)
	close(failures)
	duplicates := 0
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	for duplicate := range results {
		if duplicate {
			duplicates++
		}
	}
	if duplicates != 7 {
		t.Fatalf("duplicates=%d", duplicates)
	}
	var count int
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM trips WHERE driver_id=$1", command.Input.DriverID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("trips=%d err=%v", count, err)
	}
	// Reusing the ID after completion must still be a duplicate.
	if _, err := pool.Exec(t.Context(), "UPDATE trips SET status='completed',finished_at=now() WHERE driver_id=$1", command.Input.DriverID); err != nil {
		t.Fatal(err)
	}
	if duplicate, err := service.Execute(t.Context(), command); err != nil || !duplicate {
		t.Fatalf("duplicate=%v err=%v", duplicate, err)
	}
	command.ID = uuid.New()
	if _, err := service.Execute(t.Context(), command); err != nil {
		t.Fatal(err)
	}
	conflict := command
	conflict.ID = uuid.New()
	if _, err := service.Execute(t.Context(), conflict); !errors.Is(err, domain.ErrDriverBusy) {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM processed_commands WHERE command_id=$1", conflict.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("failed command persisted: %d %v", count, err)
	}
}
