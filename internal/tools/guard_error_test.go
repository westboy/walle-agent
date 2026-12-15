package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
)

type failingInvokable struct {
	tool.InvokableTool
	err error
}

func (f failingInvokable) InvokableRun(context.Context, string, ...tool.Option) (string, error) {
	return "", f.err
}

func TestGuardedToolErrorPolicy(t *testing.T) {
	tests := []struct {
		name    string
		effect  ToolEffectMode
		err     error
		wantErr bool
	}{
		{name: "只读普通错误返回工具结果", effect: EffectNone, err: errors.New("missing file")},
		{name: "只读取消仍然停止", effect: EffectNone, err: context.Canceled, wantErr: true},
		{name: "副作用普通错误仍然停止", effect: EffectOpaque, err: errors.New("tool failed"), wantErr: true},
		{name: "已上报副作用普通错误仍然停止", effect: EffectReported, err: errors.New("tool failed"), wantErr: true},
		{name: "可恢复拒绝返回工具结果", effect: EffectReported, err: fmt.Errorf("%w: 原文未匹配", ErrToolRejected)},
		{name: "未知副作用仍然停止", effect: EffectReported, err: ErrOperationOutcome, wantErr: true},
		{name: "范围失效仍然停止", effect: EffectReported, err: ErrOperationScope, wantErr: true},
		{name: "对话进度失败仍然停止", effect: EffectReported, err: ErrConversationProgress, wantErr: true},
		{name: "工具批次缺失仍然停止", effect: EffectReported, err: ErrProgressCallUnavailable, wantErr: true},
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
			if err := registry.Register(Entry{Name: "fixture", Tool: failingInvokable{InvokableTool: base, err: tt.err}, Effect: tt.effect}); err != nil {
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
			if tt.wantErr {
				if !errors.Is(err, tt.err) {
					t.Fatalf("error = %v, want %v", err, tt.err)
				}
				return
			}
			if err != nil {
				t.Fatalf("recoverable error escaped the tool boundary: %v", err)
			}
			if !strings.Contains(out, "[工具调用失败] fixture") || !strings.Contains(out, tt.err.Error()) {
				t.Fatalf("unexpected tool result: %q", out)
			}
		})
	}
}
