package tools

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

var errTestToolFailed = errors.New("tool failed")

type failingInvokable struct {
	tool.InvokableTool
	err    error
	report bool
}

func (f failingInvokable) InvokableRun(ctx context.Context, _ string, _ ...tool.Option) (string, error) {
	if f.report {
		ReportToolRejected(ctx, "test_rejected", "a.txt")
	}
	return "", f.err
}

func TestGuardedToolErrorPolicy(t *testing.T) {
	tests := []struct {
		name    string
		effect  ToolEffectMode
		err     error
		report  bool
		wantErr error
	}{
		{name: "只读普通错误返回工具结果", effect: EffectNone, err: errors.New("missing file")},
		{name: "只读取消仍然停止", effect: EffectNone, err: context.Canceled, wantErr: context.Canceled},
		{name: "副作用普通错误仍然停止", effect: EffectOpaque, err: errTestToolFailed, wantErr: errTestToolFailed},
		{name: "Opaque 参数错误返回工具结果", effect: EffectOpaque, err: ErrToolInput},
		{name: "未知副作用仍然停止", effect: EffectReported, err: ErrOperationOutcome, wantErr: ErrOperationOutcome},
		{name: "可信写前拒绝返回工具结果", effect: EffectReported, err: ErrToolRejected, report: true},
		{name: "Opaque 写前拒绝仍然停止", effect: EffectOpaque, err: ErrToolRejected, report: true, wantErr: ErrToolRejected},
		{name: "缺少可信回执不能恢复", effect: EffectReported, err: ErrToolRejected, wantErr: ErrOperationEvidence},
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
			if err := registry.Register(Entry{Name: "fixture", Tool: failingInvokable{InvokableTool: base, err: tt.err, report: tt.report}, Effect: tt.effect}); err != nil {
				t.Fatal(err)
			}
			guarded, err := registry.WrapWhitelist([]string{"fixture"}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			ctx := WithRunContext(context.Background(), &RunContext{
				PermissionMode: PermAuto, WorkspaceMode: "bound", WorkspaceBound: true, Workspace: t.TempDir(),
			})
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
			if !strings.Contains(out, "[工具调用失败] fixture") || !strings.Contains(out, tt.err.Error()) {
				t.Fatalf("unexpected tool result: %q", out)
			}
		})
	}
}

func TestLogToolResultPrioritizesFatalErrors(t *testing.T) {
	core, logs := observer.New(zap.DebugLevel)
	logToolResult(context.Background(), zap.New(core), Entry{Name: "file_write", Effect: EffectReported}, true,
		errors.Join(ErrToolRejected, ErrConversationProgress), time.Now())
	entries := logs.All()
	if len(entries) != 1 || entries[0].Level != zap.WarnLevel || entries[0].ContextMap()["outcome"] != "failed" {
		t.Fatalf("fatal rejection log = %+v", entries)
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
