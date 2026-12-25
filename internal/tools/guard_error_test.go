package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/gitdiff"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

var errTestToolFailed = errors.New("tool failed")

type failingInvokable struct {
	tool.InvokableTool
	err      error
	report   bool
	conflict bool
}

func (f failingInvokable) InvokableRun(ctx context.Context, _ string, _ ...tool.Option) (string, error) {
	if f.report {
		ReportToolRejected(ctx, "test_rejected", "a.txt")
	}
	if f.conflict {
		ReportWriteConflict(ctx, "a.txt", strings.Repeat("a", 64))
	}
	return "", f.err
}

func TestGuardedToolErrorPolicy(t *testing.T) {
	tests := []struct {
		name     string
		effect   ToolEffectMode
		err      error
		report   bool
		conflict bool
		outerCtx bool
		wantErr  error
		wantOut  string
	}{
		{name: "只读普通错误返回工具结果", effect: EffectNone, err: errors.New("missing file"), wantOut: "工具调用失败"},
		{name: "局部取消非致命交模型", effect: EffectNone, err: context.Canceled, wantOut: "工具执行中断"},
		{name: "外层Run取消仍然上抛", effect: EffectNone, err: context.Canceled, outerCtx: true, wantErr: context.Canceled},
		{name: "副作用普通错误非致命交模型", effect: EffectOpaque, err: errTestToolFailed, wantOut: "工具调用失败"},
		{name: "Opaque 参数错误返回工具结果", effect: EffectOpaque, err: ErrToolInput, wantOut: "工具参数无效"},
		{name: "Opaque 未启动错误返回工具结果", effect: EffectOpaque, err: ErrToolNotStarted, wantOut: "工具调用未执行"},
		{name: "未知副作用高风险核验仍然停止", effect: EffectReported, err: ErrOperationOutcome, wantErr: ErrOperationOutcome},
		{name: "可信写前拒绝返回工具结果", effect: EffectReported, err: ErrToolRejected, report: true, wantOut: "工具调用已拒绝"},
		{name: "写冲突返回工具结果并继续", effect: EffectReported, err: fmt.Errorf("%w: %w", ErrToolRejected, gitdiff.ErrWriteConflict), conflict: true, wantOut: "工具调用已拒绝"},
		{name: "Opaque 写前拒绝非致命交模型", effect: EffectOpaque, err: ErrToolRejected, report: true, wantOut: "工具调用已拒绝"},
		{name: "无账本拒绝回执缺失不杀轮", effect: EffectReported, err: ErrToolRejected, wantOut: "工具调用已拒绝"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base, err := utils.InferTool("fixture", "fixture", func(context.Context, struct{}) (string, error) {
				return "", nil
			})
			if err != nil {
				t.Fatal(err)
			}
			registry := NewRegistry()
			if err := registry.Register(Entry{Name: "fixture", Tool: failingInvokable{InvokableTool: base, err: tt.err, report: tt.report, conflict: tt.conflict}, Effect: tt.effect}); err != nil {
				t.Fatal(err)
			}
			guarded, err := registry.WrapWhitelist([]string{"fixture"}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			baseCtx := WithRunContext(context.Background(), &RunContext{
				PermissionMode: PermAuto, WorkspaceMode: "bound", WorkspaceBound: true, Workspace: t.TempDir(),
			})
			ctx := baseCtx
			if tt.outerCtx {
				cancelCtx, cancel := context.WithCancel(baseCtx)
				cancel()
				ctx = cancelCtx
			}
			out, err := guarded[0].(*GuardedTool).InvokableRun(ctx, `{}`)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("error = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("error escaped the tool boundary: %v", err)
			}
			if !strings.Contains(out, tt.wantOut) {
				t.Fatalf("unexpected tool result %q, want substring %q", out, tt.wantOut)
			}
		})
	}
}

func TestLogToolResultPrioritizesFatalErrors(t *testing.T) {
	core, logs := observer.New(zap.DebugLevel)
	logger := zap.New(core)
	logToolResult(context.Background(), logger, Entry{Name: "file_write", Effect: EffectReported}, true,
		errors.Join(ErrToolRejected, ErrOperationEvidence), time.Now())
	logToolResult(context.Background(), logger, Entry{Name: "file_write", Effect: EffectReported}, false,
		errors.Join(ErrToolRejected, ErrConversationProgress), time.Now())
	entries := logs.All()
	if len(entries) != 2 {
		t.Fatalf("log count = %d, want 2", len(entries))
	}
	if entries[0].Level != zap.WarnLevel || entries[0].ContextMap()["outcome"] != "failed" {
		t.Fatalf("fatal evidence log must win over rejection = %+v", entries[0])
	}
	if entries[1].Level != zap.DebugLevel || entries[1].ContextMap()["outcome"] != "rejected" {
		t.Fatalf("display degradation must not escalate trusted rejection = %+v", entries[1])
	}
}

func TestLogToolResultClassifiesRootCause(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		kind string
	}{
		{name: "not found", err: &os.PathError{Op: "open", Path: "private.go", Err: os.ErrNotExist}, kind: "not_found"},
		{name: "permission", err: &os.PathError{Op: "open", Path: "private.go", Err: os.ErrPermission}, kind: "permission"},
		{name: "network", err: &net.OpError{Op: "read", Net: "tcp", Err: os.ErrDeadlineExceeded}, kind: "network"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core, logs := observer.New(zap.DebugLevel)
			logToolResult(context.Background(), zap.New(core), Entry{Name: "file_read", Effect: EffectNone}, true, tc.err, time.Now())
			fields := logs.FilterMessage("tool.finished").All()[0].ContextMap()
			if fields["cause_kind"] != tc.kind || fields["root_cause_kind"] != tc.kind {
				t.Fatalf("tool cause classification = %v", fields)
			}
		})
	}
}

func TestLogToolResultMarksTrustedRejected(t *testing.T) {
	core, logs := observer.New(zap.DebugLevel)
	logToolResult(context.Background(), zap.New(core), Entry{Name: "file_write", Effect: EffectReported}, true, ErrToolRejected, time.Now())
	entries := logs.All()
	if len(entries) != 1 || entries[0].Level != zap.DebugLevel || entries[0].ContextMap()["outcome"] != "rejected" {
		t.Fatalf("rejection log = %+v", entries)
	}
}

func TestPostHookNoticePreservesBusinessResult(t *testing.T) {
	base, err := utils.InferTool("fixture", "fixture", func(context.Context, struct{}) (string, error) {
		return "business-ok", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	guard := &GuardedTool{
		Entry: Entry{Name: "fixture", Identity: "builtin:fixture", Risk: RiskLow, Effect: EffectNone, Tool: base},
		postHook: func(context.Context, string, json.RawMessage, string, error) error {
			return NewToolResultNotice("hook-warning")
		},
	}
	ctx := WithRunContext(context.Background(), &RunContext{PermissionMode: PermAuto, WorkspaceMode: "bound", WorkspaceBound: true, Workspace: t.TempDir()})
	out, err := guard.InvokableRun(ctx, `{}`)
	if err != nil || !strings.Contains(out, "business-ok") || !strings.Contains(out, "hook-warning") {
		t.Fatalf("post hook notice = %q, %v", out, err)
	}
}

func TestPostHookFatalErrorStillStopsTool(t *testing.T) {
	base, err := utils.InferTool("fixture", "fixture", func(context.Context, struct{}) (string, error) {
		return "business-ok", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	guard := &GuardedTool{
		Entry: Entry{Name: "fixture", Identity: "builtin:fixture", Risk: RiskLow, Effect: EffectNone, Tool: base},
		postHook: func(context.Context, string, json.RawMessage, string, error) error {
			return ErrOperationEvidence
		},
	}
	ctx := WithRunContext(context.Background(), &RunContext{PermissionMode: PermAuto, WorkspaceMode: "bound", WorkspaceBound: true, Workspace: t.TempDir()})
	if _, err := guard.InvokableRun(ctx, `{}`); !errors.Is(err, ErrOperationEvidence) {
		t.Fatalf("fatal post hook error = %v", err)
	}
}
