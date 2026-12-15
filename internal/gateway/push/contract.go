package push

import (
	"context"

	"google.golang.org/grpc"

	pushv1 "github.com/antei22/tripgo/internal/generated/push/v1"
)

//go:generate go tool mockgen -source=contract.go -destination=client_mocks_test.go -package=push
type pushClient interface {
	SendPush(context.Context, *pushv1.SendPushRequest, ...grpc.CallOption) (*pushv1.SendPushResponse, error)
}
