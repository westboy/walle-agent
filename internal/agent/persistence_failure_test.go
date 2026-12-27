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

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func TestTerminalPersistenceFailurePreservesPrimaryFailure(t *testing.T) {
	var invoked atomic.Int32
	h := newAutoTaskHarnessWithProgress(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			return &autoTaskModel{script: func(_ context.Context, turn int) (*schema.Message, error) {
				switch turn {
				case 1:
					return autoTaskToolCall("create", "TaskCreate", `{"subject":"验证主失败保留"}`), nil
				case 2:
					return autoTaskToolCall("shell-primary", "shell_exec", `{}`), nil
				default:
					return nil, errors.New("unexpected model request after primary failure")
				}
			}}, nil
		}
	}, true)
	workspace := t.TempDir()
	if _, err := h.db.SQL.Exec(`UPDATE conversations SET workspace_mode = ?, workspace_path = ? WHERE id = ?`, storage.WorkspaceBound, workspace, h.conversation.ID); err != nil {
		t.Fatal(err)
	}
	h.conversation.WorkspaceMode, h.conversation.WorkspacePath = storage.WorkspaceBound, workspace
	shell, err := utils.InferTool("shell_exec", "primary failure fixture", func(context.Context, struct{}) (string, error) {
		invoked.Add(1)
		return "unexpected execution", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.registry.Register(tools.Entry{Name: "shell_exec", Identity: "builtin:shell_exec", Tool: shell, Risk: tools.RiskLow, Effect: tools.EffectReported}); err != nil {
		t.Fatal(err)
	}
	h.preset.Tools = append(h.preset.Tools, "shell_exec")
	if _, err := h.db.SQL.Exec(`CREATE TRIGGER fail_primary_operation_evidence BEFORE INSERT ON conversation_task_operations
		WHEN NEW.tool_name = 'shell_exec'
		BEGIN SELECT RAISE(ABORT, 'injected primary operation evidence failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.SQL.Exec(`CREATE TRIGGER fail_terminal_status BEFORE UPDATE OF status ON runs
		WHEN NEW.status = 'failed'
		BEGIN SELECT RAISE(ABORT, 'injected terminal persistence failure'); END`); err != nil {
		t.Fatal(err)
	}
	core, logs := observer.New(zap.DebugLevel)
	h.engine.logger = zap.New(core)
	changes, unsubscribe := h.bus.Subscribe("chat:event")
	defer unsubscribe()
	_, assistant, done, err := h.engine.RunWithPresetAndOptions(t.Context(), h.conversation.ID, "执行 Shell", "p::m", h.preset, RunOptions{Workspace: workspace})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.Status != storage.StatusError || result.FailureCode != storage.RunFailureOperationEvidenceNotStarted {
		t.Fatalf("result = %+v", result)
	}
	if invoked.Load() != 0 {
		t.Fatalf("primary evidence failure executed the tool %d times", invoked.Load())
	}
	if !errors.Is(result.Err, tools.ErrOperationEvidence) {
		t.Fatalf("primary classification was lost: %v", result.Err)
	}
	if !strings.Contains(storage.DiagnosticErrorText(result.Err), "injected terminal persistence failure") {
		t.Fatalf("secondary persistence cause missing from diagnostics: %v", storage.DiagnosticErrorText(result.Err))
	}
	run, err := h.runRepo.Get(t.Context(), assistant.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != storage.RunPending && run.Status != storage.RunRunning {
		t.Fatalf("failed terminal transaction changed run status: %s", run.Status)
	}
	finalization, err := h.runRepo.GetFinalization(t.Context(), h.conversation.ID, assistant.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if finalization.FailureCode != storage.RunFailureTerminalPersistence || finalization.Attempts != 1 || finalization.Input.FailureCode != string(storage.RunFailureOperationEvidenceNotStarted) {
		t.Fatalf("finalization = %+v", finalization)
	}
	rows := logs.FilterMessage("run.persistence_failed").All()
	if len(rows) != 1 {
		t.Fatalf("persistence diagnostics = %+v", logs.All())
	}
	fields := rows[0].ContextMap()
	if fields["failure_code"] != string(storage.RunFailureOperationEvidenceNotStarted) || fields["code"] != string(storage.RunFailureOperationEvidenceNotStarted) {
		t.Fatalf("persistence log replaced primary classification: %v", fields)
	}
	diagnosticText := fmt.Sprint(fields["error"]) + " " + fmt.Sprint(fields["error_chain"])
	if !strings.Contains(diagnosticText, "injected primary operation evidence failure") || !strings.Contains(diagnosticText, "injected terminal persistence failure") {
		t.Fatalf("persistence diagnostics lost a cause: %v", fields)
	}
	deadline := time.After(2 * time.Second)
eventLoop:
	for {
		select {
		case raw := <-changes:
			event := raw.(events.StreamEvent)
			if event.Type != events.EventError {
				continue
			}
			payload, ok := event.Payload.(events.ErrorPayload)
			if !ok || payload.Code != string(storage.RunFailureOperationEvidenceNotStarted) || payload.FailureCode != string(storage.RunFailureOperationEvidenceNotStarted) || !strings.Contains(payload.Message, "本次操作未执行") {
				t.Fatalf("error payload = %+v", event.Payload)
			}
			break eventLoop
		case <-deadline:
			t.Fatal("missing primary failure event")
		}
	}
}

type finishConflictJournal struct {
	tools.OperationJournal
}

func (finishConflictJournal) FinishOperation(context.Context, storage.FinishTaskOperationInput) error {
	return storage.ErrTaskConflict
}

func TestFinishOperationDomainConflictStopsRunAsTaskStateConflict(t *testing.T) {
	var invoked atomic.Int32
	h := newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			return &autoTaskModel{script: func(_ context.Context, turn int) (*schema.Message, error) {
				switch turn {
				case 1:
					return autoTaskToolCall("create", "TaskCreate", `{"subject":"验证回执冲突停轮"}`), nil
				case 2:
					return autoTaskToolCall("shell-receipt-conflict", "shell_exec", `{}`), nil
				default:
					return nil, errors.New("unexpected model request after receipt conflict")
				}
			}}, nil
		}
	})
	shell, err := utils.InferTool("shell_exec", "receipt conflict run fixture", func(ctx context.Context, _ struct{}) (string, error) {
		invoked.Add(1)
		if rc, ok := tools.RunContextFrom(ctx); ok {
			rc.OperationJournal = finishConflictJournal{OperationJournal: rc.OperationJournal}
		}
		tools.ReportToolEffect(ctx, storage.TaskOperationSucceeded, tools.EffectEvidence{Summary: "已执行"})
		return "confirmed", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.registry.Register(tools.Entry{Name: "shell_exec", Identity: "builtin:shell_exec", Tool: shell, Risk: tools.RiskLow, Effect: tools.EffectReported}); err != nil {
		t.Fatal(err)
	}
	h.preset.Tools = append(h.preset.Tools, "shell_exec")
	_, assistant, done, err := h.engine.RunWithPresetAndOptions(t.Context(), h.conversation.ID, "执行 Shell", "p::m", h.preset, RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.Status != storage.StatusError || result.FailureCode != storage.RunFailureTaskStateConflict || !errors.Is(result.Err, storage.ErrTaskConflict) {
		t.Fatalf("result = %+v", result)
	}
	if invoked.Load() != 1 {
		t.Fatalf("tool invocations = %d, want 1", invoked.Load())
	}
	run, err := h.runRepo.Get(t.Context(), assistant.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != storage.RunFailed || run.FailureCode != string(storage.RunFailureTaskStateConflict) {
		t.Fatalf("persisted run = %+v", run)
	}
}

func TestRunStreamFlushFailurePreservesPrimaryCause(t *testing.T) {
	primary := errors.New("primary model failure")
	flushCause := errors.New("injected flush failure")
	stream := newRunStream(runStreamConfig{
		ctx:        t.Context(),
		emit:       func(events.EventType, any) {},
		emitDelta:  func(string, schema.RoleType, string) error { return nil },
		appendPart: func(*storage.MessagePart) error { return flushCause },
		fail:       func(string, string, error) RunResult { return RunResult{} },
		cancelRun:  func() RunResult { return RunResult{} },
	})
	stream.buf.WriteString("pending assistant text")
	attempt := stream.consumeAttempt(&singleErrorEventIterator{event: &adk.AgentEvent{Err: primary}})
	if attempt.Status != storage.StatusError || attempt.Code != "run_error" || attempt.At != "adk.event" {
		t.Fatalf("attempt = %+v", attempt)
	}
	if !errors.Is(attempt.Err, primary) {
		t.Fatalf("primary cause was replaced: %v", attempt.Err)
	}
	if errors.Is(attempt.Err, flushCause) {
		t.Fatalf("secondary flush cause leaked into classification chain: %v", attempt.Err)
	}
	if !strings.Contains(storage.DiagnosticErrorText(attempt.Err), flushCause.Error()) {
		t.Fatalf("secondary flush cause missing from diagnostics: %v", storage.DiagnosticErrorText(attempt.Err))
	}
}
