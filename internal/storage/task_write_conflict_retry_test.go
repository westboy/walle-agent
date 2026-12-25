package storage

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type conflictRetryFixture struct {
	f        *taskRepositoryFixture
	conflict *TaskOperation
	next     *PreparedRunRecord
	task     *ConversationTask
	version  string
	base     TaskOperationInput
}

func setupWriteConflictRetry(t *testing.T, withWorkItem bool, keyVersion int) *conflictRetryFixture {
	t.Helper()
	ctx := context.Background()
	f := newTaskRepositoryFixture(t)
	run := prepareTaskTestRun(t, f, f.input("修复外部修改后的文件"))
	workItemID := ""
	if withWorkItem {
		item := &WorkItem{ConversationID: f.conv.ID, RunID: run.Run.ID, Subject: "更新目标文件", Status: WorkItemInProgress}
		if err := f.items.CreateForExecution(ctx, item); err != nil {
			t.Fatal(err)
		}
		workItemID = item.ID
	}
	base := TaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: "file-write-conflict-key",
		ToolName: "file_write", ToolIdentity: "builtin:file_write", WorkItemID: workItemID,
		Scope: f.conv.WorkspacePath, TargetPath: "a.txt", KeyVersion: keyVersion, ReviewRequired: false,
	}
	conflict, err := f.items.BeginOperation(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	version := strings.Repeat("b", 64)
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: conflict.ID, AttemptID: conflict.AttemptID,
		Status: TaskOperationFailed, Evidence: "写入冲突", NotStarted: true, TargetPath: base.TargetPath,
		ConflictVersion: version,
	}); err != nil {
		t.Fatal(err)
	}
	finishTaskTestRun(t, f, run, StatusError, RunStopWriteConflict, false)
	task, err := f.tasks.GetByRun(ctx, f.conv.ID, run.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.tasks.ResolveOperation(ctx, ResolveTaskOperationInput{
		ConversationID: f.conv.ID, TaskID: task.ID, OperationID: conflict.ID, ExpectedRevision: task.Revision,
		Decision: "retry_authorized", Evidence: "用户确认允许按当前版本重试一次",
	}); err != nil {
		t.Fatalf("authorize write-conflict retry: %v", err)
	}
	task, err = f.tasks.GetByRun(ctx, f.conv.ID, run.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	in := f.input("继续按确认版本重试")
	in.TaskContinuation = &TaskContinuationInput{
		TaskID: task.ID, ExpectedRevision: task.Revision, RequestID: "continue-conflict-retry", Action: TaskContinuationActionContinue,
	}
	next := prepareTaskTestRun(t, f, in)
	retryInput := base
	retryInput.RunID = next.Run.ID
	retryInput.RetryOf = conflict.ID
	return &conflictRetryFixture{f: f, conflict: conflict, next: next, task: task, version: version, base: retryInput}
}

func (s *conflictRetryFixture) completionBlocker(t *testing.T) string {
	t.Helper()
	task, err := s.f.tasks.GetByRun(context.Background(), s.f.conv.ID, s.next.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	blocker, err := taskCompletionBlocker(context.Background(), s.f.db.SQL, s.f.items.taskPolicy, task)
	if err != nil {
		t.Fatal(err)
	}
	return blocker
}

// 真实 file_write 写冲突重试（review_required=false）在无工作项和有工作项两种情况下都必须能单次消费。
func TestWriteConflictRetryWithoutReviewRequiredConsumesOnce(t *testing.T) {
	for _, withItem := range []bool{false, true} {
		name := "without_work_item"
		if withItem {
			name = "with_work_item"
		}
		t.Run(name, func(t *testing.T) {
			s := setupWriteConflictRetry(t, withItem, 0)
			if got := s.completionBlocker(t); got == "" {
				t.Fatal("unconsumed retry_authorized must block completion before retry")
			}

			began, err := s.f.items.BeginOperation(context.Background(), s.base)
			if err != nil {
				t.Fatalf("authorized write-conflict retry was rejected: %v", err)
			}
			if began.RetryOf != s.conflict.ID || began.RetryVersion != s.version || began.ID == s.conflict.ID || began.Status != TaskOperationPending {
				t.Fatalf("retry admission fields = %+v", began)
			}
			if err := s.f.items.FinishOperation(t.Context(), FinishTaskOperationInput{
				ConversationID: s.f.conv.ID, RunID: s.next.Run.ID, OperationID: began.ID, AttemptID: began.AttemptID,
				Status: TaskOperationSucceeded, Evidence: `{"summary":"按确认版本重试完成"}`, TargetPath: s.base.TargetPath,
			}); err != nil {
				t.Fatalf("finish retry receipt: %v", err)
			}
			review, err := s.f.tasks.ReviewOperations(t.Context(), s.f.conv.ID, s.task.ID)
			if err != nil || review.Blocker != "" {
				t.Fatalf("consumed retry still has operation blocker: %+v, err=%v", review, err)
			}
			if !withItem {
				if got := s.completionBlocker(t); got != "" {
					t.Fatalf("consumed retry still blocks task completion: %q", got)
				}
			}

			// 授权已消费后，即使回执已成功也不能再次消费同一授权。
			if _, err := s.f.items.BeginOperation(t.Context(), s.base); !errors.Is(err, ErrTaskOperationDuplicate) {
				t.Fatalf("second consumption = %v, want ErrTaskOperationDuplicate", err)
			}
		})
	}
}

// 并发消费者在同一事务隔离与唯一 retry_of 约束下只能有一个成功，另一个得到幂等冲突。
func TestWriteConflictRetryConcurrentConsumersSingleWinner(t *testing.T) {
	s := setupWriteConflictRetry(t, false, 0)
	start := make(chan struct{})
	results := make(chan error, 4)
	for range 4 {
		go func() {
			<-start
			in := s.base
			in.AttemptID = ""
			_, err := s.f.items.BeginOperation(context.Background(), in)
			results <- err
		}()
	}
	close(start)
	okCount := 0
	for range 4 {
		err := <-results
		switch {
		case err == nil:
			okCount++
		case errors.Is(err, ErrTaskOperationDuplicate):
		default:
			t.Fatalf("unexpected concurrent retry result: %v", err)
		}
	}
	if okCount != 1 {
		t.Fatalf("successful consumers = %d, want exactly 1", okCount)
	}
}

// 参数被改动、授权目标不是 retry_authorized、或 review_required 快照不一致时必须在写前拒绝且不留下新操作行。
func TestWriteConflictRetryRejectsTamperedOrIneligibleInput(t *testing.T) {
	s := setupWriteConflictRetry(t, false, 0)
	ctx := context.Background()
	before, err := s.f.tasks.ListOperations(ctx, s.f.conv.ID, s.task.ID)
	if err != nil {
		t.Fatal(err)
	}

	cases := map[string]func(in *TaskOperationInput){
		"changed_operation_key": func(in *TaskOperationInput) { in.OperationKey = "different-key" },
		"changed_target_path":   func(in *TaskOperationInput) { in.TargetPath = "b.txt" },
		"changed_tool_identity": func(in *TaskOperationInput) { in.ToolIdentity = "other:file_write" },
		"changed_tool_version":  func(in *TaskOperationInput) { in.ToolVersion = "9" },
		"flipped_review_flag":   func(in *TaskOperationInput) { in.ReviewRequired = true },
	}
	for name, mutate := range cases {
		in := s.base
		mutate(&in)
		if _, err := s.f.items.BeginOperation(ctx, in); err == nil {
			t.Fatalf("%s: tampered retry unexpectedly admitted", name)
		}
	}

	// 显式把 RetryOf 指向一条普通的 failed 冲突行（未经用户授权为 retry_authorized），不得直接消费。
	plain, err := s.f.items.BeginOperation(ctx, TaskOperationInput{
		ConversationID: s.f.conv.ID, RunID: s.next.Run.ID, OperationKey: "plain-failed-key",
		ToolName: "file_write", ToolIdentity: "builtin:file_write", Scope: s.f.conv.WorkspacePath,
		TargetPath: "other.txt", ReviewRequired: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.f.items.FinishOperation(ctx, FinishTaskOperationInput{
		ConversationID: s.f.conv.ID, RunID: s.next.Run.ID, OperationID: plain.ID, AttemptID: plain.AttemptID,
		Status: TaskOperationFailed, Evidence: "写冲突", NotStarted: true, TargetPath: "other.txt",
		ConflictVersion: strings.Repeat("c", 64),
	}); err != nil {
		t.Fatal(err)
	}
	tampered := s.base
	tampered.OperationKey = "plain-failed-key"
	tampered.TargetPath = "other.txt"
	tampered.RetryOf = plain.ID
	if _, err := s.f.items.BeginOperation(ctx, tampered); err == nil {
		t.Fatal("plain failed row without retry_authorized must not be consumed via RetryOf")
	}

	after, err := s.f.tasks.ListOperations(ctx, s.f.conv.ID, s.task.ID)
	if err != nil {
		t.Fatal(err)
	}
	// plain 行是本测试主动创建并完成的已知失败；除此之外不得新增任何操作行。
	if len(after) != len(before)+1 {
		t.Fatalf("rejected retry attempts mutated operation count: before=%d after=%d", len(before), len(after))
	}
}

// 重试时若文件版本再次漂移，重试子项落为普通 failed 写冲突、原授权已消费，用户仍可正常接受，不会回到死锁。
func TestWriteConflictRetryVersionDriftLeavesRecoverableConflict(t *testing.T) {
	s := setupWriteConflictRetry(t, false, 0)
	ctx := context.Background()
	began, err := s.f.items.BeginOperation(ctx, s.base)
	if err != nil {
		t.Fatal(err)
	}
	driftVersion := strings.Repeat("d", 64)
	if err := s.f.items.FinishOperation(ctx, FinishTaskOperationInput{
		ConversationID: s.f.conv.ID, RunID: s.next.Run.ID, OperationID: began.ID, AttemptID: began.AttemptID,
		Status: TaskOperationFailed, Evidence: "重试前版本再次漂移", NotStarted: true,
		TargetPath: s.base.TargetPath, ConflictVersion: driftVersion,
	}); err != nil {
		t.Fatalf("finish drifted retry: %v", err)
	}
	finishTaskTestRun(t, s.f, s.next, StatusError, RunStopWriteConflict, false)
	task, err := s.f.tasks.GetByRun(ctx, s.f.conv.ID, s.next.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	// 原授权已被消费，用户可以直接对新的写冲突失败行做“接受本次失败”。
	if _, err := s.f.tasks.ResolveOperation(ctx, ResolveTaskOperationInput{
		ConversationID: s.f.conv.ID, TaskID: task.ID, OperationID: began.ID, ExpectedRevision: task.Revision,
		Decision: "accepted_failure", Evidence: "用户确认外部新版本已满足要求，放弃本次重试",
	}); err != nil {
		t.Fatalf("accept drifted conflict after consumed retry: %v", err)
	}
	if got := s.completionBlocker(t); got != "" {
		t.Fatalf("blocker remained after accepting drifted conflict: %q", got)
	}
}

// 既有卡死记录（升级前遗留的未消费写冲突 retry_authorized）在重启过期逻辑中退回 failed，可经接受失败解封。
func TestUnconsumedConflictRetryExpiresToFailedAndCanBeAccepted(t *testing.T) {
	ctx := context.Background()
	f := newTaskRepositoryFixture(t)
	run := prepareTaskTestRun(t, f, f.input("重启前遗留授权"))
	begun, err := f.items.BeginOperation(ctx, TaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: "stuck-conflict",
		ToolName: "file_write", ToolIdentity: "builtin:file_write", Scope: f.conv.WorkspacePath,
		TargetPath: "a.txt", ReviewRequired: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	version := strings.Repeat("b", 64)
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: begun.ID, AttemptID: begun.AttemptID,
		Status: TaskOperationFailed, Evidence: "写冲突", NotStarted: true, TargetPath: "a.txt", ConflictVersion: version,
	}); err != nil {
		t.Fatal(err)
	}
	finishTaskTestRun(t, f, run, StatusError, RunStopWriteConflict, false)
	task, err := f.tasks.GetByRun(ctx, f.conv.ID, run.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.tasks.ResolveOperation(ctx, ResolveTaskOperationInput{
		ConversationID: f.conv.ID, TaskID: task.ID, OperationID: begun.ID, ExpectedRevision: task.Revision, Decision: "retry_authorized",
	}); err != nil {
		t.Fatal(err)
	}

	tx, err := f.db.SQL.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := expireConflictRetries(ctx, tx, time.Now().UTC()); err != nil {
		tx.Rollback()
		t.Fatalf("expireConflictRetries: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	ops, err := f.tasks.ListOperations(ctx, f.conv.ID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	var expired *TaskOperation
	for i := range ops {
		if ops[i].ID == begun.ID {
			expired = &ops[i]
		}
	}
	if expired == nil || expired.Status != TaskOperationFailed || expired.ConflictVersion != version {
		t.Fatalf("expired conflict retry = %+v, want failed with preserved conflict_version", expired)
	}
	task, err = f.tasks.GetByRun(ctx, f.conv.ID, run.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.tasks.ResolveOperation(ctx, ResolveTaskOperationInput{
		ConversationID: f.conv.ID, TaskID: task.ID, OperationID: begun.ID, ExpectedRevision: task.Revision,
		Decision: "accepted_failure", Evidence: "重启后用户确认接受本次写前拒绝",
	}); err != nil {
		t.Fatalf("accept expired write conflict: %v", err)
	}
	review, err := f.tasks.ReviewOperations(ctx, f.conv.ID, task.ID)
	if err != nil || review.Blocker != "" {
		t.Fatalf("blocker after accepting expired conflict = %+v, err=%v", review, err)
	}
}
