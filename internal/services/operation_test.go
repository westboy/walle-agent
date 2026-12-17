package services

import (
	"context"
	"errors"
	"testing"

	"walle-agent/internal/lifecycle"
)

func TestLongRunningServicesRejectOperationsAfterShutdown(t *testing.T) {
	manager := lifecycle.New()
	manager.BeginStop(context.Background())

	ragService := NewRAGService(nil, nil, manager, nil)
	if _, err := ragService.ImportDocument("unused"); !errors.Is(err, lifecycle.ErrStopping) {
		t.Fatalf("RAG ImportDocument error = %v, want ErrStopping", err)
	}

	mcpService := NewMCPService(nil, nil, manager)
	if _, err := mcpService.SaveServer(MCPServerInput{Name: "unused"}); !errors.Is(err, lifecycle.ErrStopping) {
		t.Fatalf("MCP SaveServer error = %v, want ErrStopping", err)
	}

	imService := NewIMService(nil, nil, nil, manager)
	if _, err := imService.SaveChannel(IMChannelInput{Name: "unused"}); !errors.Is(err, lifecycle.ErrStopping) {
		t.Fatalf("IM SaveChannel error = %v, want ErrStopping", err)
	}

	goalService := NewGoalService(nil, nil, manager)
	if _, err := goalService.Start(StartGoalInput{}); !errors.Is(err, lifecycle.ErrStopping) {
		t.Fatalf("Goal Start error = %v, want ErrStopping", err)
	}
	taskService := NewTaskService(nil, nil, nil, manager)
	if _, err := taskService.CreateCronTask("unused", "unused", "@every 1h", "standard"); !errors.Is(err, lifecycle.ErrStopping) {
		t.Fatalf("Task CreateCronTask error = %v, want ErrStopping", err)
	}
	compareService := NewCompareService(nil, nil, nil, manager)
	if _, err := compareService.StartComparison(context.Background(), "unused", "unused", []string{"p::m"}, "standard"); !errors.Is(err, lifecycle.ErrStopping) {
		t.Fatalf("Compare StartComparison error = %v, want ErrStopping", err)
	}
}
