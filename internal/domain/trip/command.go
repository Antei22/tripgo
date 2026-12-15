package trip

import (
	"time"

	"github.com/google/uuid"
)

type CreateCommand struct {
	ID       uuid.UUID
	Input    CreateInput
	IssuedAt time.Time
}

func (c CreateCommand) Validate() error {
	if c.ID == uuid.Nil {
		return &ValidationError{Field: "command_id", Reason: nonZeroUUIDReason}
	}
	if c.IssuedAt.IsZero() {
		return &ValidationError{Field: "issued_at", Reason: "is required"}
	}
	return c.Input.Validate()
}
