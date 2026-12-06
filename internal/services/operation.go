package services

import (
	"context"

	"walle-agent/internal/lifecycle"
)

func beginServiceOperation(manager *lifecycle.Manager, ctx context.Context) (*lifecycle.Operation, error) {
	if manager == nil {
		return &lifecycle.Operation{Context: ctx, FinishContext: context.WithoutCancel(ctx)}, nil
	}
	return manager.Begin(ctx)
}
