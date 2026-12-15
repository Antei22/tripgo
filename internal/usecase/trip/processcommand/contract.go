package processcommand

import (
	"context"

	"github.com/google/uuid"

	domain "github.com/antei22/tripgo/internal/domain/trip"
)

//go:generate go tool mockgen -source=contract.go -destination=mocks_test.go -package=processcommand_test
type creator interface {
	Create(context.Context, domain.CreateInput) (domain.Trip, error)
}
type inbox interface {
	Lock(context.Context, uuid.UUID) error
	Exists(context.Context, uuid.UUID) (bool, error)
	Insert(context.Context, uuid.UUID, uuid.UUID) (bool, error)
}
type transactionManager interface {
	Do(context.Context, func(context.Context) error) error
}
