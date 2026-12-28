package builtin

import (
	"context"
	"encoding/json"
	"strings"

	"walle-agent/internal/tools"
	workspacepkg "walle-agent/internal/workspace"
)

// NewShellAdmission 返回 shell_exec 的调用级风险分类器。
// 只有服务端可证明的单一、无重定向/管道/变量展开的只读白名单命令降为低风险；
// 写操作、构建测试、复合命令、未知命令和解析不确定的命令保持静态高风险。
func NewShellAdmission() tools.AdmissionPolicy {
	return func(ctx context.Context, input json.RawMessage) tools.CallAdmission {
		var in shellExecInput
		if err := json.Unmarshal(input, &in); err != nil || strings.TrimSpace(in.Command) == "" {
			return tools.CallAdmission{Risk: tools.RiskHigh, Reason: "命令参数无法解析"}
		}
		workspaceDir, ok := tools.WorkspaceFrom(ctx, "")
		if !ok || workspaceDir == "" {
			return tools.CallAdmission{Risk: tools.RiskHigh, Reason: "未绑定工作区"}
		}
		commandDir, err := workspacepkg.ResolveProjectDirectory(workspaceDir, in.CWD)
		if err != nil {
			return tools.CallAdmission{Risk: tools.RiskHigh, Reason: "执行目录无效"}
		}
		verdict := workspacepkg.ClassifyShellReadOnly(workspaceDir, commandDir, in.Command)
		if !verdict.ReadOnly {
			return tools.CallAdmission{Risk: tools.RiskHigh, Reason: verdict.Reason}
		}
		return tools.CallAdmission{Risk: tools.RiskLow, ReadOnly: true, Reason: verdict.Reason}
	}
}
