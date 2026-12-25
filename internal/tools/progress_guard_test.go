package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"walle-agent/internal/storage"

	"github.com/cloudwego/eino/components/tool/utils"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func TestGuardedToolDisplayFailureDoesNotChangeBusinessResult(t *testing.T) {
	observer := &recordingProgressObserver{
		failState: storage.ProgressCallSucceeded,
		updateErr: fmt.Errorf("%w: display unavailable", ErrProgressDisplay),
	}
	calls, postHooks := 0, 0
	var hookErr error
	base, err := utils.InferTool("fixture", "fixture", func(context.Context, struct{}) (string, error) {
		calls++
		return "ok", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	guard := &GuardedTool{
		Entry: Entry{Name: "fixture", Identity: "builtin:fixture", Risk: RiskLow, Effect: EffectNone, Tool: base},
		postHook: func(_ context.Context, _ string, _ json.RawMessage, _ string, execErr error) error {
			postHooks++
			hookErr = execErr
			return nil
		},
	}
	ctx := WithRunContext(context.Background(), &RunContext{
		PermissionMode: PermAuto, WorkspaceMode: "bound", WorkspaceBound: true, Workspace: t.TempDir(), Progress: observer,
	})
	out, err := guard.InvokableRun(ctx, `{}`)
	if err != nil || out != "ok" || calls != 1 || postHooks != 1 || hookErr != nil {
		t.Fatalf("display failure changed result: out %q, err %v, calls %d, hooks %d, hook err %v", out, err, calls, postHooks, hookErr)
	}
}

func TestGuardedToolDisplayFailurePreservesBusinessErrorForPostHook(t *testing.T) {
	observer := &recordingProgressObserver{
		failState: storage.ProgressCallFailed,
		updateErr: fmt.Errorf("%w: display unavailable", ErrProgressDisplay),
	}
	calls, postHooks := 0, 0
	var hookErr error
	base, err := utils.InferTool("fixture", "fixture", func(context.Context, struct{}) (string, error) {
		calls++
		return "", errTestToolFailed
	})
	if err != nil {
		t.Fatal(err)
	}
	guard := &GuardedTool{
		Entry: Entry{Name: "fixture", Identity: "builtin:fixture", Risk: RiskLow, Effect: EffectNone, Tool: base},
		postHook: func(_ context.Context, _ string, _ json.RawMessage, _ string, execErr error) error {
			postHooks++
			hookErr = execErr
			return nil
		},
	}
	ctx := WithRunContext(context.Background(), &RunContext{
		PermissionMode: PermAuto, WorkspaceMode: "bound", WorkspaceBound: true, Workspace: t.TempDir(), Progress: observer,
	})
	out, err := guard.InvokableRun(ctx, `{}`)
	if err != nil || !strings.Contains(out, "工具调用失败") || !strings.Contains(out, errTestToolFailed.Error()) {
		t.Fatalf("business error result = %q, %v", out, err)
	}
	if calls != 1 || postHooks != 1 || !errors.Is(hookErr, errTestToolFailed) {
		t.Fatalf("post hook did not receive business error: calls %d, hooks %d, err %v", calls, postHooks, hookErr)
	}
}

func TestGuardedToolDisplayConflictStillRunsPostHookWithoutBlocking(t *testing.T) {
	observer := &recordingProgressObserver{
		failState: storage.ProgressCallSucceeded,
		updateErr: fmt.Errorf("%w: %w", ErrConversationProgress, storage.ErrProgressConflict),
	}
	calls, postHooks := 0, 0
	base, err := utils.InferTool("fixture", "fixture", func(context.Context, struct{}) (string, error) {
		calls++
		return "ok", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	guard := &GuardedTool{
		Entry: Entry{Name: "fixture", Identity: "builtin:fixture", Risk: RiskLow, Effect: EffectNone, Tool: base},
		postHook: func(context.Context, string, json.RawMessage, string, error) error {
			postHooks++
			return nil
		},
	}
	ctx := WithRunContext(context.Background(), &RunContext{
		PermissionMode: PermAuto, WorkspaceMode: "bound", WorkspaceBound: true, Workspace: t.TempDir(), Progress: observer,
	})
	out, err := guard.InvokableRun(ctx, `{}`)
	if err != nil || out != "ok" || calls != 1 || postHooks != 1 {
		t.Fatalf("degraded display conflict changed result: out=%q err=%v calls=%d hooks=%d", out, err, calls, postHooks)
	}
}

func TestGuardedToolDegradesStructuralProgressConflict(t *testing.T) {
	observer := &recordingProgressObserver{
		failState: storage.ProgressCallSucceeded,
		updateErr: fmt.Errorf("%w: %w", ErrProgressDisplay, storage.ErrProgressConflict),
	}
	calls, postHooks := 0, 0
	base, err := utils.InferTool("fixture", "fixture", func(context.Context, struct{}) (string, error) {
		calls++
		return "ok", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	guard := &GuardedTool{
		Entry: Entry{Name: "fixture", Identity: "builtin:fixture", Risk: RiskLow, Effect: EffectNone, Tool: base},
		postHook: func(context.Context, string, json.RawMessage, string, error) error {
			postHooks++
			return nil
		},
	}
	ctx := WithRunContext(context.Background(), &RunContext{
		PermissionMode: PermAuto, WorkspaceMode: "bound", WorkspaceBound: true, Workspace: t.TempDir(), Progress: observer,
	})
	out, err := guard.InvokableRun(ctx, `{}`)
	if err != nil || out != "ok" || calls != 1 || postHooks != 1 {
		t.Fatalf("structural progress conflict must degrade without blocking: err=%v calls=%d hooks=%d", err, calls, postHooks)
	}
}

func TestGuardedToolPrestartDisplayFailuresFollowDegradationRules(t *testing.T) {
	for _, tc := range []struct {
		name     string
		bindErr  error
		state    string
		wantOut  string
		wantCall int
		wantHook int
	}{
		// 批次归属无法核实的单次调用不执行，但以非致命文本交模型重发（§5.8）。
		{name: "bind", bindErr: ErrProgressCallUnavailable, wantOut: "未通过批次归属核验", wantCall: 0, wantHook: 0},
		// running 展示更新失败仅降级，绝不阻止工具正常派发执行。
		{name: "running", state: storage.ProgressCallRunning, wantOut: "ok", wantCall: 1, wantHook: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			observer := &recordingProgressObserver{bindErr: tc.bindErr, failState: tc.state, updateErr: ErrConversationProgress}
			calls, postHooks := 0, 0
			base, err := utils.InferTool("fixture", "fixture", func(context.Context, struct{}) (string, error) {
				calls++
				return "ok", nil
			})
			if err != nil {
				t.Fatal(err)
			}
			guard := &GuardedTool{
				Entry: Entry{Name: "fixture", Identity: "builtin:fixture", Risk: RiskLow, Effect: EffectNone, Tool: base},
				postHook: func(context.Context, string, json.RawMessage, string, error) error {
					postHooks++
					return nil
				},
			}
			ctx := WithRunContext(context.Background(), &RunContext{
				PermissionMode: PermAuto, WorkspaceMode: "bound", WorkspaceBound: true, Workspace: t.TempDir(), Progress: observer,
			})
			out, err := guard.InvokableRun(ctx, `{}`)
			if err != nil || !strings.Contains(out, tc.wantOut) || calls != tc.wantCall || postHooks != tc.wantHook {
				t.Fatalf("prestart display outcome: out=%q err=%v calls=%d hooks=%d", out, err, calls, postHooks)
			}
		})
	}
}

func TestJournaledRunningDisplayFailureStillExecutesTool(t *testing.T) {
	journal := &effectTestJournal{}
	observer := &recordingProgressObserver{failState: storage.ProgressCallRunning, updateErr: ErrConversationProgress}
	calls := 0
	base, err := utils.InferTool("sample_effect", "fixture", func(ctx context.Context, _ struct{}) (string, error) {
		calls++
		ReportToolEffect(ctx, storage.TaskOperationSucceeded, EffectEvidence{Summary: "已执行"})
		return "ok", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithRunContext(context.Background(), &RunContext{
		ConversationID: "conversation", RunID: "run", OperationJournal: journal, Progress: observer,
		PermissionMode: PermAuto, WorkspaceMode: "bound", WorkspaceBound: true, Workspace: t.TempDir(),
	})
	out, err := ExecuteGuarded(ctx, Entry{Name: "sample_effect", Identity: "builtin:sample_effect", Risk: RiskLow, Effect: EffectReported, Tool: base}, `{}`, nil)
	if err != nil || out != "ok" {
		t.Fatalf("running display failure result = %q, %v", out, err)
	}
	if calls != 1 || strings.Join(journal.steps, ",") != "begin,finish" {
		t.Fatalf("display failure blocked tool dispatch: calls %d, steps %v", calls, journal.steps)
	}
	if journal.result.Status != storage.TaskOperationSucceeded || journal.result.NotStarted {
		t.Fatalf("receipt = %+v", journal.result)
	}
}

func TestToolDisplayFailureDiagnosticsMarkDegraded(t *testing.T) {
	core, logs := observer.New(zap.DebugLevel)
	logToolProgressFailure(zap.New(core), fmt.Errorf("%w: display unavailable", ErrProgressDisplay))
	rows := logs.FilterMessage("tool.progress_failed").All()
	if len(rows) != 1 || rows[0].ContextMap()["progress_degraded"] != true {
		t.Fatalf("degraded progress diagnostic = %+v", logs.All())
	}
}

func TestToolStructuralDisplayFailureDiagnosticsAreMarkedDegraded(t *testing.T) {
	core, logs := observer.New(zap.DebugLevel)
	logToolProgressFailure(zap.New(core), fmt.Errorf("%w: %w", ErrProgressDisplay, storage.ErrProgressConflict))
	rows := logs.FilterMessage("tool.progress_failed").All()
	if len(rows) != 1 {
		t.Fatalf("progress diagnostic = %+v", logs.All())
	}
	fields := rows[0].ContextMap()
	if fields["progress_degraded"] != true || fields["root_cause_kind"] != "progress_conflict" {
		t.Fatalf("structural display diagnostic = %v", fields)
	}
}

func TestToolProgressFailureDiagnosticsIncludeSafeConflictDetails(t *testing.T) {
	core, logs := observer.New(zap.DebugLevel)
	cause := &storage.ProgressConflictError{
		Kind: storage.ProgressConflictContentMismatch, Stage: "text.replay", PartID: "part-1", BatchID: "batch-1", CallID: "call-1",
		ExpectedLength: 4, ActualLength: 4, Cause: errors.New("sk-private-probe-value"),
	}
	logToolProgressFailure(zap.New(core), fmt.Errorf("%w: %w", ErrConversationProgress, cause))
	rows := logs.FilterMessage("tool.progress_failed").All()
	if len(rows) != 1 {
		t.Fatalf("progress diagnostic = %+v", logs.All())
	}
	fields := rows[0].ContextMap()
	if fields["progress_degraded"] != true || fields["progress_conflict_kind"] != string(storage.ProgressConflictContentMismatch) ||
		fields["progress_stage"] != "text.replay" || fields["progress_part_id"] != "part-1" ||
		fields["progress_batch_id"] != "batch-1" || fields["progress_call_id"] != "call-1" {
		t.Fatalf("progress fields = %v", fields)
	}
	if strings.Contains(fmt.Sprint(logs.All()), "sk-private-probe-value") {
		t.Fatal("progress diagnostic leaked sensitive cause")
	}
}
