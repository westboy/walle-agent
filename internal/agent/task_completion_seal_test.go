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

	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"
)

func TestTaskCompleteSealsLaterSideEffectsInSameRun(t *testing.T) {
	h, workspace := setupDriftCompletionHarness(t, func(_ *autoTaskHarness, _ context.Context, turn int) (*schema.Message, error) {
		switch turn {
		case 1:
			return autoTaskToolCall("write-before-complete", "file_write", `{"path":"result.txt","content":"sealed result"}`), nil
		case 2:
			return autoTaskToolCall("read-before-complete", "file_read", `{"path":"result.txt"}`), nil
		case 3:
			return autoTaskToolCall("complete", "TaskComplete", `{"summary":"结果已写入并核验","evidence":"result.txt 内容已读取确认"}`), nil
		case 4:
			return autoTaskToolCall("write-after-complete", "file_write", `{"path":"result.txt","content":"must not be written"}`), nil
		case 5:
			return autoTaskToolCall("read-after-complete", "file_read", `{"path":"result.txt"}`), nil
		default:
			return schema.AssistantMessage("已完成并核对", nil), nil
		}
	})

	_, _, done, err := h.engine.RunWithPresetAndOptions(t.Context(), h.conversation.ID, "写入结果并在完成后尝试修改", "p::m", h.preset, RunOptions{Workspace: workspace, maxIterations: 8})
	if err != nil {
		t.Fatal(err)
	}
	if result := waitAutoTaskResult(t, done); result.Status != storage.StatusDone || result.Err != nil {
		t.Fatalf("result = %+v", result)
	}
	content, err := os.ReadFile(filepath.Join(workspace, "result.txt"))
	if err != nil || string(content) != "sealed result" {
		t.Fatalf("post-completion write was not sealed: content=%q, err=%v", content, err)
	}
	task := onlyAutoTask(t, h)
	if task.State != storage.ConversationTaskCompleted {
		t.Fatalf("task state = %s, want completed: %+v", task.State, task)
	}
	view, err := h.taskRepo.GetView(t.Context(), h.conversation.ID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	writes := 0
	for _, operation := range view.Operations {
		if operation.ToolName == "file_write" {
			writes++
		}
	}
	if writes != 1 {
		t.Fatalf("file_write operations = %d, want only the pre-completion write: %+v", writes, view.Operations)
	}
	completion, err := h.taskRepo.GetCompletion(t.Context(), h.conversation.ID, task.ID, view.Task.LatestRunID)
	if err != nil || completion == nil || len(completion.Files) != 1 || completion.Files[0].Path != "result.txt" {
		t.Fatalf("completion = %+v, err = %v", completion, err)
	}
}

func TestRejectedTaskCompleteDoesNotSealLaterEffects(t *testing.T) {
	h, workspace := setupDriftCompletionHarness(t, func(h *autoTaskHarness, ctx context.Context, turn int) (*schema.Message, error) {
		switch turn {
		case 1:
			return autoTaskToolCall("create", "TaskCreate", `{"subject":"完成后提交"}`), nil
		case 2:
			return autoTaskToolCall("complete-too-early", "TaskComplete", `{"summary":"尚未完成","evidence":"工作项仍待处理"}`), nil
		case 3:
			return autoTaskToolCall("write-after-rejection", "file_write", `{"path":"result.txt","content":"written after rejected completion"}`), nil
		case 4:
			view, err := h.taskRepo.GetView(ctx, h.conversation.ID, onlyAutoTask(t, h).ID)
			if err != nil {
				return nil, err
			}
			return autoTaskToolCall("finish-item", "TaskUpdate", fmt.Sprintf(`{"taskId":%q,"status":"completed"}`, view.Items[0].ID)), nil
		case 5:
			return autoTaskToolCall("read", "file_read", `{"path":"result.txt"}`), nil
		case 6:
			return autoTaskToolCall("complete", "TaskComplete", `{"summary":"工作项已完成","evidence":"result.txt 已写入并读取"}`), nil
		default:
			return schema.AssistantMessage("已完成", nil), nil
		}
	})

	_, _, done, err := h.engine.RunWithPresetAndOptions(t.Context(), h.conversation.ID, "失败完成后继续执行", "p::m", h.preset, RunOptions{Workspace: workspace, maxIterations: 9})
	if err != nil {
		t.Fatal(err)
	}
	if result := waitAutoTaskResult(t, done); result.Status != storage.StatusDone || result.Err != nil {
		t.Fatalf("result = %+v", result)
	}
	content, err := os.ReadFile(filepath.Join(workspace, "result.txt"))
	if err != nil || string(content) != "written after rejected completion" {
		t.Fatalf("rejected completion sealed later effects: content=%q, err=%v", content, err)
	}
	task := onlyAutoTask(t, h)
	if task.State != storage.ConversationTaskCompleted {
		t.Fatalf("task state = %s, want completed: %+v", task.State, task)
	}
	view, err := h.taskRepo.GetView(t.Context(), h.conversation.ID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	writes := 0
	for _, operation := range view.Operations {
		if operation.ToolName == "file_write" {
			writes++
		}
	}
	if writes != 1 {
		t.Fatalf("file_write operations = %d, want one write after rejected completion: %+v", writes, view.Operations)
	}
}

func TestTaskCompleteRejectedWhileEffectInFlightCanBeResubmitted(t *testing.T) {
	var nestedCompletionOutput string
	h, _ := setupDriftCompletionHarness(t, func(h *autoTaskHarness, ctx context.Context, turn int) (*schema.Message, error) {
		switch turn {
		case 1:
			return autoTaskToolCall("effect", "complete_during_effect", `{}`), nil
		case 2:
			return autoTaskToolCall("create", "TaskCreate", `{"subject":"在途完成后重试"}`), nil
		case 3:
			view, err := h.taskRepo.GetView(ctx, h.conversation.ID, onlyAutoTask(t, h).ID)
			if err != nil {
				return nil, err
			}
			return autoTaskToolCall("finish-item", "TaskUpdate", fmt.Sprintf(`{"taskId":%q,"status":"completed"}`, view.Items[0].ID)), nil
		case 4:
			return autoTaskToolCall("complete", "TaskComplete", `{"summary":"在途副作用已收尾","evidence":"工作项已完成"}`), nil
		default:
			return schema.AssistantMessage("已完成", nil), nil
		}
	})
	probe, err := utils.InferTool("complete_during_effect", "在副作用内尝试完成", func(ctx context.Context, _ struct{}) (string, error) {
		rc, ok := tools.RunContextFrom(ctx)
		if !ok || rc == nil || rc.InvokeTool == nil {
			return "", fmt.Errorf("missing tool invocation context")
		}
		var invokeErr error
		nestedCompletionOutput, invokeErr = rc.InvokeTool(ctx, "TaskComplete", `{"summary":"过早完成","evidence":"副作用仍在执行"}`)
		if invokeErr != nil {
			return "", invokeErr
		}
		tools.ReportToolEffect(ctx, storage.TaskOperationSucceeded, tools.EffectEvidence{Summary: "在途副作用已收尾"})
		return "effect completed", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.registry.Register(tools.Entry{Name: "complete_during_effect", Tool: probe, Risk: tools.RiskLow, Effect: tools.EffectReported}); err != nil {
		t.Fatal(err)
	}
	h.preset.Tools = append(h.preset.Tools, "complete_during_effect")

	_, _, done, err := h.engine.RunWithPresetAndOptions(t.Context(), h.conversation.ID, "在途完成重试", "p::m", h.preset, RunOptions{maxIterations: 8})
	if err != nil {
		t.Fatal(err)
	}
	if result := waitAutoTaskResult(t, done); result.Status != storage.StatusDone || result.Err != nil {
		t.Fatalf("result = %+v", result)
	}
	if !strings.Contains(nestedCompletionOutput, "仍有工具正在执行") {
		t.Fatalf("nested completion was not rejected for in-flight effect: %q", nestedCompletionOutput)
	}
	if task := onlyAutoTask(t, h); task.State != storage.ConversationTaskCompleted {
		t.Fatalf("task state = %s, want completed after resubmission: %+v", task.State, task)
	}
}
