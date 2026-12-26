package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"walle-agent/internal/storage"

	"github.com/cloudwego/eino/schema"
)

func TestTaskCompleteIgnoresDeletedInternalStagingArtifact(t *testing.T) {
	var h *autoTaskHarness
	h, workspace := setupDriftCompletionHarness(t, func(h *autoTaskHarness, _ context.Context, turn int) (*schema.Message, error) {
		switch turn {
		case 1:
			return autoTaskToolCall("write-stage", "file_write", `{"path":".walle-stage.patch","content":"staged changes"}`), nil
		case 2:
			if err := os.Remove(filepath.Join(h.conversation.WorkspacePath, ".walle-stage.patch")); err != nil {
				return nil, err
			}
			return autoTaskToolCall("complete", "TaskComplete", `{"summary":"提交已完成","evidence":"临时补丁已清理，交付通过 Git 提交"}`), nil
		default:
			return schema.AssistantMessage("已完成", nil), nil
		}
	})

	_, _, done, err := h.engine.RunWithPresetAndOptions(t.Context(), h.conversation.ID, "提交变更并完成", "p::m", h.preset, RunOptions{Workspace: workspace})
	if err != nil {
		t.Fatal(err)
	}
	if result := waitAutoTaskResult(t, done); result.Status != storage.StatusDone || result.Err != nil {
		t.Fatalf("result = %+v", result)
	}
	task := onlyAutoTask(t, h)
	if task.State != storage.ConversationTaskCompleted {
		t.Fatalf("task = %+v, want completed after internal staging cleanup", task)
	}
	view, err := h.taskRepo.GetView(t.Context(), h.conversation.ID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Operations) != 1 || view.Operations[0].ToolName != "file_write" || view.Operations[0].Status != storage.TaskOperationSucceeded {
		t.Fatalf("internal artifact operation audit = %+v, want one successful file_write", view.Operations)
	}
	completion, err := h.taskRepo.GetCompletion(t.Context(), h.conversation.ID, task.ID, task.LatestRunID)
	if err != nil {
		t.Fatal(err)
	}
	if completion == nil || len(completion.Files) != 0 {
		t.Fatalf("completion = %+v, want no internal artifact evidence", completion)
	}
}
