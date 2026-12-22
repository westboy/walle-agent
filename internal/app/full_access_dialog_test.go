package app

import (
	"strings"
	"testing"

	"walle-agent/internal/services"
	"walle-agent/internal/storage"
)

func TestFullAccessConfirmationDetailsStateScopeAndRisk(t *testing.T) {
	details := fullAccessConfirmationDetails(services.FullAccessPreviewDTO{
		ConversationTitle: "整理项目",
		Workspace:         `C:\work\project`,
		ModelRef:          "provider::model",
		Endpoint:          "https://example.test/v1",
		PresetID:          "default",
		Tools:             []string{"file_read", "shell_exec", "web_fetch"},
		Attachments:       []storage.AttachmentInfo{{ID: "a", Name: "需求.md", MediaType: "text/markdown", Size: 128}},
	}, "请整理测试结果")
	for _, expected := range []string{
		"仅授权这条消息，最长 30 分钟",
		"访问项目外文件、运行命令并联网",
		"工具可能把文件内容发送到当前模型或命令连接的服务",
		"项目  未分组",
		"对话  整理项目",
		`初始目录  C:\work\project`,
		"模型  provider::model",
		"端点  https://example.test/v1",
		"工具  file_read、shell_exec、web_fetch",
		"附件  需求.md",
		"消息摘要  请整理测试结果",
	} {
		if !strings.Contains(details, expected) {
			t.Fatalf("confirmation details missing %q:\n%s", expected, details)
		}
	}
	if strings.Contains(details, "选择「确定」") {
		t.Fatalf("confirmation must not name a fallback button: %s", details)
	}
}

func TestConfirmationLineRemovesControlCharacters(t *testing.T) {
	if got := confirmationLine("  title\nnext\tvalue  "); got != "title next value" {
		t.Fatalf("confirmationLine = %q", got)
	}
}

func TestFullAccessConfirmationDetailsDescribeSessionReuse(t *testing.T) {
	details := fullAccessConfirmationDetails(services.FullAccessPreviewDTO{SessionReuse: true, ConversationTitle: "会话", Workspace: `C:\work`}, "继续")
	for _, expected := range []string{"授权当前会话的普通消息和手动继续", "无固定时限", "停止生成或切换会话不会撤回权限", "可随时撤回"} {
		if !strings.Contains(details, expected) {
			t.Fatalf("session confirmation missing %q:\n%s", expected, details)
		}
	}
	if strings.Contains(details, "最长 30 分钟") {
		t.Fatalf("session confirmation retained legacy deadline: %s", details)
	}
}
