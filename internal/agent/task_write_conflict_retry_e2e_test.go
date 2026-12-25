package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/tools/builtin"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// 端到端复现真实死锁场景：写冲突拒绝（工作项已完成导致 work_item_id 为空、review_required=false）经用户授权
// retry_authorized 后，新 Run 用相同 file_write 参数自动携带 RetryOf 完成写入并成功提交 TaskComplete。
func TestFileWriteConflictAuthorizedRetryEndToEndCompletesTask(t *testing.T) {
	phase := 1
	phaseTurn := 0
	var h *autoTaskHarness
	var boundWorkspace string
	var completeToolText string
	conflictArgs := `{"path":"a.txt","content":"confirmed-target-content"}`

	m := &circuitE2EModel{}
	m.script = func(ctx context.Context, _ int, msgs []*schema.Message) (*schema.Message, error) {
		rc, ok := tools.RunContextFrom(ctx)
		if !ok {
			return nil, fmt.Errorf("missing run context")
		}
		phaseTurn++
		turn := phaseTurn
		if phase == 1 {
			switch turn {
			case 1:
				return autoTaskToolCall("create", "TaskCreate", `{"subject":"编辑冲突目标"}`), nil
			case 2, 3:
				items, err := h.tasks.List(ctx, rc.RunID)
				if err != nil || len(items) != 1 {
					return nil, fmt.Errorf("items = %+v, err=%v", items, err)
				}
				status := storage.WorkItemInProgress
				if turn == 3 {
					status = storage.WorkItemCompleted
				}
				return itemStatusCall(fmt.Sprintf("status-%d", turn), items[0].ID, status), nil
			case 4:
				return autoTaskToolCall("baseline-write", "file_write", `{"path":"a.txt","content":"first-managed-write"}`), nil
			case 5:
				// 模拟用户在智能体写入后于外部直接修改了文件。
				if err := os.WriteFile(filepath.Join(boundWorkspace, "a.txt"), []byte("external-user-edit"), 0o644); err != nil {
					return nil, err
				}
				return autoTaskToolCall("conflict-write", "file_write", conflictArgs), nil
			default:
				return schema.AssistantMessage("文件被外部修改，等待确认。", nil), nil
			}
		}
		switch turn {
		case 1:
			return autoTaskToolCall("retry-original", "file_write", conflictArgs), nil
		case 2:
			if last := lastCircuitToolText(msgs); strings.Contains(last, "[操作未重复执行]") || strings.Contains(last, "[工具调用已拒绝]") {
				return nil, fmt.Errorf("authorized retry was not admitted: %q", last)
			}
			return autoTaskToolCall("complete", "TaskComplete", `{"summary":"冲突重试已交付","evidence":"按用户确认版本成功写入 a.txt"}`), nil
		default:
			completeToolText = lastCircuitToolText(msgs)
			return schema.AssistantMessage("已完成。", nil), nil
		}
	}

	h = newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) { return m, nil }
	})
	boundWorkspace = bindCircuitWorkspace(t, h)
	if err := os.WriteFile(filepath.Join(boundWorkspace, "a.txt"), []byte("original-base"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeTool, err := builtin.NewFileWriteWithRecorder(boundWorkspace, func(context.Context, *storage.RunFile) error { return nil }, func(string) (string, error) { return "snapshot", nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := h.registry.Register(tools.Entry{
		Name: "file_write", Identity: "builtin:file_write", Tool: writeTool, Risk: tools.RiskLow, Effect: tools.EffectReported,
	}); err != nil {
		t.Fatal(err)
	}
	h.preset.Tools = append(h.preset.Tools, "file_write")

	runner := NewDesktopChatRunner(h.engine)
	_, _, done1, err := runner.Run(t.Context(), h.conversation.ID, "更新目标文件", "p::m", h.preset.ID, RunOptions{
		Workspace: boundWorkspace, WorkspaceBound: true, WorkspaceMode: storage.WorkspaceBound,
	})
	if err != nil {
		t.Fatal(err)
	}
	if r1 := waitAutoTaskResult(t, done1); r1.Status != storage.StatusDone || r1.Err != nil {
		t.Fatalf("run1 result = %+v", r1)
	}

	task1 := onlyAutoTask(t, h)
	ops, err := h.taskRepo.ListOperations(t.Context(), h.conversation.ID, task1.ID)
	if err != nil {
		t.Fatal(err)
	}
	conflictOpID := ""
	for _, op := range ops {
		if op.ToolName == "file_write" && op.Status == storage.TaskOperationFailed && op.ConflictVersion != "" {
			conflictOpID = op.ID
			if op.ReviewRequired {
				t.Fatalf("file_write conflict unexpectedly has review_required=true: %+v", op)
			}
		}
	}
	if conflictOpID == "" {
		t.Fatalf("expected write-conflict failed operation, got %+v", ops)
	}
	if disk, err := os.ReadFile(filepath.Join(boundWorkspace, "a.txt")); err != nil || string(disk) != "external-user-edit" {
		t.Fatalf("conflict must not modify external file, got %q err=%v", disk, err)
	}

	if _, err := h.taskRepo.ResolveOperation(t.Context(), storage.ResolveTaskOperationInput{
		ConversationID: h.conversation.ID, TaskID: task1.ID, OperationID: conflictOpID,
		ExpectedRevision: task1.Revision, Decision: "retry_authorized", Evidence: "用户确认允许按此版本重试一次",
	}); err != nil {
		t.Fatalf("ResolveOperation retry_authorized: %v", err)
	}
	freshList, err := h.taskRepo.List(t.Context(), h.conversation.ID)
	if err != nil || len(freshList) != 1 {
		t.Fatalf("fresh task list = %+v, err=%v", freshList, err)
	}

	phase = 2
	phaseTurn = 0
	_, _, done2, err := runner.Run(t.Context(), h.conversation.ID, "按已确认版本重试并完成", "p::m", h.preset.ID, RunOptions{
		Workspace: boundWorkspace, WorkspaceBound: true, WorkspaceMode: storage.WorkspaceBound,
		TaskContinuation: &RunTaskContinuation{
			TaskID: freshList[0].ID, ExpectedRevision: freshList[0].Revision,
			RequestID: "e2e-conflict-retry", Action: storage.TaskContinuationActionContinue,
		},
	})
	if err != nil {
		t.Fatalf("start run2: %v", err)
	}
	if r2 := waitAutoTaskResult(t, done2); r2.Status != storage.StatusDone || r2.Err != nil {
		t.Fatalf("run2 result = %+v", r2)
	}
	if !strings.Contains(completeToolText, `"completion"`) {
		t.Fatalf("TaskComplete was not accepted in run2: %q", completeToolText)
	}
	if disk, err := os.ReadFile(filepath.Join(boundWorkspace, "a.txt")); err != nil || string(disk) != "confirmed-target-content" {
		t.Fatalf("disk content after retry = %q, err=%v", disk, err)
	}
	finalTask := onlyAutoTask(t, h)
	if finalTask.State != storage.ConversationTaskCompleted {
		t.Fatalf("final task state = %+v, want completed", finalTask)
	}
	finalOps, err := h.taskRepo.ListOperations(t.Context(), h.conversation.ID, finalTask.ID)
	if err != nil {
		t.Fatal(err)
	}
	consumed := false
	for _, op := range finalOps {
		if op.RetryOf == conflictOpID && op.Status == storage.TaskOperationSucceeded {
			consumed = true
		}
	}
	if !consumed {
		t.Fatalf("original conflict retry authorization was not consumed by a succeeded retry: %+v", finalOps)
	}
	review, err := h.taskRepo.ReviewOperations(t.Context(), h.conversation.ID, finalTask.ID)
	if err != nil || review.Blocker != "" {
		t.Fatalf("final operation review = %+v, err=%v", review, err)
	}
}
