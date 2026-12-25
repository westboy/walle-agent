package storage_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"walle-agent/internal/storage"
	"walle-agent/internal/workitem"
)

func circuitSQLitePolicy() storage.TaskPolicy {
	return storage.TaskPolicy{
		Terminal: workitem.DecideTaskTerminal, Operation: workitem.DecideTaskOperation,
		Settlement: workitem.DecideTaskSettlement, Review: workitem.DecideTaskOperationReview,
		Reconciliation: workitem.DecideTaskWorkspaceReconciliation,
	}
}

type circuitSQLiteFixture struct {
	db    *storage.DB
	conv  *storage.Conversation
	runs  *storage.RunRepo
	items *storage.WorkItemRepo
	tasks *storage.ConversationTaskRepo
}

func newCircuitSQLiteFixture(t *testing.T) *circuitSQLiteFixture {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	conv := &storage.Conversation{Title: "熔断仓储测试", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: t.TempDir()}
	if err := storage.NewConversationRepo(db).Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	policy := circuitSQLitePolicy()
	return &circuitSQLiteFixture{
		db: db, conv: conv, runs: storage.NewRunRepo(db, policy),
		items: storage.NewWorkItemRepo(db, policy), tasks: storage.NewConversationTaskRepo(db, policy),
	}
}

func (f *circuitSQLiteFixture) prepareRun(t *testing.T, content string, cont *storage.TaskContinuationInput) *storage.PreparedRunRecord {
	t.Helper()
	prepared, err := f.runs.Prepare(context.Background(), storage.PrepareRunInput{
		ConversationID: f.conv.ID, Content: content, WorkspacePath: f.conv.WorkspacePath,
		WorkspaceMode: storage.WorkspaceBound, WorkspaceIdentity: "circuit-root",
		ModelRef: "fixture::local", PresetID: "standard", TaskContinuation: cont,
	})
	if err != nil {
		t.Fatalf("Prepare(%s): %v", content, err)
	}
	return prepared
}

func (f *circuitSQLiteFixture) createItem(t *testing.T, runID, subject string) *storage.WorkItem {
	t.Helper()
	item := &storage.WorkItem{ConversationID: f.conv.ID, RunID: runID, Subject: subject, Status: storage.WorkItemInProgress}
	if err := f.items.CreateForExecution(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	return item
}

func (f *circuitSQLiteFixture) finishItem(t *testing.T, runID, itemID string) {
	t.Helper()
	if _, err := f.items.UpdateForExecution(context.Background(), runID, itemID, storage.WorkItemChanges{Status: storage.WorkItemCompleted}); err != nil {
		t.Fatal(err)
	}
}

func (f *circuitSQLiteFixture) runOp(t *testing.T, runID, itemID, key, tool, target string, status storage.TaskOperationStatus, notStarted bool, evidence string, conflict string) *storage.TaskOperation {
	t.Helper()
	op, err := f.items.BeginOperation(context.Background(), storage.TaskOperationInput{
		ConversationID: f.conv.ID, RunID: runID, OperationKey: key, ToolName: tool,
		ToolIdentity: "builtin:" + tool, WorkItemID: itemID, Scope: f.conv.WorkspacePath,
		TargetPath: target, KeyVersion: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	var committed int64
	err = f.items.FinishOperation(context.Background(), storage.FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: runID, OperationID: op.ID, AttemptID: op.AttemptID,
		Status: status, Evidence: evidence, NotStarted: notStarted, TargetPath: target,
		ConflictVersion: conflict, CommittedRevision: &committed,
	})
	if err != nil {
		t.Fatal(err)
	}
	op.ResultRevision = committed
	op.Status = status
	op.NotStarted = notStarted
	return op
}

func (f *circuitSQLiteFixture) finishRun(t *testing.T, run *storage.PreparedRunRecord, msgStatus, failureCode string, stop storage.RunStopReason, check *storage.TaskCompletionCheck) {
	t.Helper()
	if err := f.runs.Finish(context.Background(), storage.FinishRunInput{
		RunID: run.Run.ID, ConversationID: f.conv.ID, AssistantMessageID: run.AssistantMessage.ID,
		MessageStatus: msgStatus, FailureCode: failureCode, StopReason: stop, CompletionCheck: check,
	}); err != nil {
		t.Fatalf("Finish: %v", err)
	}
}

func (f *circuitSQLiteFixture) recovery(t *testing.T, taskID string) (storage.TaskOperationReviewDecision, workitem.RecoveryProjection) {
	t.Helper()
	view, review, err := f.tasks.GetViewWithReview(context.Background(), f.conv.ID, taskID)
	if err != nil {
		t.Fatal(err)
	}
	if review == nil {
		t.Fatal("GetViewWithReview returned nil review for chat task")
	}
	lastRun, err := f.runs.Get(context.Background(), view.Task.LatestRunID)
	if err != nil {
		t.Fatal(err)
	}
	return *review, workitem.ProjectRecoveryWithReview(view.Task, view.Items, view.Operations, lastRun, review)
}

// S1：用户实测链路完整复现与治愈。
func TestCircuitS1PriorRunCircuitHealsInSupplementRun(t *testing.T) {
	f := newCircuitSQLiteFixture(t)
	run1 := f.prepareRun(t, "第一轮", nil)
	item := f.createItem(t, run1.Run.ID, "执行命令")

	ids := map[string]bool{}
	for i := 0; i < 7; i++ {
		op := f.runOp(t, run1.Run.ID, item.ID, "shell:A", "shell_exec", "", storage.TaskOperationFailed, false, "exit status 1", "")
		ids[op.ID] = true
	}
	if len(ids) != 7 {
		t.Fatalf("shell failures must use distinct operation rows, got %d", len(ids))
	}
	f.finishRun(t, run1, storage.StatusDone, "", "", nil)

	task1, err := f.tasks.Get(context.Background(), f.conv.ID, item.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if task1.State != storage.ConversationTaskReady || task1.StopReason != storage.RunStopNoProgress {
		t.Fatalf("task1 = %+v, want ready/no_progress", task1)
	}
	rev1, rec1 := f.recovery(t, task1.ID)
	if rev1.CircuitBreaker != storage.RunFailureOperationFailedRepeated || rec1.Kind != workitem.RecoveryInspectFailure ||
		rec1.ReasonCode != string(storage.RunFailureOperationFailedRepeated) ||
		slices.Contains(rec1.AllowedActions, workitem.TaskActionContinue) ||
		!slices.Contains(rec1.AllowedActions, workitem.TaskActionViewRun) ||
		!slices.Contains(rec1.AllowedActions, workitem.TaskActionEnd) {
		t.Fatalf("run1 review/projection = %+v / %+v", rev1, rec1)
	}

	// 普通 continue 被拒 ErrTaskNeedsReview；空白 supplement 被拒 ErrTaskConflict 且不改 latest_run_id。
	taskBefore, _ := f.tasks.Get(context.Background(), f.conv.ID, task1.ID)
	_, err = f.runs.Prepare(context.Background(), storage.PrepareRunInput{
		ConversationID: f.conv.ID, Content: "继续", WorkspacePath: f.conv.WorkspacePath,
		WorkspaceMode: storage.WorkspaceBound, WorkspaceIdentity: "circuit-root", ModelRef: "fixture::local", PresetID: "standard",
		TaskContinuation: &storage.TaskContinuationInput{TaskID: task1.ID, ExpectedRevision: taskBefore.Revision, RequestID: "s1-continue", Action: storage.TaskContinuationActionContinue},
	})
	if !errors.Is(err, storage.ErrTaskNeedsReview) {
		t.Fatalf("continue error = %v, want ErrTaskNeedsReview", err)
	}
	for i, blank := range []string{"", "  \n\t "} {
		_, err := f.runs.Prepare(context.Background(), storage.PrepareRunInput{
			ConversationID: f.conv.ID, Content: blank, WorkspacePath: f.conv.WorkspacePath,
			WorkspaceMode: storage.WorkspaceBound, WorkspaceIdentity: "circuit-root", ModelRef: "fixture::local", PresetID: "standard",
			TaskContinuation: &storage.TaskContinuationInput{TaskID: task1.ID, ExpectedRevision: taskBefore.Revision, RequestID: fmt.Sprintf("s1-blank-%d", i), Action: storage.TaskContinuationActionSupplement},
		})
		if !errors.Is(err, storage.ErrTaskConflict) {
			t.Fatalf("blank supplement (%q) error = %v, want ErrTaskConflict", blank, err)
		}
	}
	unchanged, _ := f.tasks.Get(context.Background(), f.conv.ID, task1.ID)
	if unchanged.LatestRunID != run1.Run.ID || unchanged.Revision != taskBefore.Revision {
		t.Fatalf("rejected continuation mutated task: %+v -> %+v", taskBefore, unchanged)
	}

	run2 := f.prepareRun(t, "换用方案 B 并继续完成", &storage.TaskContinuationInput{
		TaskID: task1.ID, ExpectedRevision: unchanged.Revision, RequestID: "s1-supplement", Action: storage.TaskContinuationActionSupplement,
	})
	if run2.Run.ID == run1.Run.ID {
		t.Fatal("supplement must claim a new Run")
	}
	claimed, _ := f.tasks.Get(context.Background(), f.conv.ID, task1.ID)
	if claimed.LatestRunID != run2.Run.ID || claimed.ActiveRunID != run2.Run.ID {
		t.Fatalf("supplement did not claim task: %+v", claimed)
	}
	for i := 0; i < 17; i++ {
		f.runOp(t, run2.Run.ID, item.ID, "shell:B", "shell_exec", "", storage.TaskOperationSucceeded, false, "ok", "")
	}
	f.finishItem(t, run2.Run.ID, item.ID)
	current, _ := f.tasks.Get(context.Background(), f.conv.ID, task1.ID)
	if _, err := f.items.RecordCompletion(context.Background(), f.conv.ID, run2.Run.ID, storage.TaskCompletionInput{
		Summary: "任务已完成", Evidence: "方案 B 连续 17 次验证通过", RequestID: "s1-complete", ExpectedRevision: current.Revision,
	}); err != nil {
		t.Fatalf("RecordCompletion blocked by prior Run circuit: %v", err)
	}
	f.finishRun(t, run2, storage.StatusDone, "", "", nil)

	final, _ := f.tasks.Get(context.Background(), f.conv.ID, task1.ID)
	if final.State != storage.ConversationTaskCompleted {
		t.Fatalf("final task = %+v, want completed", final)
	}
	revFinal, recFinal := f.recovery(t, task1.ID)
	if revFinal.CircuitBreaker != storage.RunFailureNone || recFinal.Kind != workitem.RecoveryNone {
		t.Fatalf("final review/recovery = %+v / %+v", revFinal, recFinal)
	}
	// 历史失败行仍完整保留供审计。
	ops, _ := f.tasks.ListOperations(context.Background(), f.conv.ID, task1.ID)
	failedCount := 0
	for _, op := range ops {
		if op.Status == storage.TaskOperationFailed {
			failedCount++
		}
	}
	if failedCount < 7 {
		t.Fatalf("historical failed rows lost: %d", failedCount)
	}
}

// S2：旧 Run 熔断不影响新 Run 检查点，续作准入不拒绝无当前熔断的来源任务。
func TestCircuitS2PriorCircuitNotInheritedAndContinueAllowed(t *testing.T) {
	f := newCircuitSQLiteFixture(t)
	run1 := f.prepareRun(t, "第一轮", nil)
	item := f.createItem(t, run1.Run.ID, "执行")
	for i := 0; i < 3; i++ {
		f.runOp(t, run1.Run.ID, item.ID, "shell:A", "shell_exec", "", storage.TaskOperationFailed, false, "fail", "")
	}
	f.finishRun(t, run1, storage.StatusDone, "", "", nil)
	task1, _ := f.tasks.Get(context.Background(), f.conv.ID, item.TaskID)
	run2 := f.prepareRun(t, "补充后继续", &storage.TaskContinuationInput{
		TaskID: task1.ID, ExpectedRevision: task1.Revision, RequestID: "s2-supp", Action: storage.TaskContinuationActionSupplement,
	})
	for name, reviewFn := range map[string]func() (storage.TaskOperationReviewDecision, error){
		"ReviewOperationsForRun(new)": func() (storage.TaskOperationReviewDecision, error) {
			return f.items.ReviewOperationsForRun(context.Background(), f.conv.ID, run2.Run.ID)
		},
		"ReviewOperationsForRun(oldRunID)": func() (storage.TaskOperationReviewDecision, error) {
			return f.items.ReviewOperationsForRun(context.Background(), f.conv.ID, run1.Run.ID)
		},
		"ReviewOperations": func() (storage.TaskOperationReviewDecision, error) {
			return f.tasks.ReviewOperations(context.Background(), f.conv.ID, item.TaskID)
		},
	} {
		got, err := reviewFn()
		if err != nil || got.CircuitBreaker != storage.RunFailureNone {
			t.Fatalf("%s = %+v, err=%v, want no current circuit", name, got, err)
		}
	}
	// 认领前检查：Run 2 正常收尾后无当前熔断，普通 continue 不再被 R1 熔断拒绝。
	f.finishRun(t, run2, storage.StatusDone, "", "", nil)
	afterR2, _ := f.tasks.Get(context.Background(), f.conv.ID, item.TaskID)
	if afterR2.State != storage.ConversationTaskReady {
		t.Fatalf("task after R2 = %+v", afterR2)
	}
	f.prepareRun(t, "普通继续", &storage.TaskContinuationInput{
		TaskID: item.TaskID, ExpectedRevision: afterR2.Revision, RequestID: "s2-continue", Action: storage.TaskContinuationActionContinue,
	})
}

// S3：ReviewOperationsForRun 在 Run 结束前与结束后返回一致判定。
func TestCircuitS3ReviewForRunConsistentAcrossLifecycle(t *testing.T) {
	f := newCircuitSQLiteFixture(t)
	run1 := f.prepareRun(t, "第一轮", nil)
	item := f.createItem(t, run1.Run.ID, "执行")
	for i := 0; i < 3; i++ {
		f.runOp(t, run1.Run.ID, item.ID, "shell:A", "shell_exec", "", storage.TaskOperationFailed, false, "fail", "")
	}
	before, err := f.items.ReviewOperationsForRun(context.Background(), f.conv.ID, run1.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.finishRun(t, run1, storage.StatusDone, "", "", nil)
	after, err := f.items.ReviewOperationsForRun(context.Background(), f.conv.ID, run1.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if before.CircuitBreaker != storage.RunFailureOperationFailedRepeated || after != before {
		t.Fatalf("ReviewOperationsForRun changed across Finish: before=%+v after=%+v", before, after)
	}
	// 不关联任何任务的 runID 返回零值判定而不报错，也不会回退成 R1 的统计。
	loose := f.prepareRun(t, "无任务关联的独立 Run", nil)
	zero, err := f.items.ReviewOperationsForRun(context.Background(), f.conv.ID, loose.Run.ID)
	if err != nil || zero.CircuitBreaker != storage.RunFailureNone {
		t.Fatalf("unassociated run review = %+v, err=%v", zero, err)
	}
	// 跨会话 runID 不匹配返回零值判定。
	foreign, err := f.items.ReviewOperationsForRun(context.Background(), "other-conversation", run1.Run.ID)
	if err != nil || foreign.CircuitBreaker != storage.RunFailureNone {
		t.Fatalf("foreign conversation review = %+v, err=%v", foreign, err)
	}
}

// S4：一次同键成功自动结算多行旧失败，共享 replacement AttemptID 的多条 superseded 决议均保留。
func TestCircuitS4SameKeySuccessAutoSupersedesAllFailures(t *testing.T) {
	f := newCircuitSQLiteFixture(t)
	run := f.prepareRun(t, "执行", nil)
	item := f.createItem(t, run.Run.ID, "执行")
	for i := 0; i < 3; i++ {
		f.runOp(t, run.Run.ID, item.ID, "shell:verify", "shell_exec", "", storage.TaskOperationFailed, false, "exit 1", "")
	}
	replacement := f.runOp(t, run.Run.ID, item.ID, "shell:verify", "shell_exec", "", storage.TaskOperationSucceeded, false, "ok", "")

	view, review, err := f.tasks.GetViewWithReview(context.Background(), f.conv.ID, item.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	supersededCount, sharedResolutions := 0, 0
	for _, op := range view.Operations {
		if op.OperationKey == "shell:verify" && op.ID != replacement.ID && op.Superseded {
			supersededCount++
		}
	}
	for _, r := range view.Resolutions {
		if r.Decision == string(storage.TaskOperationSuperseded) {
			sharedResolutions++
			if r.AttemptID != replacement.AttemptID {
				t.Fatalf("superseded resolution not linked to replacement attempt: %+v", r)
			}
		}
	}
	if supersededCount != 3 || sharedResolutions != 3 {
		t.Fatalf("auto supersession counts = %d / %d, want 3 / 3", supersededCount, sharedResolutions)
	}
	if review.CircuitBreaker != storage.RunFailureNone || !review.Settled || review.HasKnownFailures {
		t.Fatalf("review after auto supersession = %+v", review)
	}
}

// S5：写前拒绝行复用与跨路径 corrected 决议在真实持久层按被拒 OperationID 归属。
func TestCircuitS5CorrectedResolutionBoundToRejectedOperation(t *testing.T) {
	f := newCircuitSQLiteFixture(t)
	run := f.prepareRun(t, "写入交付文件", nil)
	item := f.createItem(t, run.Run.ID, "写入")
	f.finishItem(t, run.Run.ID, item.ID) // 清单状态推进先完成，之后发生的失败不能再被早期进展清除。

	var rejectedID string
	var rejectedRev int64
	for i := 0; i < 3; i++ {
		op := f.runOp(t, run.Run.ID, item.ID, "write:a", "file_write", "a.txt", storage.TaskOperationFailed, true, `{"reason":"old_text_not_found"}`, "")
		rejectedID = op.ID
		rejectedRev = op.ResultRevision
	}
	beforeReview, err := f.tasks.ReviewOperations(context.Background(), f.conv.ID, item.TaskID)
	if err != nil || beforeReview.CircuitBreaker != storage.RunFailureWriteRejectedRepeated {
		t.Fatalf("expected write circuit before correction: %+v, %v", beforeReview, err)
	}
	// 未结算时提交完成必须被拒（I6）。
	midTask, _ := f.tasks.Get(context.Background(), f.conv.ID, item.TaskID)
	_, err = f.items.RecordCompletion(context.Background(), f.conv.ID, run.Run.ID, storage.TaskCompletionInput{
		Summary: "尝试直接完成", Evidence: "尚无交付", RequestID: "s5-early", ExpectedRevision: midTask.Revision,
	})
	if !errors.Is(err, storage.ErrTaskConflict) {
		t.Fatalf("unresolved circuit RecordCompletion error = %v", err)
	}

	sum := sha256.Sum256([]byte("corrected content"))
	shaHex := fmt.Sprintf("%x", sum[:])
	replacement := f.runOp(t, run.Run.ID, item.ID, "write:b", "file_write", "b.txt", storage.TaskOperationSucceeded, false,
		fmt.Sprintf(`{"path":"b.txt","sha256":%q}`, shaHex), "")
	proof := storage.TaskFileEvidence{OperationID: replacement.ID, ResultRevision: replacement.ResultRevision, Path: "b.txt", SHA256: shaHex, ConfirmedTarget: true}
	beforeCompletion, _ := f.tasks.Get(context.Background(), f.conv.ID, item.TaskID)
	completion, err := f.items.RecordCompletion(context.Background(), f.conv.ID, run.Run.ID, storage.TaskCompletionInput{
		Summary: "已改写到 b.txt 交付", Evidence: "a.txt 旧文本未找到未执行，已改交付 b.txt", RequestID: "s5-corrected",
		ExpectedRevision: beforeCompletion.Revision,
		CorrectedOperations: []storage.TaskOperationCorrection{{
			RejectedOperationID: rejectedID, RejectedResultRevision: rejectedRev,
			ReplacementOperationID: replacement.ID, ReplacementResultRevision: replacement.ResultRevision,
		}},
		Files: []storage.TaskFileEvidence{proof},
	})
	if err != nil {
		t.Fatalf("RecordCompletion with correctedOperations failed: %v", err)
	}
	afterCompletion, _ := f.tasks.Get(context.Background(), f.conv.ID, item.TaskID)
	f.finishRun(t, run, storage.StatusDone, "", "", &storage.TaskCompletionCheck{
		ID: completion.ID, Revision: afterCompletion.Revision, Invalid: false,
	})

	view, review, err := f.tasks.GetViewWithReview(context.Background(), f.conv.ID, item.TaskID)
	if err != nil || view.Task.State != storage.ConversationTaskCompleted || review.CircuitBreaker != storage.RunFailureNone {
		t.Fatalf("final task/review = %+v / %+v, err=%v", view.Task, review, err)
	}
	var corrected *storage.TaskOperationResolutionFact
	failedCountForA := 0
	for i := range view.Resolutions {
		r := view.Resolutions[i]
		if r.Decision == "corrected" && r.OperationID == rejectedID {
			corrected = &r
		}
		if r.OperationID == rejectedID && r.Decision == "failed" {
			failedCountForA++
		}
	}
	if corrected == nil || corrected.RunID != run.Run.ID || corrected.AttemptID == "" || failedCountForA != 3 {
		t.Fatalf("corrected resolution or attempts missing: %+v", corrected)
	}

	// 差分验证：在真实落库的 Facts 上排除替代成功 outcome，仅由 corrected 决议清零被拒键 A 的 3 次失败。
	baseFacts := storage.TaskOperationReviewFacts{TaskSource: view.Task.Source, CurrentRunID: run.Run.ID}
	for _, op := range view.Operations {
		if op.ID != replacement.ID {
			baseFacts.Operations = append(baseFacts.Operations, op)
		}
	}
	baseFacts.Attempts = view.Attempts
	for _, r := range view.Resolutions {
		if r.OperationID == replacement.ID && r.Decision == string(storage.TaskOperationSucceeded) {
			continue
		}
		if r.Decision == "corrected" {
			continue // 先排除 corrected，证明若无结算仍存在熔断。
		}
		baseFacts.Resolutions = append(baseFacts.Resolutions, r)
	}
	withoutCorrection := workitem.DecideTaskOperationReview(baseFacts)
	if withoutCorrection.CircuitBreaker != storage.RunFailureWriteRejectedRepeated {
		t.Fatalf("baseline without correction must keep write circuit: %+v", withoutCorrection)
	}
	for _, r := range view.Resolutions {
		if r.Decision == "corrected" && r.OperationID == rejectedID {
			baseFacts.Resolutions = append(baseFacts.Resolutions, r)
		}
	}
	withCorrection := workitem.DecideTaskOperationReview(baseFacts)
	if withCorrection.CircuitBreaker != storage.RunFailureNone {
		t.Fatalf("persisted corrected resolution did not clear rejected key: %+v", withCorrection)
	}
}

// S6：GetViewWithReview 单事务快照一致性。
func TestCircuitS6GetViewWithReviewSnapshotConsistency(t *testing.T) {
	f := newCircuitSQLiteFixture(t)
	run := f.prepareRun(t, "一致性", nil)
	item := f.createItem(t, run.Run.ID, "一致性工作项")
	f.runOp(t, run.Run.ID, item.ID, "shell:A", "shell_exec", "", storage.TaskOperationFailed, false, "fail", "")

	view, review, err := f.tasks.GetViewWithReview(context.Background(), f.conv.ID, item.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	freshTask, _ := f.tasks.Get(context.Background(), f.conv.ID, item.TaskID)
	freshOps, _ := f.tasks.ListOperations(context.Background(), f.conv.ID, item.TaskID)
	freshItems, _ := f.tasks.ListItems(context.Background(), f.conv.ID, item.TaskID)
	standalone, err := f.tasks.ReviewOperations(context.Background(), f.conv.ID, item.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if view.Task.Revision != freshTask.Revision || len(view.Operations) != len(freshOps) || len(view.Items) != len(freshItems) || *review != standalone {
		t.Fatalf("GetViewWithReview snapshot mismatch: viewRev=%d freshRev=%d review=%+v standalone=%+v",
			view.Task.Revision, freshTask.Revision, *review, standalone)
	}
}

// S7：0036 之前的旧库（无 attempts 表、resolution 无 run_id/attempt_id）升级到最新 schema 后不猜测归属。
func TestCircuitS7LegacyUpgradeDoesNotGuessAttemptOwnership(t *testing.T) {
	dir := t.TempDir()
	legacyDB, err := sql.Open("sqlite", filepath.Join(dir, "walle.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacyDB.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at DATETIME NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	entries, err := filepath.Glob("migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		var version int
		if _, err := fmt.Sscanf(filepath.Base(entry), "%d_", &version); err != nil {
			t.Fatal(err)
		}
		if version >= 36 {
			continue
		}
		data, err := os.ReadFile(entry)
		script := string(data)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := legacyDB.Exec(script); err != nil {
			t.Fatalf("apply migration %s: %v", entry, err)
		}
		if _, err := legacyDB.Exec(`INSERT INTO schema_migrations (version,applied_at) VALUES (?,CURRENT_TIMESTAMP)`, version); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	if _, err := legacyDB.Exec(`INSERT INTO conversations
		(id,title,model_id,system_prompt,workspace_path,workspace_mode,preset_id,created_at,updated_at,pinned,archived,compare_group_id)
		VALUES ('legacy-conv','旧会话','p::m','','','bound','standard',?,?,0,0,'')`, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := legacyDB.Exec(`INSERT INTO conversation_tasks
		(id,conversation_id,original_message_id,original_run_id,title,objective,source,source_id,state,latest_run_id,created_at,updated_at)
		VALUES ('legacy-task','legacy-conv','legacy-msg','legacy-run','旧任务','旧任务','chat','legacy-run','ready','legacy-run',?,?)`, now, now); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"legacy-1", "legacy-2", "legacy-3"} {
		retryOf := ""
		if i > 0 {
			retryOf = []string{"", "legacy-1", "legacy-2"}[i]
		}
		var retry any
		if retryOf != "" {
			retry = retryOf
		}
		if _, err := legacyDB.Exec(`INSERT INTO conversation_task_operations
			(id,task_id,run_id,operation_key,tool_name,tool_identity,retry_of,status,evidence,created_at,updated_at)
			VALUES (?,?,?,'legacy-key','shell_exec','builtin:shell_exec',?,'failed','exit 1',?,?)`,
			id, "legacy-task", "legacy-run", retry, now, now); err != nil {
			t.Fatalf("insert legacy op %s: %v", id, err)
		}
		if _, err := legacyDB.Exec(`INSERT INTO conversation_task_operation_resolutions
			(operation_id,task_revision,decision,evidence,created_at) VALUES (?,?, 'failed','exit 1',?)`,
			id, 10+i*10, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := legacyDB.Close(); err != nil {
		t.Fatal(err)
	}

	t.Setenv("WALLE_DATA_DIR", dir)
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var attemptCount int
	if err := db.SQL.QueryRow(`SELECT COUNT(*) FROM conversation_task_attempts`).Scan(&attemptCount); err != nil || attemptCount != 0 {
		t.Fatalf("legacy migration fabricated attempts: count=%d err=%v", attemptCount, err)
	}
	policy := circuitSQLitePolicy()
	tasks := storage.NewConversationTaskRepo(db, policy)
	review, err := tasks.ReviewOperations(context.Background(), "legacy-conv", "legacy-task")
	if err != nil || review.CircuitBreaker != storage.RunFailureNone {
		t.Fatalf("unlinked legacy failures guessed onto latest attempt: %+v, err=%v", review, err)
	}
	// 升级后高风险未知（迁移 0039 标记 review_required=1）仍按现有规则阻塞。
	if _, err := db.SQL.Exec(`INSERT INTO conversation_task_operations
		(id,task_id,run_id,operation_key,tool_name,tool_identity,status,evidence,review_required,created_at,updated_at)
		VALUES ('legacy-unknown','legacy-task','legacy-run','deploy-key','mcp__deploy','mcp:deploy','unknown','{}',1,?,?)`, now, now); err != nil {
		t.Fatal(err)
	}
	hard, err := tasks.ReviewOperations(context.Background(), "legacy-conv", "legacy-task")
	if err != nil || !hard.DispatchBlocked || hard.AllowSupplement || hard.CircuitBreaker != storage.RunFailureNone {
		t.Fatalf("legacy review_required unknown not preserved after migration: %+v, err=%v", hard, err)
	}
}

// S8：真实终态失败码白名单与硬失败码在有效/失效候选矩阵下的终态归属。
func TestCircuitS8TerminalFailureWhitelistAndHardCodes(t *testing.T) {
	seedCandidate := func(t *testing.T, f *circuitSQLiteFixture) (*storage.PreparedRunRecord, string) {
		run := f.prepareRun(t, "交付任务", nil)
		item := f.createItem(t, run.Run.ID, "交付工作项")
		f.finishItem(t, run.Run.ID, item.ID)
		current, _ := f.tasks.Get(context.Background(), f.conv.ID, item.TaskID)
		completion, err := f.items.RecordCompletion(context.Background(), f.conv.ID, run.Run.ID, storage.TaskCompletionInput{
			Summary: "交付完成", Evidence: "验证通过", RequestID: "s8-completion", ExpectedRevision: current.Revision,
		})
		if err != nil {
			t.Fatalf("RecordCompletion failed: %v", err)
		}
		return run, completion.ID
	}
	whitelist := []storage.RunFailureCode{
		storage.RunFailureContextWindow, storage.RunFailureContextSummary,
		storage.RunFailureIterationLimit, storage.RunFailureNoProgress,
		storage.RunFailureProviderRateLimit, storage.RunFailureProviderTimeout,
		storage.RunFailureProviderNetwork, storage.RunFailureProviderServer,
	}
	for _, code := range whitelist {
		t.Run("allow/"+string(code), func(t *testing.T) {
			f := newCircuitSQLiteFixture(t)
			run, _ := seedCandidate(t, f)
			f.finishRun(t, run, storage.StatusError, string(code), "", nil)
			storedRun, _ := f.runs.Get(context.Background(), run.Run.ID)
			task, _ := f.tasks.GetByRun(context.Background(), f.conv.ID, run.Run.ID)
			if storedRun.Status != storage.RunFailed || storedRun.FailureCode != string(code) {
				t.Fatalf("Run outcome rewritten: %+v", storedRun)
			}
			if task.State != storage.ConversationTaskCompleted {
				t.Fatalf("whitelist %s blocked task completion: %+v", code, task)
			}
			_, projection := f.recovery(t, task.ID)
			if projection.Kind != workitem.RecoveryNone {
				t.Fatalf("completed task still projects recovery card: %+v", projection)
			}
		})
	}
	hardCodes := []storage.RunFailureCode{
		storage.RunFailureInternal, storage.RunFailureOperationEvidence,
		storage.RunFailureUsagePersistence, storage.RunFailureToolBatchFailed,
	}
	for _, code := range hardCodes {
		t.Run("block/"+string(code), func(t *testing.T) {
			f := newCircuitSQLiteFixture(t)
			run, _ := seedCandidate(t, f)
			f.finishRun(t, run, storage.StatusError, string(code), storage.RunStopTemporaryFailure, nil)
			task, _ := f.tasks.GetByRun(context.Background(), f.conv.ID, run.Run.ID)
			if task.State == storage.ConversationTaskCompleted {
				t.Fatalf("hard failure %s allowed completion: %+v", code, task)
			}
		})
	}
	t.Run("block/invalid-check-and-revision-and-cancelled", func(t *testing.T) {
		f1 := newCircuitSQLiteFixture(t)
		run1, cid1 := seedCandidate(t, f1)
		f1.finishRun(t, run1, storage.StatusError, string(storage.RunFailureContextWindow), "", &storage.TaskCompletionCheck{ID: cid1, Revision: -1, Invalid: true})
		t1, _ := f1.tasks.GetByRun(context.Background(), f1.conv.ID, run1.Run.ID)
		if t1.State == storage.ConversationTaskCompleted {
			t.Fatalf("invalid file/evidence check allowed completion")
		}

		f2 := newCircuitSQLiteFixture(t)
		run2, cid2 := seedCandidate(t, f2)
		current2, _ := f2.tasks.GetByRun(context.Background(), f2.conv.ID, run2.Run.ID)
		f2.finishRun(t, run2, storage.StatusError, string(storage.RunFailureIterationLimit), "", &storage.TaskCompletionCheck{ID: cid2, Revision: current2.Revision + 99, Invalid: false})
		t2, _ := f2.tasks.GetByRun(context.Background(), f2.conv.ID, run2.Run.ID)
		if t2.State == storage.ConversationTaskCompleted {
			t.Fatalf("stale revision check allowed completion")
		}

		f3 := newCircuitSQLiteFixture(t)
		run3, _ := seedCandidate(t, f3)
		f3.finishRun(t, run3, storage.StatusCancelled, string(storage.RunFailureNoProgress), storage.RunStopUserCancelled, nil)
		r3, _ := f3.runs.Get(context.Background(), run3.Run.ID)
		t3, _ := f3.tasks.GetByRun(context.Background(), f3.conv.ID, run3.Run.ID)
		if r3.Status != storage.RunCancelled || t3.State == storage.ConversationTaskCompleted {
			t.Fatalf("cancelled run completed task: run=%+v task=%+v", r3, t3)
		}
	})
	t.Run("block/unresolved-circuit-after-candidate", func(t *testing.T) {
		f := newCircuitSQLiteFixture(t)
		run, _ := seedCandidate(t, f)
		// 候选已提交后，模型又做了 3 次同键无进展失败才收尾；终态复核必须阻止完成。
		for i := 0; i < 3; i++ {
			f.runOp(t, run.Run.ID, "", "shell:late-fail", "shell_exec", "", storage.TaskOperationFailed, false, "exit 1", "")
		}
		f.finishRun(t, run, storage.StatusDone, "", "", nil)
		storedRun, _ := f.runs.Get(context.Background(), run.Run.ID)
		task, _ := f.tasks.GetByRun(context.Background(), f.conv.ID, run.Run.ID)
		if task.State != storage.ConversationTaskReady || task.StopReason != storage.RunStopNoProgress ||
			storedRun.Status != storage.RunDone || storedRun.FailureCode != "" {
			t.Fatalf("unresolved circuit after candidate state = task:%+v run:%+v", task, storedRun)
		}
	})
}
