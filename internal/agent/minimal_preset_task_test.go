package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/tools/builtin"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

func TestMinimalPresetCanCompleteFileDeliveryTask(t *testing.T) {
	var h *autoTaskHarness
	h = newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			return &autoTaskModel{script: func(ctx context.Context, turn int) (*schema.Message, error) {
				switch turn {
				case 1:
					return autoTaskToolCall("create", "TaskCreate", `{"subject":"写入并核验结果文件"}`), nil
				case 2:
					return autoTaskToolCall("write", "file_write", `{"path":"result.txt","content":"minimal task complete"}`), nil
				case 3:
					view, err := h.taskRepo.GetView(ctx, h.conversation.ID, onlyAutoTask(t, h).ID)
					if err != nil {
						return nil, err
					}
					return autoTaskToolCall("finish-item", "TaskUpdate", fmt.Sprintf(`{"taskId":%q,"status":"completed"}`, view.Items[0].ID)), nil
				case 4:
					return autoTaskToolCall("complete", "TaskComplete", `{"summary":"结果文件已写入并核验","evidence":"result.txt 内容为 minimal task complete"}`), nil
				default:
					return schema.AssistantMessage("任务已完成。", nil), nil
				}
			}}, nil
		}
	})

	workspace := t.TempDir()
	read, err := builtin.NewFileRead(workspace)
	if err != nil {
		t.Fatal(err)
	}
	write, err := builtin.NewFileWrite(workspace)
	if err != nil {
		t.Fatal(err)
	}
	shell, err := builtin.NewShellExec(workspace)
	if err != nil {
		t.Fatal(err)
	}
	get, err := builtin.NewTaskGet(h.tasks)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []tools.Entry{
		{Name: "file_read", Tool: read, Risk: tools.RiskLow, Effect: tools.EffectNone},
		// 本用例验证预设工具契约；文件写入的审批策略另由既有测试覆盖。
		{Name: "file_write", Tool: write, Risk: tools.RiskLow, Effect: tools.EffectReported},
		{Name: "shell_exec", Tool: shell, Risk: tools.RiskLow, Effect: tools.EffectReported},
		{Name: "TaskGet", Tool: get, Risk: tools.RiskLow, Effect: tools.EffectNone},
	} {
		if err := h.registry.Register(entry); err != nil {
			t.Fatal(err)
		}
	}

	preset, ok := FindBuiltinPreset("minimal")
	if !ok {
		t.Fatal("minimal preset not found")
	}
	// 本用例验证预设工具契约；审批策略另由既有测试覆盖。
	preset.PermissionMode = tools.PermAuto
	_, _, done, err := h.engine.RunWithPresetAndOptions(t.Context(), h.conversation.ID, "写入结果并完成任务", MakeModelRef("p", "m"), preset, RunOptions{Workspace: workspace, maxIterations: 8})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.Status != storage.StatusDone || result.Err != nil || result.StopReason != "" {
		t.Fatalf("result = %+v", result)
	}
	task := onlyAutoTask(t, h)
	if task.State != storage.ConversationTaskCompleted {
		t.Fatalf("minimal preset task did not complete: %+v", task)
	}
	content, err := os.ReadFile(filepath.Join(workspace, "result.txt"))
	if err != nil || string(content) != "minimal task complete" {
		t.Fatalf("delivery file = %q, err = %v", content, err)
	}
}
