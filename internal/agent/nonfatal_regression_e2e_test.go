package agent

import (
	"context"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"walle-agent/internal/plan"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"
)

type inputAwareScriptModel struct {
	mu     sync.Mutex
	turn   int
	script func(context.Context, int, []*schema.Message) (*schema.Message, error)
}

func (m *inputAwareScriptModel) Generate(ctx context.Context, in []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.mu.Lock()
	m.turn++
	turn := m.turn
	m.mu.Unlock()
	return m.script(ctx, turn, in)
}

func (m *inputAwareScriptModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{msg}), nil
}

func (m *inputAwareScriptModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

// TestInvalidJSONToolArgsDoNotAbortRunOrCreateOperation 锁定 O3：
// 模型生成的非法 JSON 参数只在守卫内拦下该次调用（内层工具零执行、不登记 BeginOperation 账本行），
// 以非致命说明交回模型；同批合法只读调用照常执行，整轮 Run 最终以 done 完成而非 tool_batch_failed/operation_evidence。
func TestInvalidJSONToolArgsDoNotAbortRunOrCreateOperation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		progress bool
	}{{"legacy_stream", false}, {"ordered_progress", true}} {
		t.Run(tc.name, func(t *testing.T) {
			var badCalls, goodCalls atomic.Int32
			badTool, err := utils.InferTool("probe_invalid_json", "count bad inner calls", func(context.Context, map[string]any) (string, error) {
				badCalls.Add(1)
				return "BAD_EXECUTED", nil
			})
			if err != nil {
				t.Fatal(err)
			}
			goodTool, err := utils.InferTool("probe_good_call", "count good inner calls", func(ctx context.Context, _ struct{}) (string, error) {
				goodCalls.Add(1)
				tools.ReportToolEffect(ctx, storage.TaskOperationSucceeded, tools.EffectEvidence{Summary: "只读核对完成"})
				return "GOOD_OK", nil
			})
			if err != nil {
				t.Fatal(err)
			}
			var sawBadFeedback atomic.Bool
			scriptModel := &inputAwareScriptModel{script: func(_ context.Context, turn int, in []*schema.Message) (*schema.Message, error) {
				if turn == 1 {
					return schema.AssistantMessage("并行发起两个调用。", []schema.ToolCall{
						{ID: "call-bad-json", Type: "function", Function: schema.FunctionCall{Name: "probe_invalid_json", Arguments: `{"value":`}},
						{ID: "call-good", Type: "function", Function: schema.FunctionCall{Name: "probe_good_call", Arguments: `{}`}},
					}), nil
				}
				for _, msg := range in {
					if msg.Role == schema.Tool && msg.ToolCallID == "call-bad-json" {
						if strings.Contains(msg.Content, "未执行") || strings.Contains(msg.Content, "JSON") {
							sawBadFeedback.Store(true)
						}
					}
				}
				return schema.AssistantMessage("核对完成，未执行无效参数调用。", nil), nil
			}}

			h := newAutoTaskHarnessWithProgress(t, func() func(string, string) (model.ToolCallingChatModel, error) {
				return func(string, string) (model.ToolCallingChatModel, error) { return scriptModel, nil }
			}, tc.progress)
			for _, entry := range []tools.Entry{
				{Name: "probe_invalid_json", Tool: badTool, Risk: tools.RiskLow, Effect: tools.EffectReported},
				{Name: "probe_good_call", Tool: goodTool, Risk: tools.RiskLow, Effect: tools.EffectNone},
			} {
				if err := h.registry.Register(entry); err != nil {
					t.Fatal(err)
				}
				h.preset.Tools = append(h.preset.Tools, entry.Name)
			}

			ctx := context.Background()
			_, assistant, done, err := h.engine.RunWithPresetAndOptions(ctx, h.conversation.ID, "核对参数健壮性", MakeModelRef("p", "m"), h.preset, RunOptions{})
			if err != nil {
				t.Fatal(err)
			}
			result := waitAutoTaskResult(t, done)
			if result.Status != storage.StatusDone || result.Err != nil || result.FailureCode != "" {
				t.Fatalf("run must finish done without tool_batch_failed/operation_evidence: %+v", result)
			}
			if badCalls.Load() != 0 {
				t.Fatalf("invalid JSON tool body executed %d times, want 0", badCalls.Load())
			}
			if goodCalls.Load() != 1 {
				t.Fatalf("same-batch valid call executed %d times, want 1", goodCalls.Load())
			}
			if !sawBadFeedback.Load() {
				t.Fatal("model did not receive non-fatal corrective feedback for invalid JSON call")
			}
			run, err := h.runRepo.Get(ctx, assistant.RunID)
			if err != nil || run.Status != storage.RunDone || run.FailureCode != "" {
				t.Fatalf("persisted run = %+v, err=%v", run, err)
			}
			var opCount int
			if err := h.db.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM conversation_task_operations WHERE run_id = ? AND tool_name = ?`,
				run.ID, "probe_invalid_json").Scan(&opCount); err != nil {
				t.Fatal(err)
			}
			if opCount != 0 {
				t.Fatalf("invalid JSON call produced %d operation ledger rows, want 0", opCount)
			}
		})
	}
}

// TestFinalizationWorkspaceIdentityChangeKeepsRunDoneAndTaskScopeReview 锁定终态发现主工作区目录身份真实替换时（§5.7）：
// Run 已真实跑完，保持 status=done、空 failure_code、空 stop_reason；只有任务进 needs_review/scope_changed，且已验证基线不被清除。
func TestFinalizationWorkspaceIdentityChangeKeepsRunDoneAndTaskScopeReview(t *testing.T) {
	fixture := newFinalizationCaptureFixture(t)
	originalID, err := TaskWorkspaceIdentity(fixture.workspace)
	if err != nil || originalID == "" {
		t.Fatalf("original workspace identity = %q, %v", originalID, err)
	}
	movedDir := fixture.workspace + "-moved-aside"
	t.Cleanup(func() { _ = os.RemoveAll(movedDir) })
	var recreatedID string
	var recreateErr error

	result, run, task, checkpoint := fixture.run(t,
		func(ctx context.Context, workspacePath string, paths []string) (*plan.Baseline, error) {
			return plan.CapturePaths(ctx, workspacePath, paths)
		},
		func(_ context.Context, turn int) (*schema.Message, error) {
			if turn == 1 {
				if err := os.Rename(fixture.workspace, movedDir); err != nil {
					recreateErr = err
				} else if err := os.MkdirAll(fixture.workspace, 0o755); err != nil {
					recreateErr = err
				} else {
					recreatedID, recreateErr = TaskWorkspaceIdentity(fixture.workspace)
				}
			}
			return schema.AssistantMessage("本轮结束。", nil), nil
		},
	)
	if recreateErr != nil || recreatedID == "" || recreatedID == originalID {
		t.Fatalf("test failed to replace workspace directory identity: id=%q original=%q err=%v", recreatedID, originalID, recreateErr)
	}
	if result.Status != storage.StatusDone || result.Err != nil || result.FailureCode != "" {
		t.Fatalf("run result must stay done despite scope change at finalization: %+v", result)
	}
	if run.Status != storage.RunDone || run.FailureCode != "" || run.StopReason != "" || run.FailurePhase != "" {
		t.Fatalf("persisted run must keep done with empty failure/stop fields: %+v", run)
	}
	if task.State != storage.ConversationTaskNeedsReview || task.StopReason != storage.RunStopScopeChanged {
		t.Fatalf("task must enter needs_review/scope_changed without rewriting run: %+v", task)
	}
	if task.CheckpointID != checkpoint.ID {
		t.Fatalf("task checkpoint not recorded: task=%s checkpoint=%s", task.CheckpointID, checkpoint.ID)
	}
	if checkpoint.BaselineDigest != fixture.baselineDigest || checkpoint.BaselineJSON != fixture.baselineJSON {
		t.Fatalf("verified baseline was cleared or changed: got %s want %s", checkpoint.BaselineDigest, fixture.baselineDigest)
	}
}
