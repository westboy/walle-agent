package ptc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/tools"
)

func TestRunProgramToolUsesCurrentRunPolicy(t *testing.T) {
	program, err := NewRunProgramTool(nil)
	if err != nil {
		t.Fatal(err)
	}
	var called []string
	ctx := tools.WithRunContext(context.Background(), &tools.RunContext{
		InvokeTool: func(_ context.Context, name, _ string) (string, error) {
			called = append(called, name)
			return "读取结果", nil
		},
	})
	result, err := program.InvokableRun(ctx, `{"program":"result = callTool('file_read', {})"}`)
	if err != nil || result != "读取结果" || len(called) != 1 || called[0] != "file_read" {
		t.Fatalf("run policy not used: result=%q calls=%v error=%v", result, called, err)
	}
	result, err = program.InvokableRun(context.Background(), `{"program":"result = callTool('file_read', {})"}`)
	if err != nil || !strings.Contains(result, "缺少当前 Run 的工具策略") {
		t.Fatalf("missing Run context must fail closed: result=%q error=%v", result, err)
	}
}

func TestRunProgramStopsBeforeNextToolAfterOperationBoundaryError(t *testing.T) {
	const program = `callTool("first", {}); result = callTool("second", {});`
	for _, boundary := range []error{tools.ErrOperationOutcome, tools.ErrOperationEvidence, tools.ErrWorkspaceIdentity} {
		t.Run(boundary.Error(), func(t *testing.T) {
			var calls []string
			_, err := NewRuntime().Run(context.Background(), program, func(_ context.Context, name string, _ map[string]any) (string, error) {
				calls = append(calls, name)
				return "", fmt.Errorf("guard: %w", boundary)
			})
			if !errors.Is(err, boundary) || len(calls) != 1 || calls[0] != "first" {
				t.Fatalf("boundary did not interrupt the tool program: calls=%v error=%v", calls, err)
			}
		})
	}
}

// fakeBridge 测试桥：记录调用并返回预设结果。
func fakeBridge(calls *[]string, results map[string]string) ToolBridge {
	return func(ctx context.Context, name string, params map[string]any) (string, error) {
		*calls = append(*calls, name)
		if out, ok := results[name]; ok {
			return out, nil
		}
		return "", fmt.Errorf("unknown tool %s", name)
	}
}

// TestRunProgramBasic 验证：程序编排多次调用，只返回 result。
func TestRunProgramBasic(t *testing.T) {
	var calls []string
	bridge := fakeBridge(&calls, map[string]string{
		"file_read": "line1\nline2\nline3",
		"dir_list":  "a.go\nb.go",
	})
	rt := NewRuntime()

	program := `
const content = callTool("file_read", { path: "a.txt" });
const list = callTool("dir_list", { path: "." });
const lines = content.split("\n").length;
result = "行数=" + lines + " 文件数=" + list.split("\n").length;
`
	out, err := rt.Run(context.Background(), program, bridge)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if out != "行数=3 文件数=2" {
		t.Fatalf("unexpected result: %q", out)
	}
	if len(calls) != 2 || calls[0] != "file_read" || calls[1] != "dir_list" {
		t.Fatalf("unexpected calls: %v", calls)
	}
}

// TestRunProgramToolFailure 验证：工具失败不中断程序（错误作为字符串返回）。
func TestRunProgramToolFailure(t *testing.T) {
	var calls []string
	bridge := fakeBridge(&calls, map[string]string{})
	rt := NewRuntime()

	program := `
let out = "";
try {
  out = callTool("nonexistent", {});
} catch (e) {
  out = "caught:" + e;
}
result = out;
`
	out, err := rt.Run(context.Background(), program, bridge)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.Contains(out, "[工具调用失败]") {
		t.Fatalf("expected failure marker, got %q", out)
	}
}

// TestRunProgramNoResult 验证：未设置 result 报错。
func TestRunProgramNoResult(t *testing.T) {
	rt := NewRuntime()
	_, err := rt.Run(context.Background(), `const x = 1;`, fakeBridge(&[]string{}, nil))
	if err == nil || !strings.Contains(err.Error(), "result") {
		t.Fatalf("expected result error, got %v", err)
	}
}

// TestRunProgramSyntaxError 验证：语法错误清晰报错。
func TestRunProgramSyntaxError(t *testing.T) {
	rt := NewRuntime()
	_, err := rt.Run(context.Background(), `const x = ;`, fakeBridge(&[]string{}, nil))
	if err == nil {
		t.Fatal("expected syntax error")
	}
}

// TestRunProgramTimeout 验证：死循环被超时中断。
func TestRunProgramTimeout(t *testing.T) {
	rt := &Runtime{Timeout: 300 * time.Millisecond, MaxCalls: 10}
	start := time.Now()
	_, err := rt.Run(context.Background(), `while(true){}`, fakeBridge(&[]string{}, nil))
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if time.Since(start) > 3*time.Second {
		t.Fatal("timeout not enforced")
	}
}

// TestRunProgramCallLimit 验证：调用次数超限中断。
func TestRunProgramCallLimit(t *testing.T) {
	rt := &Runtime{Timeout: 10 * time.Second, MaxCalls: 3}
	bridge := fakeBridge(&[]string{}, map[string]string{"noop": "x"})
	program := `
for (let i = 0; i < 100; i++) {
  callTool("noop", {});
}
result = "done";
`
	_, err := rt.Run(context.Background(), program, bridge)
	if err == nil || !strings.Contains(err.Error(), "超限") {
		t.Fatalf("expected call limit error, got %v", err)
	}
}

// TestRunProgramNoIO 验证：沙箱无 IO 能力（require/process 不可用）。
func TestRunProgramNoIO(t *testing.T) {
	rt := NewRuntime()
	_, err := rt.Run(context.Background(), `result = typeof process;`, fakeBridge(&[]string{}, nil))
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	// process 未定义 → typeof 为 undefined，证明无 Node 环境泄漏
	out2, err := rt.Run(context.Background(), `result = String(typeof require);`, fakeBridge(&[]string{}, nil))
	if err != nil {
		t.Fatalf("run2: %v", err)
	}
	if out2 != "undefined" {
		t.Fatalf("sandbox leaked require: %q", out2)
	}
}
