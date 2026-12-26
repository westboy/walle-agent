package agent

import (
	"strings"

	"walle-agent/internal/provider"
	"walle-agent/internal/tools"
)

const runtimeContextBudget = 150

// RuntimeInfo 是应用装配层注入的稳定运行事实，Agent 不直接读取进程全局构建变量。
type RuntimeInfo struct {
	AppName        string
	Version        string
	Commit         string
	BuildDate      string
	GOOS           string
	GOARCH         string
	GoVersion      string
	CurrentDate    string
	ProgressSchema string
}

func runtimeContextInstruction(info RuntimeInfo, workspaceBound bool, permission tools.PermissionMode, presetID, hostSummary string) string {
	if info.AppName == "" && info.Version == "" && info.Commit == "" && info.GOOS == "" && info.GOARCH == "" && info.GoVersion == "" && info.CurrentDate == "" {
		return ""
	}
	appName := promptValue(info.AppName, 24)
	if appName == "" {
		appName = "walle"
	}
	version := promptValue(info.Version, 40)
	if version == "" {
		version = "dev"
	}
	appLine := appName + " " + version
	if commit := promptValue(info.Commit, 12); commit != "" {
		appLine += " (commit " + commit + ")"
	}
	if platform := promptValue(info.GOOS+"/"+info.GOARCH, 40); platform != "/" {
		appLine += " · " + platform
	}
	if goVersion := promptValue(info.GoVersion, 40); goVersion != "" {
		appLine += " · " + goVersion
	}

	lines := []string{"## 运行环境", appLine}
	if date := promptValue(info.CurrentDate, 10); date != "" {
		lines = append(lines, "当前日期："+date)
	}
	workspaceState := "未绑定"
	if workspaceBound {
		workspaceState = "已绑定"
	}
	contextLine := "工作区：" + workspaceState
	if permission != "" {
		contextLine += "；权限：" + promptValue(string(permission), 16)
	}
	if id := promptValue(presetID, 24); id != "" {
		contextLine += "；模式：" + id
	}
	lines = append(lines, contextLine)
	if summary := promptValue(hostSummary, 120); summary != "" {
		lines = append(lines, summary)
	}
	if schema := promptValue(info.ProgressSchema, 24); schema != "" {
		lines = append(lines, "进度格式："+schema)
	}
	return fitRuntimeLines(lines)
}

func fitRuntimeLines(lines []string) string {
	full := strings.Join(lines, "\n")
	if provider.EstimateTextTokens(full) <= runtimeContextBudget {
		return full
	}
	const marker = "（运行环境简报已截断）"
	current := lines[0]
	for _, line := range lines[1:] {
		if provider.EstimateTextTokens(current+"\n"+line+"\n"+marker) <= runtimeContextBudget {
			current += "\n" + line
			continue
		}
		break
	}
	if provider.EstimateTextTokens(current+"\n"+marker) <= runtimeContextBudget {
		current += "\n" + marker
	}
	return current
}

func promptValue(value string, maxRunes int) string {
	value = strings.TrimSpace(value)
	value = strings.ReplaceAll(value, "\r", " ")
	value = strings.ReplaceAll(value, "\n", " ")
	runes := []rune(value)
	if len(runes) > maxRunes {
		value = string(runes[:maxRunes])
	}
	return value
}
