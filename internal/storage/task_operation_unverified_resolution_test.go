package storage_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"walle-agent/internal/storage"
	"walle-agent/internal/workitem"
)

// unverified 写冲突：用户只能显式放弃本次失败（accepted_failure）来解开死锁，绝不能授权盲目重试。
func TestUnverifiedWriteConflictAcceptedFailureUnblocksTaskAndRetryStillForbidden(t *testing.T) {
	ctx := context.Background()
	f := newCircuitSQLiteFixture(t)
	run := f.prepareRun(t, "处理版本不可核验的写入冲突", nil)
	item := f.createItem(t, run.Run.ID, "更新目标文件")
	op := f.runOp(t, run.Run.ID, item.ID, "unverified-conflict-key", "file_write", "a.txt",
		storage.TaskOperationFailed, true, "无法核验冲突时的版本", "unverified")
	f.finishRun(t, run, storage.StatusError, string(storage.RunFailureWriteConflict), storage.RunStopWriteConflict, nil)

	task, err := f.tasks.GetByRun(ctx, f.conv.ID, run.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if task.ID != item.TaskID || task.ActiveRunID != "" {
		t.Fatalf("unexpected task after run finish: %+v", task)
	}
	ops, err := f.tasks.ListOperations(ctx, f.conv.ID, task.ID)
	if err != nil || len(ops) != 1 {
		t.Fatalf("operations = %+v, err = %v", ops, err)
	}
	if got := workitem.OperationResolutions(ops[0]); !slices.Equal(got, []string{"accepted_failure"}) {
		t.Fatalf("unverified resolutions = %v, want only accepted_failure", got)
	}
	reviewBefore, projBefore := f.recovery(t, task.ID)
	if projBefore.Kind != workitem.RecoveryReviewOperations || reviewBefore.Blocker == "" {
		t.Fatalf("unverified conflict must start in review_operations: review=%+v proj=%+v", reviewBefore, projBefore)
	}

	// 防盲写底线：unverified 仍禁止 retry_authorized。
	task, err = f.tasks.Get(ctx, f.conv.ID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.tasks.ResolveOperation(ctx, storage.ResolveTaskOperationInput{
		ConversationID: f.conv.ID, TaskID: task.ID, OperationID: op.ID, ExpectedRevision: task.Revision,
		Decision: string(storage.TaskOperationRetryAuthorized),
	}); !errors.Is(err, storage.ErrTaskConflict) {
		t.Fatalf("unverified retry_authorized error = %v, want ErrTaskConflict", err)
	}

	// 放开出口：accepted_failure 成功落库。
	accepted, err := f.tasks.ResolveOperation(ctx, storage.ResolveTaskOperationInput{
		ConversationID: f.conv.ID, TaskID: task.ID, OperationID: op.ID, ExpectedRevision: task.Revision,
		Decision: string(storage.TaskOperationAcceptedFailure), Evidence: "用户确认检查现场后放弃本次失败",
	})
	if err != nil {
		t.Fatalf("unverified accepted_failure must succeed, got %v", err)
	}
	if accepted.State != storage.ConversationTaskReady || accepted.StopReason != "" {
		t.Fatalf("task still stuck after accepting unverified conflict: %+v", accepted)
	}

	storedOps, err := f.tasks.ListOperations(ctx, f.conv.ID, task.ID)
	if err != nil || len(storedOps) != 1 {
		t.Fatalf("stored operations = %+v, err = %v", storedOps, err)
	}
	if !storedOps[0].AcceptedFailure || storedOps[0].Status != storage.TaskOperationFailed ||
		storedOps[0].ConflictVersion != "unverified" || len(workitem.OperationResolutions(storedOps[0])) != 0 {
		t.Fatalf("persisted operation flags = %+v", storedOps[0])
	}

	reviewAfter, projAfter := f.recovery(t, task.ID)
	if reviewAfter.Blocker != "" || reviewAfter.RecoveryKind == "review_operations" || projAfter.Kind == workitem.RecoveryReviewOperations {
		t.Fatalf("write conflict still blocks after accepted_failure: review=%+v proj=%+v", reviewAfter, projAfter)
	}
	if projAfter.Kind != workitem.RecoveryContinueWork || projAfter.PrimaryAction != workitem.TaskActionContinue {
		t.Fatalf("expected task to return to continue_work after accepting unverified failure, got %+v", projAfter)
	}

	// 已接受的失败不可重复裁决，也不可再转为重试授权。
	for _, decision := range []storage.TaskOperationStatus{storage.TaskOperationAcceptedFailure, storage.TaskOperationRetryAuthorized} {
		current, getErr := f.tasks.Get(ctx, f.conv.ID, task.ID)
		if getErr != nil {
			t.Fatal(getErr)
		}
		if _, err := f.tasks.ResolveOperation(ctx, storage.ResolveTaskOperationInput{
			ConversationID: f.conv.ID, TaskID: task.ID, OperationID: op.ID, ExpectedRevision: current.Revision,
			Decision: string(decision),
		}); !errors.Is(err, storage.ErrTaskConflict) {
			t.Fatalf("post-accept %s error = %v, want ErrTaskConflict", decision, err)
		}
	}
}
