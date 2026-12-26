package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/workitem"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func TestOperationEvidenceFailureStopsWithoutContinuation(t *testing.T) {
	var factories atomic.Int32
	var invoked atomic.Int32
	h := newAutoTaskHarnessWithProgress(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			factories.Add(1)
			return &autoTaskModel{script: func(_ context.Context, turn int) (*schema.Message, error) {
				switch turn {
				case 1:
					return autoTaskToolCall("create", "TaskCreate", `{"subject":"验证操作证据失败"}`), nil
				case 2:
					return autoTaskToolCall("shell-evidence", "shell_exec", `{}`), nil
				default:
					return nil, errors.New("unexpected model request after operation evidence failure")
				}
			}}, nil
		}
	}, true)
	workspace := t.TempDir()
	core, logs := observer.New(zap.DebugLevel)
	h.engine.logger = zap.New(core)
	if _, err := h.db.SQL.Exec(`UPDATE conversations SET workspace_mode = ?, workspace_path = ? WHERE id = ?`, storage.WorkspaceBound, workspace, h.conversation.ID); err != nil {
		t.Fatal(err)
	}
	h.conversation.WorkspaceMode, h.conversation.WorkspacePath = storage.WorkspaceBound, workspace
	shell, err := utils.InferTool("shell_exec", "operation evidence failure fixture", func(ctx context.Context, _ struct{}) (string, error) {
		invoked.Add(1)
		tools.ReportToolEffect(ctx, storage.TaskOperationSucceeded, tools.EffectEvidence{Summary: "不应执行"})
		return "unexpected execution", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.registry.Register(tools.Entry{Name: "shell_exec", Identity: "builtin:shell_exec", Tool: shell, Risk: tools.RiskLow, Effect: tools.EffectReported}); err != nil {
		t.Fatal(err)
	}
	h.preset.Tools = append(h.preset.Tools, "shell_exec")
	if _, err := h.db.SQL.Exec(`CREATE TRIGGER fail_shell_operation_evidence BEFORE INSERT ON conversation_task_operations
		WHEN NEW.tool_name = 'shell_exec'
		BEGIN SELECT RAISE(ABORT, 'injected operation evidence failure'); END`); err != nil {
		t.Fatal(err)
	}
	changes, unsubscribe := h.bus.Subscribe("chat:event")
	defer unsubscribe()
	_, assistant, done, err := h.engine.RunWithPresetAndOptions(t.Context(), h.conversation.ID, "执行 Shell", "p::m", h.preset, RunOptions{Workspace: workspace})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.Status != storage.StatusError || result.FailureCode != storage.RunFailureOperationEvidenceNotStarted || !errors.Is(result.Err, tools.ErrOperationEvidence) {
		t.Fatalf("result = %+v", result)
	}
	if invoked.Load() != 0 || factories.Load() != 1 {
		t.Fatalf("operation evidence failure executed or retried: invoked=%d factories=%d", invoked.Load(), factories.Load())
	}
	var toolFields map[string]any
	for _, row := range logs.FilterMessage("tool.finished").All() {
		fields := row.ContextMap()
		if fields["operation_stage"] == tools.OperationEvidenceRegister {
			toolFields = fields
			break
		}
	}
	if toolFields == nil || toolFields["sqlite_code"] == nil || !strings.Contains(fmt.Sprint(toolFields["error"]), "injected operation evidence failure") {
		t.Fatalf("tool diagnostics = %+v", logs.All())
	}
	if !strings.Contains(fmt.Sprint(logs.All()), "injected operation evidence failure") {
		t.Fatal("raw storage cause missing from local logs")
	}
	runs, err := h.runRepo.ListByConversation(t.Context(), h.conversation.ID)
	if err != nil || len(runs) != 1 || runs[0].ID != assistant.RunID {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}
	run := runs[0]
	if run.FailureCode != string(storage.RunFailureOperationEvidenceNotStarted) || run.FailurePhase != "adk.event" || run.StopReason != storage.RunStopTemporaryFailure {
		t.Fatalf("persisted run = %+v", run)
	}
	if strings.Contains(run.FailureReason+result.PublicError().Error(), "injected operation evidence failure") {
		t.Fatal("raw storage cause leaked into public diagnostics")
	}
	task := onlyAutoTask(t, h)
	if task.State != storage.ConversationTaskReady || task.ActiveRunID != "" || task.LatestRunID != assistant.RunID {
		t.Fatalf("task = %+v", task)
	}
	view, err := h.taskRepo.GetView(t.Context(), h.conversation.ID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Operations) != 0 {
		t.Fatalf("failed evidence registration created an operation: %+v", view.Operations)
	}
	projection := workitem.ProjectRecovery(view.Task, view.Items, view.Operations, &run)
	if projection.Kind != workitem.RecoveryInspectFailure || projection.PrimaryAction != workitem.TaskActionViewRun {
		t.Fatalf("recovery = %+v", projection)
	}
	progress, err := h.engine.msgRepo.GetMessageProgress(t.Context(), h.conversation.ID, assistant.RunID, assistant.ID)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, part := range progress.Parts {
		for _, call := range part.Calls {
			if call.UpstreamID == "shell-evidence" {
				found = true
				// operation_register 在工具启动前失败：展示必须停在 not_executed/blocked（未启动、未执行），而非 failed/unknown。
				if call.Started || call.State != storage.ProgressCallNotExecuted || call.Reason != "blocked" {
					t.Fatalf("operation evidence call = %+v", call)
				}
			}
		}
	}
	if !found {
		t.Fatal("shell call missing from progress")
	}
	var errorEvent events.StreamEvent
	for {
		select {
		case value := <-changes:
			event := value.(events.StreamEvent)
			if event.Type == events.EventError && event.RunID == assistant.RunID {
				errorEvent = event
			}
		case <-time.After(2 * time.Second):
			t.Fatal("missing operation evidence error event")
		}
		if errorEvent.Type == events.EventError {
			break
		}
	}
	payload, ok := errorEvent.Payload.(events.ErrorPayload)
	if !ok || payload.Code != string(storage.RunFailureOperationEvidenceNotStarted) || payload.FailureCode != string(storage.RunFailureOperationEvidenceNotStarted) || payload.Retryable || !strings.Contains(payload.Message, "本次操作未执行") {
		t.Fatalf("error payload = %+v", errorEvent.Payload)
	}
}
