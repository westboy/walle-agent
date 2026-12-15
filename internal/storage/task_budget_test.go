package storage

import (
	"context"
	"testing"
	"time"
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
	start := time.Now().UTC().Add(-time.Hour)
	if _, err := f.db.SQL.ExecContext(ctx, `UPDATE runs SET claimed_at=?, finished_at=? WHERE id=?`, start, start.Add(42*time.Second), run.Run.ID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := NewUsageRepo(f.db).Create(ctx, &UsageRecord{RunID: run.Run.ID, ProviderID: "p", Model: "m", InputTokens: 15, OutputTokens: 5}); err != nil {
			t.Fatal(err)
		}
	}
	usage, err := f.tasks.BudgetUsage(ctx, f.conv.ID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if usage.Runs != 1 || usage.ActiveTime != 42*time.Second {
		t.Fatalf("budget usage = %+v", usage)
	}
	in, out, err := NewUsageRepo(f.db).SumByRunIDs(ctx, []string{run.Run.ID})
	if err != nil || in != 30 || out != 10 {
		t.Fatalf("usage ledger = %d/%d, %v", in, out, err)
	}
	ended, err := f.tasks.EndWithReason(ctx, f.conv.ID, task.ID, task.Revision, RunStopBudgetExhausted)
	if err != nil {
		t.Fatal(err)
	}
	if ended.State != ConversationTaskEnded || ended.StopReason != RunStopBudgetExhausted || ended.LatestRunID != run.Run.ID {
		t.Fatalf("ended task = %+v", ended)
	}
}
