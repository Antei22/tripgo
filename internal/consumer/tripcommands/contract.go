package tripcommands

import (
	"context"

	"github.com/twmb/franz-go/pkg/kgo"

	domain "github.com/antei22/tripgo/internal/domain/trip"
)

//go:generate go tool mockgen -source=contract.go -destination=mocks_test.go -package=tripcommands_test
type usecase interface {
	Execute(context.Context, domain.CreateCommand) (bool, error)
}
type publisher interface {
	Publish(context.Context, *kgo.Record) error
}
