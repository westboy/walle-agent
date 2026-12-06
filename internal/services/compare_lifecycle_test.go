package services

import (
	"context"
	"testing"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/lifecycle"
	"walle-agent/internal/storage"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

func TestCompareShutdownCancelsRunningGroup(t *testing.T) {
	started := make(chan struct{}, 1)
	blocking := &compareFakeModel{modelID: "m", onGenerate: func(ctx context.Context, in []*schema.Message) error {
		started <- struct{}{}
		<-ctx.Done()
		return ctx.Err()
	}}
	svc, convRepo, _ := setupCompare(t, func(providerID, modelID string) (model.ToolCallingChatModel, error) {
		return blocking, nil
	})
	manager := lifecycle.New()
	svc.lifecycle = manager
	conv := &storage.Conversation{Title: "对比停机", ModelID: agent.MakeModelRef("p", "m")}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	prepared, err := svc.StartComparison(context.Background(), conv.ID, "比较", []string{agent.MakeModelRef("p", "m")}, "standard")
	if err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		slots []CompareSlot
		err   error
	}
	done := make(chan outcome, 1)
	go func() {
		slots, err := svc.RunComparison(context.Background(), prepared.GroupID)
		done <- outcome{slots: slots, err: err}
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("compare model did not start")
	}
	manager.BeginStop(context.Background())
	select {
	case result := <-done:
		if result.err != nil {
			t.Fatal(result.err)
		}
		if len(result.slots) != 1 || result.slots[0].Status != storage.StatusCancelled {
			t.Fatalf("compare slots after shutdown = %+v", result.slots)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("compare did not stop")
	}
	if err := manager.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
}
