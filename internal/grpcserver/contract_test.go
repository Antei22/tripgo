package grpcserver_test

import (
	"context"

	"github.com/google/uuid"

	domain "github.com/antei22/tripgo/internal/domain/trip"
)

//go:generate go tool mockgen -source=contract_test.go -destination=mocks_test.go -package=grpcserver_test
type creator interface {
	Create(context.Context, domain.CreateInput) (domain.Trip, error)
}
type getter interface {
	Get(context.Context, uuid.UUID) (domain.Trip, error)
}
type finisher interface {
	Finish(context.Context, uuid.UUID) (domain.Trip, error)
}
type saver interface {
	Create(context.Context, domain.PositionInput) (domain.Position, error)
}
type lister interface {
	List(context.Context, uuid.UUID) ([]domain.Position, error)
}

var (
	_ creator  = (*Mockcreator)(nil)
	_ getter   = (*Mockgetter)(nil)
	_ finisher = (*Mockfinisher)(nil)
	_ saver    = (*Mocksaver)(nil)
	_ lister   = (*Mocklister)(nil)
)
