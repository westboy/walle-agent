// Package remote 提供 IM 远程控制：飞书事件订阅长连接 inbound（手机下发任务）与
// 飞书/企业微信群机器人 Webhook outbound（结果回推）。传输层（SDK/HTTP）可替换，
// 指令语义、配对绑定与任务下发规则在本包内保持可单测。
package remote

import "strings"

// 指令类型白名单：仅这些动词被接受，其余文本一律忽略（防滥用）。
const (
	CmdBind   = "bind"   // bind <配对码> 一次性配对
	CmdRun    = "run"    // run <提示词> 下发后台任务
	CmdStatus = "status" // status <任务ID前缀> 查询任务状态
	CmdList   = "list"   // list 最近任务
	CmdCancel = "cancel" // cancel <任务ID前缀> 取消任务
	CmdHelp   = "help"   // help 用法说明
)

// HelpText 是 help 指令的回复内容（指令白名单即此清单）。
const HelpText = `walle 远程指令：
bind <配对码> — 绑定本渠道（首次使用）
run <任务描述> — 下发后台任务，完成后回推结果
status <任务ID> — 查询任务状态（ID 可只给前 8 位）
list — 列出你最近下发的任务
cancel <任务ID> — 取消进行中的任务
help — 显示本帮助`

// Command 是解析后的 IM 指令。
type Command struct {
	Kind   string // bind / run / status / list / cancel / help
	Code   string // bind：配对码
	Prompt string // run：任务提示词（原文，去除动词）
	TaskID string // status / cancel：任务 ID 或其唯一前缀
}

// ParseCommand 解析一行指令文本；非指令文本返回 nil（调用方应静默忽略）。
// 飞书群聊消息可能携带 "@_user_1" 提及前缀，先剥离再解析。
func ParseCommand(text string) *Command {
	body := stripMentions(text)
	if body == "" {
		return nil
	}
	verb, rest := splitFirst(body)
	switch strings.ToLower(verb) {
	case "bind":
		return &Command{Kind: CmdBind, Code: strings.TrimSpace(rest)}
	case "run":
		return &Command{Kind: CmdRun, Prompt: strings.TrimSpace(rest)}
	case "status":
		return &Command{Kind: CmdStatus, TaskID: strings.TrimSpace(rest)}
	case "list":
		return &Command{Kind: CmdList}
	case "cancel":
		return &Command{Kind: CmdCancel, TaskID: strings.TrimSpace(rest)}
	case "help", "帮助", "？", "?":
		return &Command{Kind: CmdHelp}
	default:
		return nil
	}
}

// stripMentions 剥离飞书 @ 提及标记（@_user_xxx）并压缩空白。
func stripMentions(text string) string {
	var sb strings.Builder
	for _, field := range strings.Fields(text) {
		if strings.HasPrefix(field, "@_user_") || field == "@_all" {
			continue
		}
		sb.WriteString(field)
		sb.WriteByte(' ')
	}
	return strings.TrimSpace(sb.String())
}

// splitFirst 拆出首个词与其余部分。
func splitFirst(s string) (first, rest string) {
	idx := strings.IndexAny(s, " \t")
	if idx < 0 {
		return s, ""
	}
	return s[:idx], strings.TrimSpace(s[idx+1:])
}
