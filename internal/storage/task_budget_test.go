package storage

import (
	"context"
	"testing"
)

func TestTaskBudgetUsageAndTerminalReason(t *testing.T) {
	ctx := context.Background()
	f := newTaskRepositoryFixture(t)
	run := prepareTaskTestRun(t, f, f.input("预算测试"))
	if err := f.items.CreateForExecution(ctx, &WorkItem{
		ConversationID: f.conv.ID, RunID: run.Run.ID, Subject: "预算内工作", Status: WorkItemPending,
	}); err != nil {
		t.Fatal(err)
	}
	finishTaskTestRun(t, f, run, StatusError, RunStopIterationLimit, false)
	tasks, err := f.tasks.List(ctx, f.conv.ID)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks = %+v, err = %v", tasks, err)
	}
	task := &tasks[0]
	usage, err := f.tasks.BudgetUsage(ctx, f.conv.ID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if usage.Runs != 1 || usage.Tokens < 0 {
		t.Fatalf("budget usage = %+v", usage)
	}
	ended, err := f.tasks.EndWithReason(ctx, f.conv.ID, task.ID, task.Revision, RunStopBudgetExhausted)
	if err != nil {
		t.Fatal(err)
	}
	if ended.State != ConversationTaskEnded || ended.StopReason != RunStopBudgetExhausted || ended.LatestRunID != run.Run.ID {
		t.Fatalf("ended task = %+v", ended)
	}
}
