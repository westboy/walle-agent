package provider

import (
	"context"
	"errors"
	"testing"
)

func TestValidateFullAccessModelSeparatesTransientFailureFromScopeChange(t *testing.T) {
	registry, repo := newReasoningTestRegistry(t, []ModelMeta{{ID: "chat", Type: ModelTypeChat}}, make(chan map[string]any, 1))
	snapshot, err := registry.SnapshotFullAccessModel(context.Background(), "p", "chat", "")
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = registry.ValidateFullAccessModel(ctx, snapshot)
	if errors.Is(err, ErrFullAccessEndpointChanged) || !errors.Is(err, context.Canceled) {
		t.Fatalf("transient validation error = %v", err)
	}

	provider, err := repo.Get(context.Background(), "p")
	if err != nil {
		t.Fatal(err)
	}
	provider.Name = "changed"
	if err := repo.Update(context.Background(), provider); err != nil {
		t.Fatal(err)
	}
	if err := registry.ValidateFullAccessModel(context.Background(), snapshot); !errors.Is(err, ErrFullAccessEndpointChanged) {
		t.Fatalf("confirmed provider change = %v", err)
	}
}
