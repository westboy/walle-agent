package app

import (
	"strings"
	"testing"
	"unicode/utf8"

	"walle-agent/internal/services"
	"walle-agent/internal/storage"
)

func TestFullAccessConfirmationKeepsOneShortWarning(t *testing.T) {
	preview := services.FullAccessPreviewDTO{
		SessionReuse: true,
		Tools:        []string{"file_read", "file_write", "shell_exec", "web_fetch"},
	}
	details := fullAccessConfirmationDetails(preview)
	for _, want := range []string{"当前会话", "读写本机文件", "运行命令", "联网", "文件内容可能发给模型或其他服务"} {
		if !strings.Contains(details, want) {
			t.Fatalf("confirmation missing %q: %s", want, details)
		}
	}
	if strings.ContainsAny(details, "\r\n") || strings.Count(details, "。") != 1 || utf8.RuneCountInString(details) > 50 {
		t.Fatalf("expected one short warning, got %q", details)
	}
	if fullAccessConfirmationTitle != "允许完全访问？" || strings.Contains(details, "30 分钟") {
		t.Fatalf("unexpected session prompt: %s %s", fullAccessConfirmationTitle, details)
	}

	preview.ProjectName = "示例项目"
	preview.ConversationTitle = "对话\n标题"
	preview.TaskTitle = "继续任务"
	preview.Workspace = `C:\work\example`
	preview.ModelRef = "provider::model"
	preview.Endpoint = "https://example.test/v1"
	preview.PresetID = "standard"
	preview.Attachments = []storage.AttachmentInfo{{Name: "需求.md"}}
	preview.Tools = append(preview.Tools, strings.Repeat("extra_tool", 100))
	if got := fullAccessConfirmationDetails(preview); got != details {
		t.Fatal("request metadata or tool names changed the short warning")
	}
}

func TestFullAccessConfirmationReflectsAvailableActions(t *testing.T) {
	for _, tc := range []struct {
		tools []string
		want  string
	}{
		{[]string{"file_read", "web_fetch"}, "读取本机文件并联网"},
		{[]string{"file_write"}, "写入本机文件"},
		{[]string{"grep", "file_write"}, "读写本机文件"},
		{[]string{"web_fetch"}, "联网"},
		{[]string{"dir_list"}, "查看本机目录"},
		{[]string{"shell_exec"}, "读写本机文件、运行命令并联网"},
		{[]string{"load_skill"}, "使用已启用的工具"},
	} {
		details := fullAccessConfirmationDetails(services.FullAccessPreviewDTO{SessionReuse: true, Tools: tc.tools})
		if !strings.Contains(details, "可直接"+tc.want+"，") {
			t.Errorf("tools %v: unexpected scope in %q", tc.tools, details)
		}
	}
}

func TestFullAccessConfirmationKeepsSingleMessageLimit(t *testing.T) {
	details := fullAccessConfirmationDetails(services.FullAccessPreviewDTO{Tools: []string{"file_read"}})
	if !strings.Contains(details, "仅限这条消息（最长 30 分钟）") || strings.Contains(details, "当前会话") {
		t.Fatalf("unexpected single-message scope: %s", details)
	}
}
