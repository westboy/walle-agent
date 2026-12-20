package agent

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"
)

type operationReviewChatModel struct {
	autoTaskModel
	inputs [][]*schema.Message
}

func (m *operationReviewChatModel) Generate(ctx context.Context, messages []*schema.Message, options ...model.Option) (*schema.Message, error) {
	m.inputs = append(m.inputs, append([]*schema.Message(nil), messages...))
	return m.autoTaskModel.Generate(ctx, messages, options...)
}

func (m *operationReviewChatModel) Stream(ctx context.Context, messages []*schema.Message, options ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	m.inputs = append(m.inputs, append([]*schema.Message(nil), messages...))
	return m.autoTaskModel.Stream(ctx, messages, options...)
}

func (m *operationReviewChatModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func (m *operationReviewChatModel) sawText(text string) bool {
	if len(m.inputs) == 0 {
		return false
	}
	for _, message := range m.inputs[len(m.inputs)-1] {
		if message != nil && strings.Contains(message.Content, text) {
			return true
		}
	}
	return false
}

func TestTaskOperationFailureReturnsCorrectionHintAndRunRecovers(t *testing.T) {
	var h *autoTaskHarness
	var failures atomic.Int32
	modelInstance := &operationReviewChatModel{}
	modelInstance.script = func(ctx context.Context, turn int) (*schema.Message, error) {
		switch turn {
		case 1:
			return autoTaskToolCall("create", "TaskCreate", `{"subject":"failure recovery"}`), nil
		case 2:
			return autoTaskToolCall("fail", "fail_probe", `{}`), nil
		case 3:
			if !modelInstance.sawText("工具执行失败") {
				return nil, fmt.Errorf("first failure correction notice missing from model input")
			}
			return autoTaskToolCall("corrected", "fail_probe", `{}`), nil
		default:
			return schema.AssistantMessage("done", nil), nil
		}
	}
	h = newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) { return modelInstance, nil }
	})
	failProbe, err := utils.InferTool("fail_probe", "business failure then corrected success", func(ctx context.Context, _ struct{}) (string, error) {
		if failures.Add(1) == 1 {
			tools.ReportToolEffect(ctx, storage.TaskOperationFailed, tools.EffectEvidence{Summary: "预期业务失败"})
			return "failed", nil
		}
		tools.ReportToolEffect(ctx, storage.TaskOperationSucceeded, tools.EffectEvidence{Summary: "修正后成功"})
		return "corrected", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.registry.Register(tools.Entry{Name: "fail_probe", Tool: failProbe, Risk: tools.RiskLow, Effect: tools.EffectReported}); err != nil {
		t.Fatal(err)
	}
	h.preset.Tools = append(h.preset.Tools, "fail_probe", "query_probe")
	options := RunOptions{taskAutoContinue: true, maxIterations: 20}
	_, _, done, err := NewDesktopChatRunner(h.engine).Run(t.Context(), h.conversation.ID, "首次失败后应显示修正提示并恢复执行", "p::m", h.preset.ID, options)
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	if result.Status != storage.StatusDone {
		t.Fatalf("result = %+v", result)
	}
	if modelInstance.turn != 5 {
		t.Fatalf("model turns = %d, want 5", modelInstance.turn)
	}
	if got := failures.Load(); got != 2 {
		t.Fatalf("attempts = %d, want 2 (first failure, corrected success)", got)
	}
	tasks, err := h.taskRepo.List(t.Context(), h.conversation.ID, true)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks = %+v, err = %v", tasks, err)
	}
	review, err := h.taskRepo.ReviewOperations(t.Context(), h.conversation.ID, tasks[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if review.CircuitBreaker != storage.RunFailureNone {
		t.Fatalf("review after successful retry = %+v", review)
	}
}
