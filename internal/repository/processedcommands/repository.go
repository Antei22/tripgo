package processedcommands

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/antei22/tripgo/internal/database"
)

type Repository struct {
	pool    *pgxpool.Pool
	timeout time.Duration
}

func New(pool *pgxpool.Pool, timeout time.Duration) *Repository {
	return &Repository{pool: pool, timeout: timeout}
}

// Lock serializes concurrent deliveries even when they have different driver IDs.
// A transaction-scoped lock also works before the inbox row exists.
func (r *Repository) Lock(ctx context.Context, id uuid.UUID) error {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	hash := sha256.Sum256(id[:])
	key := int64(binary.BigEndian.Uint64(hash[:8]) & 0x7fffffffffffffff)
	_, err := database.Executor(ctx, r.pool).Exec(ctx, "SELECT pg_advisory_xact_lock($1)", key)
	if err != nil {
		return fmt.Errorf("lock command: %w", err)
	}
	return nil
}

func (r *Repository) Exists(ctx context.Context, id uuid.UUID) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	var exists bool
	err := database.Executor(ctx, r.pool).QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM processed_commands WHERE command_id = $1)", id).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("find processed command: %w", err)
	}
	return exists, nil
}

func (r *Repository) Insert(ctx context.Context, id, tripID uuid.UUID) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	tag, err := database.Executor(ctx, r.pool).Exec(ctx,
		"INSERT INTO processed_commands (command_id, trip_id) VALUES ($1,$2) ON CONFLICT (command_id) DO NOTHING", id, tripID)
	if err != nil {
		return false, fmt.Errorf("insert processed command: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}
