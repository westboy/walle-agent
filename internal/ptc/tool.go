package ptc

import (
	"context"

	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
)

// toolInvokable 避免在接口签名里散落 import（可读性）。
type toolInvokable = tool.InvokableTool

// newInferredTool 用 utils.InferTool 创建 run_program 工具。
func newInferredTool(name, desc string, rt *Runtime, bridge ToolBridge) (tool.InvokableTool, error) {
	return utils.InferTool(name, desc, func(ctx context.Context, in runProgramInput) (string, error) {
		return rt.Run(ctx, in.Program, bridge)
	})
}

// 确保 tools 包被引用（RunProgramTool 的签名需要）。
var _ = tools.RiskLevel("")
