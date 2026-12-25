package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/cloudwego/eino/components/tool/utils"
)

type fakeNonFatalTimeout struct {
	cause error
}

func (e *fakeNonFatalTimeout) Error() string { return "fake domain timeout" }
func (e *fakeNonFatalTimeout) Unwrap() error { return e.cause }
func (e *fakeNonFatalTimeout) NonFatalTimeout() bool {
	return true
}

type fakeFatalTimeout struct {
	cause error
}

func (e *fakeFatalTimeout) Error() string { return "fake fatal timeout" }
func (e *fakeFatalTimeout) Unwrap() error { return e.cause }
func (e *fakeFatalTimeout) NonFatalTimeout() bool {
	return false
}

func TestFatalToolErrorUsesStrictWhitelistExcludingBareTimeouts(t *testing.T) {
	marked := &fakeNonFatalTimeout{cause: context.DeadlineExceeded}
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{name: "标记非致命超时", err: marked, want: false},
		{name: "包装后的标记超时", err: fmt.Errorf("render: %w", marked), want: false},
		{name: "标记为false的超时", err: &fakeFatalTimeout{cause: context.DeadlineExceeded}, want: false},
		{name: "普通DeadlineExceeded", err: context.DeadlineExceeded, want: false},
		{name: "包装后的普通DeadlineExceeded", err: fmt.Errorf("render: %w", context.DeadlineExceeded), want: false},
		{name: "普通Canceled", err: context.Canceled, want: false},
		{name: "证据持久化失败仍致命", err: NewOperationEvidenceError(OperationEvidenceRegister, "", context.DeadlineExceeded), want: true},
		{name: "高风险结果未知仍致命", err: fmt.Errorf("wrap: %w", ErrOperationOutcome), want: true},
		{name: "工作区身份失效仍致命", err: fmt.Errorf("wrap: %w", ErrWorkspaceIdentity), want: true},
		{name: "无错误", err: nil, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := fatalToolError(tc.err); got != tc.want {
				t.Fatalf("fatalToolError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestGuardedToolReturnsMarkedTimeoutAsToolResult(t *testing.T) {
	for _, tc := range []struct {
		name     string
		err      error
		wantErr  error
		wantText string
	}{
		{name: "非致命领域超时", err: &fakeNonFatalTimeout{cause: context.DeadlineExceeded}, wantText: "工具执行超时"},
		{name: "普通局部超时", err: context.DeadlineExceeded, wantText: "工具执行超时"},
		{name: "局部子步骤取消", err: context.Canceled, wantText: "工具执行中断"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			implementation, err := utils.InferTool("timeout_fixture", "timeout fixture", func(context.Context, struct{}) (string, error) {
				return "", tc.err
			})
			if err != nil {
				t.Fatal(err)
			}
			guard := &GuardedTool{Entry: Entry{Name: "timeout_fixture", Tool: implementation, Effect: EffectNone}}
			ctx := WithRunContext(t.Context(), &RunContext{PermissionMode: PermAuto})
			out, err := guard.InvokableRun(ctx, `{}`)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
			if tc.wantText != "" && (err != nil || !strings.Contains(out, tc.wantText)) {
				t.Fatalf("non-fatal timeout result = %q, %v", out, err)
			}
		})
	}
}
