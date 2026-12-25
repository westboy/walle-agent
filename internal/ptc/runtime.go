// Package ptc 实现 PTC（Programmatic Tool Calling）运行时：
// 模型编写 JavaScript 程序编排多步工具调用，中间结果在沙箱内流转、
// 不占上下文，只有最终结果（result 变量）返回给模型。
// 沙箱为纯 Go 的 goja 引擎（无 IO/网络能力，天然隔离）。
package ptc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/dop251/goja"
)

// ToolBridge 工具调用桥，沿用当前 Run 已包装的工具。
type ToolBridge func(ctx context.Context, name string, params map[string]any) (string, error)

// 限额常量。
const (
	DefaultTimeout  = 60 * time.Second
	DefaultMaxCalls = 50
)

// Runtime PTC 运行时。
type Runtime struct {
	Timeout  time.Duration
	MaxCalls int
}

// NewRuntime 创建运行时（默认限额）。
func NewRuntime() *Runtime {
	return &Runtime{Timeout: DefaultTimeout, MaxCalls: DefaultMaxCalls}
}

// programDesc 是 run_program 工具的说明（引导模型写同步编排代码）。
const programDesc = `编写 JavaScript 程序编排多个工具调用，适合"多文件读取→提取→汇总"类任务。
可用：callTool(name, paramsObject) 同步调用当前能力预设允许的工具，返回其结果字符串。
要求：
- 程序是普通同步 JS（不要用 async/await/Promise）
- 把最终结果赋值给全局变量 result（字符串或可 JSON 序列化的值）
- 循环/条件/字符串处理都在程序内完成，中间结果不会进入对话上下文
示例：
const files = ["a.txt", "b.txt"];
let total = 0;
for (const f of files) {
  const content = callTool("file_read", { path: f });
  total += content.split("\n").length;
}
result = "共 " + total + " 行";`

type runProgramInput struct {
	Program string `json:"program" jsonschema_description:"JavaScript 程序源码；最终结果赋值给 result 变量"`
}

// NewRunProgramTool 创建 run_program 工具（中风险）。
func NewRunProgramTool(rt *Runtime) (toolInvokable, error) {
	if rt == nil {
		rt = NewRuntime()
	}
	bridge := func(ctx context.Context, name string, params map[string]any) (string, error) {
		rc, ok := tools.RunContextFrom(ctx)
		if !ok || rc.InvokeTool == nil {
			return "", fmt.Errorf("编排工具缺少当前 Run 的工具策略")
		}
		if name == "run_program" {
			return "", fmt.Errorf("编排工具不能递归调用自身")
		}
		argsJSON, err := json.Marshal(params)
		if err != nil {
			return "", err
		}
		return rc.InvokeTool(ctx, name, string(argsJSON))
	}
	return newInferredTool("run_program", programDesc, rt, bridge)
}

// Run 在沙箱中执行程序并返回 result。
func (r *Runtime) Run(ctx context.Context, program string, bridge ToolBridge) (string, error) {
	if program == "" {
		return "", fmt.Errorf("%w: 程序不能为空", tools.ErrToolInput)
	}
	outerCtx := ctx

	vm := goja.New()

	// 超时中断
	ctx, cancel := context.WithTimeout(ctx, r.Timeout)
	defer cancel()
	stop := context.AfterFunc(ctx, func() {
		vm.Interrupt(ctx.Err())
	})
	defer stop()

	// 调用计数（防失控循环）
	calls := 0
	var operationFailure error

	// callTool 桥：同步阻塞直到工具返回
	callTool := func(call goja.FunctionCall) goja.Value {
		if err := ctx.Err(); err != nil {
			vm.Interrupt(err)
			return goja.Undefined()
		}
		calls++
		if calls > r.MaxCalls {
			// 中断 VM（比 panic 更可靠：goja 会转为运行错误返回）
			vm.Interrupt(fmt.Sprintf("工具调用次数超限（%d）", r.MaxCalls))
			return vm.ToValue(fmt.Sprintf("[PTC] 工具调用次数超限（%d）", r.MaxCalls))
		}
		if len(call.Arguments) < 1 {
			vm.Interrupt("callTool 需要参数 (name, params)")
			return vm.ToValue("[PTC] callTool 需要参数 (name, params)")
		}
		name := call.Arguments[0].String()
		params := map[string]any{}
		if len(call.Arguments) > 1 && !goja.IsUndefined(call.Arguments[1]) && !goja.IsNull(call.Arguments[1]) {
			exported := call.Arguments[1].Export()
			if m, ok := exported.(map[string]any); ok {
				params = m
			}
		}
		out, err := bridge(ctx, name, params)
		if err != nil {
			if errors.Is(err, tools.ErrOperationOutcome) || errors.Is(err, tools.ErrOperationEvidence) || errors.Is(err, tools.ErrWorkspaceIdentity) ||
				(outerCtx.Err() != nil && errors.Is(err, outerCtx.Err())) {
				operationFailure = err
				vm.Interrupt(err)
				return goja.Undefined()
			}
			// 工具失败不中断程序：把错误作为字符串返回，让模型程序自行处理
			out = fmt.Sprintf("[工具调用失败] %s: %v", name, err)
		}
		return vm.ToValue(out)
	}
	vm.Set("callTool", callTool)

	// 执行
	if _, err := vm.RunString(program); err != nil {
		if operationFailure != nil {
			return "", operationFailure
		}
		if outerErr := outerCtx.Err(); outerErr != nil {
			return "", outerErr
		}
		// 沙箱本地超时/死循环/脚本异常不包装 context.DeadlineExceeded 上抛，避免被误判为 provider_timeout 停轮。
		return "", fmt.Errorf("PTC 沙箱程序未完成（沙箱本地限制，非模型服务超时；已完成的 callTool 子调用仍然有效）: %s", storage.DiagnosticErrorText(err))
	}

	// 读取 result
	resultVal := vm.Get("result")
	if resultVal == nil || goja.IsUndefined(resultVal) {
		return "", fmt.Errorf("程序未设置 result 变量（已完成的 callTool 子调用仍然有效；请给全局 result 赋值后重试）")
	}
	exported := resultVal.Export()
	switch v := exported.(type) {
	case string:
		return v, nil
	default:
		b, err := json.Marshal(exported)
		if err != nil {
			return fmt.Sprintf("%v", exported), nil
		}
		return string(b), nil
	}
}
