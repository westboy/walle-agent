package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/provider"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

type diagnosticModel struct {
	late  bool
	cause error
}

type diagnosticCodedError int

func (e diagnosticCodedError) Error() string { return "database is locked" }
func (e diagnosticCodedError) Code() int     { return int(e) }

func (m *diagnosticModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}
func (m *diagnosticModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	return nil, m.cause
}
func (m *diagnosticModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	if !m.late {
		return nil, fmt.Errorf("construct: %w", m.cause)
	}
	sr, sw := schema.Pipe[*schema.Message](4)
	sw.Send(schema.AssistantMessage("局部输出", nil), nil)
	sw.Send(nil, fmt.Errorf("read: %w", m.cause))
	sw.Close()
	return sr, nil
}

func TestRunDiagnosticsDistinguishEinoAndStreamFailures(t *testing.T) {
	for _, tc := range []struct {
		at   string
		late bool
	}{{"adk.event", false}, {"model.stream.recv", true}} {
		t.Run(tc.at, func(t *testing.T) {
			const marker = "sk-private-probe-value"
			original := errors.New(marker)
			h := newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
				return func(string, string) (model.ToolCallingChatModel, error) {
					return &diagnosticModel{late: tc.late, cause: original}, nil
				}
			})
			core, logs := observer.New(zap.DebugLevel)
			h.engine.logger = zap.New(core)
			ctx := t.Context()
			_, reply, done, err := h.engine.RunWithPresetAndOptions(ctx, h.conversation.ID, marker, MakeModelRef("p", "m"), h.preset, RunOptions{})
			if err != nil {
				t.Fatal(err)
			}
			result := waitAutoTaskResult(t, done)
			if !errors.Is(result.Err, original) {
				t.Fatalf("cause was lost: %v", result.Err)
			}
			run, err := h.runRepo.Get(ctx, reply.RunID)
			if err != nil {
				t.Fatal(err)
			}
			if run.FailureCode != "internal" || run.FailurePhase != tc.at {
				t.Fatalf("failure classification: %s %s", run.FailureCode, run.FailurePhase)
			}
			parts, err := h.engine.msgRepo.ListParts(ctx, reply.ID)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(fmt.Sprint(parts, run.FailureReason, logs.All(), result.PublicError()), marker) {
				t.Fatal("raw input or error leaked")
			}
			if !tc.late && logs.FilterMessage("eino.component_error").Len() == 0 {
				t.Fatal("missing model component observation")
			}
			if logs.FilterLevelExact(zap.ErrorLevel).Len() != 1 || logs.FilterMessage("run.failed").Len() != 1 || logs.FilterMessage("run.started").Len() != 1 {
				t.Fatalf("events: %+v", logs.All())
			}
			fields := logs.FilterMessage("run.failed").All()[0].ContextMap()
			if fields["run_id"] != reply.RunID || fields["message_id"] != reply.ID || fields["conversation_id"] != h.conversation.ID || fields["observed_at"] != tc.at || fields["failure_code"] != "internal" || fields["stack_kind"] != "observer" || !strings.Contains(fmt.Sprint(fields["stack"]), "run_stream.go:") {
				t.Fatalf("fields: %v", fields)
			}
			if strings.Contains(fmt.Sprint(fields["error"]), marker) || !strings.Contains(fmt.Sprint(fields["error"]), "[redacted]") {
				t.Fatalf("sensitive root cause was not redacted: %v", fields["error"])
			}
			found := false
			for _, p := range parts {
				found = found || p.Type == storage.PartError
				if p.Type == storage.PartError && p.Content != run.FailureReason {
					t.Fatal("inconsistent notice")
				}
			}
			if !found {
				t.Fatal("missing safe message part")
			}
		})
	}
}

func TestRunDiagnosticsClassifyUsagePersistenceWithRootCause(t *testing.T) {
	core, logs := observer.New(zap.DebugLevel)
	e := NewEngine(EngineDeps{Logger: zap.New(core)})
	r := e.newRunLog("run-usage", "conversation", "message", "chat", RunOptions{}, time.Now())
	cause := errors.New("database is locked")
	err := errors.Join(provider.ErrUsagePersistence, cause)
	r.finish("run.failed", "usage_persistence", "usage.commit", RunResult{
		StopReason: storage.RunStopTemporaryFailure, FailureCode: storage.RunFailureUsagePersistence,
	}, err)
	rows := logs.FilterMessage("run.failed").All()
	if len(rows) != 1 || rows[0].Level != zap.ErrorLevel {
		t.Fatalf("usage persistence diagnostics = %+v", logs.All())
	}
	fields := rows[0].ContextMap()
	if fields["failure_code"] != "usage_persistence" || fields["cause_kind"] != "usage_persistence" || fields["stack"] == nil {
		t.Fatalf("fields = %v", fields)
	}
	if !strings.Contains(fmt.Sprint(fields["error"]), "database is locked") {
		t.Fatalf("root cause missing: %v", fields)
	}
}

func TestRunDiagnosticsClassifyOperationEvidenceWithRootCause(t *testing.T) {
	core, logs := observer.New(zap.DebugLevel)
	e := NewEngine(EngineDeps{Logger: zap.New(core)})
	r := e.newRunLog("run-evidence", "conversation", "message", "chat", RunOptions{}, time.Now())
	cause := diagnosticCodedError(5)
	err := tools.NewOperationEvidenceError(tools.OperationEvidenceRegister, "operation-1", cause)
	r.finish("run.failed", "adk.event", "adk.event", RunResult{
		StopReason: storage.RunStopTemporaryFailure, FailureCode: storage.RunFailureOperationEvidence,
	}, err)
	rows := logs.FilterMessage("run.failed").All()
	if len(rows) != 1 || rows[0].Level != zap.ErrorLevel {
		t.Fatalf("operation evidence diagnostics = %+v", logs.All())
	}
	fields := rows[0].ContextMap()
	if fields["failure_code"] != "operation_evidence" || fields["code"] != "operation_evidence" || fields["failure_phase"] != "adk.event" || fields["cause_kind"] != "operation_evidence" || fields["stack"] == nil ||
		fields["operation_stage"] != tools.OperationEvidenceRegister || fields["operation_id"] != "operation-1" ||
		fields["sqlite_code"] != int64(5) || fields["sqlite_kind"] != "sqlite_busy" || fields["root_cause_kind"] != "database_error" {
		t.Fatalf("fields = %v", fields)
	}
	if !strings.Contains(fmt.Sprint(fields["error"]), "database is locked") {
		t.Fatalf("root cause missing: %v", fields)
	}
}

func TestRunDiagnosticsIncludeTaskConflictRevisions(t *testing.T) {
	core, logs := observer.New(zap.DebugLevel)
	e := NewEngine(EngineDeps{Logger: zap.New(core)})
	r := e.newRunLog("run-conflict", "conversation", "message", "chat", RunOptions{}, time.Now())
	err := &storage.TaskConflictError{ExpectedRevision: 214, ActualRevision: 210}
	r.finish("run.failed", "adk.event", "adk.event", RunResult{
		StopReason: storage.RunStopTemporaryFailure, FailureCode: storage.RunFailureOperationEvidence,
	}, tools.NewOperationEvidenceError(tools.OperationEvidenceRegister, "", err))
	fields := logs.FilterMessage("run.failed").All()[0].ContextMap()
	if fields["task_expected_revision"] != int64(214) || fields["task_actual_revision"] != int64(210) || fields["root_cause_kind"] != "task_state_conflict" {
		t.Fatalf("fields = %v", fields)
	}
	if !strings.Contains(fmt.Sprint(fields["error"]), "expected 214, actual 210") {
		t.Fatalf("conflict root cause missing: %v", fields)
	}
}

func TestRestrictedRunLogsRedactedDetailsEvenAtDebug(t *testing.T) {
	core, logs := observer.New(zap.DebugLevel)
	e := NewEngine(EngineDeps{Logger: zap.New(core)})
	r := e.newRunLog("run-private", "private-conv", "private-message", "chat", RunOptions{fullAccess: &fullAccessExecution{}}, time.Now())
	r.detail.Error("tool.finished", zap.String("tool", "private-name"))
	cause := errors.New(`upstream failed sk-123456789abcdef C:\Users\alice\secret.txt frontend/src/private.go`)
	r.finish("run.failed", "adk.event", "adk.event", RunResult{FailureCode: storage.RunFailureInternal}, cause)
	if logs.Len() != 1 || len(r.callbacks()) != 0 {
		t.Fatal("unexpected component details")
	}
	fields := logs.All()[0].ContextMap()
	if fields["run_id"] != "run-private" || fields["observed_at"] != "adk.event" || fields["failure_phase"] != "adk.event" || fields["cause_kind"] != "unknown" || fields["root_cause_kind"] != "unknown" {
		t.Fatal(fields)
	}
	if fields["error"] == nil || fields["error_chain"] == nil || fields["stack"] == nil || fields["stack_kind"] != "observer" {
		t.Fatalf("restricted terminal diagnostics missing: %v", fields)
	}
	for _, key := range []string{"conversation_id", "message_id", "source"} {
		if _, ok := fields[key]; ok {
			t.Fatalf("restricted log exposed %s: %v", key, fields)
		}
	}
	text := fmt.Sprint(fields)
	for _, unwanted := range []string{"sk-123456789abcdef", `C:\Users\alice`, "secret.txt", "frontend/src/private.go", "private-conv", "private-message"} {
		if strings.Contains(text, unwanted) {
			t.Fatalf("restricted log leaked %q: %v", unwanted, fields)
		}
	}
	if !strings.Contains(text, "[redacted]") || !strings.Contains(text, "[path]") {
		t.Fatalf("redaction markers missing: %v", fields)
	}
}

func TestRestrictedRunLogsDetailedOperationOutcomeCause(t *testing.T) {
	core, logs := observer.New(zap.DebugLevel)
	e := NewEngine(EngineDeps{Logger: zap.New(core)})
	r := e.newRunLog("run-private", "private-conv", "private-message", "chat", RunOptions{fullAccess: &fullAccessExecution{}}, time.Now())
	cause := &toolBatchFailure{cause: tools.ErrOperationOutcome, toolNames: []string{"file_write"}, total: 1}
	r.finish("run.failed", "tool_batch_error", "adk.event", RunResult{FailureCode: storage.RunFailureOperationUnknown}, cause)
	fields := logs.FilterMessage("run.failed").All()[0].ContextMap()
	if fields["observed_at"] != "adk.event" || fields["cause_kind"] != "operation_outcome" || fields["root_cause_kind"] != "operation_outcome" {
		t.Fatalf("cause missing: %v", fields)
	}
	if fields["unfinished_tool_count"] != int64(1) || !strings.Contains(fmt.Sprint(fields["unfinished_tools"]), "file_write") {
		t.Fatalf("unfinished tool identity missing: %v", fields)
	}
	if fields["error"] == nil || fields["error_chain"] == nil || fields["stack"] == nil {
		t.Fatalf("detailed diagnostics missing: %v", fields)
	}
	for _, key := range []string{"conversation_id", "message_id", "source"} {
		if _, ok := fields[key]; ok {
			t.Fatalf("restricted log exposed %s: %v", key, fields)
		}
	}
}

func TestLogLevelSwitchDuringModelCallEnablesComponentDiagnostics(t *testing.T) {
	level := zap.NewAtomicLevel()
	core, logs := observer.New(level)
	h := newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			return &autoTaskModel{script: func(context.Context, int) (*schema.Message, error) {
				level.SetLevel(zap.DebugLevel)
				return nil, errors.New("private-upstream-error")
			}}, nil
		}
	})
	h.engine.logger = zap.New(core)
	_, reply, done, err := h.engine.RunWithPresetAndOptions(t.Context(), h.conversation.ID, "测试切换", MakeModelRef("p", "m"), h.preset, RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	_ = waitAutoTaskResult(t, done)
	rows := logs.FilterMessage("eino.component_error").All()
	if len(rows) != 1 || rows[0].ContextMap()["run_id"] != reply.RunID || logs.FilterMessage("run.failed").Len() != 1 {
		t.Fatalf("in-flight component events = %d", len(rows))
	}
}

func TestRunDiagnosticsClassifyRootCauses(t *testing.T) {
	for _, tc := range []struct {
		name      string
		cause     error
		kind      string
		rootCause string
	}{
		{name: "network", cause: &net.OpError{Op: "read", Net: "tcp", Err: os.ErrDeadlineExceeded}, kind: "network", rootCause: "network"},
		{name: "not found", cause: &os.PathError{Op: "open", Path: "private.go", Err: os.ErrNotExist}, kind: "not_found", rootCause: "not_found"},
		{name: "permission", cause: &os.PathError{Op: "open", Path: "private.go", Err: os.ErrPermission}, kind: "permission", rootCause: "permission"},
		{name: "tool batch network", cause: fmt.Errorf("%w: %w", errToolBatchFailed, &net.OpError{Op: "read", Net: "tcp", Err: os.ErrDeadlineExceeded}), kind: "tool_batch_failed", rootCause: "network"},
		{name: "operation outcome", cause: fmt.Errorf("%w: %w", errToolBatchFailed, tools.ErrOperationOutcome), kind: "operation_outcome", rootCause: "operation_outcome"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core, logs := observer.New(zap.DebugLevel)
			e := NewEngine(EngineDeps{Logger: zap.New(core)})
			r := e.newRunLog("run-cause", "conversation", "message", "chat", RunOptions{}, time.Now())
			r.finish("run.failed", "run_error", "adk.event", RunResult{FailureCode: storage.RunFailureInternal}, tc.cause)
			fields := logs.FilterMessage("run.failed").All()[0].ContextMap()
			if fields["cause_kind"] != tc.kind || fields["root_cause_kind"] != tc.rootCause {
				t.Fatalf("cause classification = %v", fields)
			}
		})
	}
}

func TestRunDiagnosticsSeparateCancellationAndUnexpectedEOF(t *testing.T) {
	core, logs := observer.New(zap.DebugLevel)
	e := NewEngine(EngineDeps{Logger: zap.New(core)})
	r := e.newRunLog("r", "c", "m", "chat", RunOptions{}, time.Now())
	r.finish("run.cancelled", "", "", RunResult{StopReason: storage.RunStopUserCancelled}, nil)
	r.finish("run.failed", "run_error", "model.stream.recv", RunResult{FailureCode: storage.RunFailureProviderNetwork}, errors.Join(errors.New("stream read failed"), io.ErrUnexpectedEOF))
	rows := logs.All()
	if len(rows) != 2 || rows[0].Level != zap.InfoLevel || rows[1].Level != zap.WarnLevel {
		t.Fatal(rows)
	}
	fields := rows[1].ContextMap()
	if fields["cause_kind"] != "unexpected_eof" || fields["stack"] != nil || fields["http_status"] != nil || !strings.Contains(fmt.Sprint(fields["error"]), "stream read failed") {
		t.Fatal(fields)
	}
}

func TestRunDiagnosticsIncludeProgressConflictDetails(t *testing.T) {
	core, logs := observer.New(zap.DebugLevel)
	e := NewEngine(EngineDeps{Logger: zap.New(core)})
	r := e.newRunLog("run-progress", "conversation", "message", "chat", RunOptions{}, time.Now())
	cause := &storage.ProgressConflictError{
		Kind: storage.ProgressConflictContentMismatch, Stage: "text.replay", PartID: "part-1", BatchID: "batch-1", CallID: "call-1",
		ExpectedLength: 4, ActualLength: 5, Cause: errors.New("sk-private-probe-value"),
	}
	err := fmt.Errorf("%w: %w", tools.ErrConversationProgress, cause)
	r.finish("run.failed", "conversation_progress", "progress.commit", RunResult{
		FailureCode: storage.RunFailureOperationEvidence,
	}, err)
	rows := logs.FilterMessage("run.failed").All()
	if len(rows) != 1 {
		t.Fatalf("progress diagnostics = %+v", logs.All())
	}
	fields := rows[0].ContextMap()
	if fields["progress_conflict_kind"] != string(storage.ProgressConflictContentMismatch) || fields["progress_stage"] != "text.replay" ||
		fields["progress_part_id"] != "part-1" || fields["progress_batch_id"] != "batch-1" || fields["progress_call_id"] != "call-1" ||
		fields["progress_expected_length"] != int64(4) || fields["progress_actual_length"] != int64(5) ||
		fields["progress_degraded"] != false || fields["root_cause_kind"] != "progress_conflict" {
		t.Fatalf("progress fields = %v", fields)
	}
	if strings.Contains(fmt.Sprint(logs.All()), "sk-private-probe-value") {
		t.Fatal("progress diagnostic leaked sensitive cause")
	}
}

func TestRunDiagnosticsDoNotMarkStructuralDisplayWrapperDegraded(t *testing.T) {
	core, logs := observer.New(zap.DebugLevel)
	e := NewEngine(EngineDeps{Logger: zap.New(core)})
	r := e.newRunLog("run-progress", "conversation", "message", "chat", RunOptions{}, time.Now())
	err := fmt.Errorf("%w: %w", tools.ErrProgressDisplay, storage.ErrProgressConflict)
	r.finish("run.failed", "conversation_progress", "progress.commit", RunResult{
		FailureCode: storage.RunFailureOperationEvidence,
	}, err)
	rows := logs.FilterMessage("run.failed").All()
	if len(rows) != 1 {
		t.Fatalf("progress diagnostics = %+v", logs.All())
	}
	fields := rows[0].ContextMap()
	if fields["progress_degraded"] != false || fields["root_cause_kind"] != "progress_conflict" {
		t.Fatalf("structural display fields = %v", fields)
	}
}

func TestTerminalWriteFailureKeepsPriorClassification(t *testing.T) {
	bus, db := newTestEnv(t)
	repo := storage.NewConversationRepo(db)
	conv := &storage.Conversation{Title: "失败收尾", ModelID: "p::m", WorkspaceMode: storage.WorkspaceUnbound}
	if err := repo.Create(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	core, logs := observer.New(zap.DebugLevel)
	e := NewEngine(EngineDeps{Logger: zap.New(core), Bus: bus, ConvRepo: repo, MsgRepo: storage.NewMessageRepo(db),
		RunRepo: storage.NewRunRepo(db, testTaskPolicy()), ToolReg: tools.NewRegistry(),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) {
			if err := db.Close(); err != nil {
				t.Error(err)
			}
			return nil, errors.New("401 private-response")
		}})
	_, _, done, err := e.Run(t.Context(), conv.ID, "private-content", "p::m", "standard")
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	failures := logs.FilterLevelExact(zap.ErrorLevel).All()
	if result.Status != storage.StatusError || len(failures) != 1 || failures[0].Message != "run.persistence_failed" || logs.FilterMessage("run.failed").Len() != 0 {
		t.Fatal(result, failures)
	}
	fields := failures[0].ContextMap()
	if fields["observed_at"] != "run.finish" || fields["prior_failure_code"] != "provider_auth" || fields["prior_observed_at"] != "model.open" || fields["stack"] == nil {
		t.Fatal(fields)
	}
}

func TestRunDiagnosticsClassifyProgressFailures(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		kind string
	}{
		{name: "conversation progress", err: tools.ErrConversationProgress, kind: "conversation_progress"},
		{name: "progress call unavailable", err: tools.ErrProgressCallUnavailable, kind: "progress_call_unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core, logs := observer.New(zap.DebugLevel)
			e := NewEngine(EngineDeps{Logger: zap.New(core)})
			r := e.newRunLog("run-progress", "conversation", "message", "chat", RunOptions{}, time.Now())
			r.finish("run.failed", "adk.event", "adk.event", RunResult{
				StopReason: storage.RunStopTemporaryFailure, FailureCode: storage.RunFailureOperationEvidence,
			}, tc.err)
			fields := logs.FilterMessage("run.failed").All()[0].ContextMap()
			if fields["cause_kind"] != tc.kind {
				t.Fatalf("cause_kind = %v, want %s", fields["cause_kind"], tc.kind)
			}
		})
	}
}
