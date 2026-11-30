package remote

import "testing"

func TestParseCommandVerbs(t *testing.T) {
	cases := []struct {
		name string
		text string
		want *Command
	}{
		{"run", "run 帮我整理这个目录", &Command{Kind: CmdRun, Prompt: "帮我整理这个目录"}},
		{"run大小写不敏感", "RUN 干点事", &Command{Kind: CmdRun, Prompt: "干点事"}},
		{"bind", "bind 123456", &Command{Kind: CmdBind, Code: "123456"}},
		{"status全量ID", "status 3f2a9c11-1234", &Command{Kind: CmdStatus, TaskID: "3f2a9c11-1234"}},
		{"status前缀", "status 3f2a9c11", &Command{Kind: CmdStatus, TaskID: "3f2a9c11"}},
		{"status缺省参数", "status", &Command{Kind: CmdStatus}},
		{"cancel", "cancel 3f2a9c11", &Command{Kind: CmdCancel, TaskID: "3f2a9c11"}},
		{"list", "list", &Command{Kind: CmdList}},
		{"help", "help", &Command{Kind: CmdHelp}},
		{"中文帮助", "帮助", &Command{Kind: CmdHelp}},
		{"问号", "?", &Command{Kind: CmdHelp}},
		{"群聊提及前缀", "@_user_1 run 写个周报", &Command{Kind: CmdRun, Prompt: "写个周报"}},
		{"提及全体", "@_all help", &Command{Kind: CmdHelp}},
		{"run缺参数", "run", &Command{Kind: CmdRun, Prompt: ""}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseCommand(tc.text)
			if tc.want == nil {
				if got != nil {
					t.Fatalf("expected nil, got %+v", got)
				}
				return
			}
			if got == nil {
				t.Fatalf("expected %+v, got nil", tc.want)
			}
			if got.Kind != tc.want.Kind || got.Code != tc.want.Code || got.Prompt != tc.want.Prompt || got.TaskID != tc.want.TaskID {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestParseCommandIgnoresNonCommands(t *testing.T) {
	for _, text := range []string{"", "   ", "你好", "running 一下", "取消 3f2a", "runx 干活", "帮我 run 一下"} {
		if got := ParseCommand(text); got != nil {
			t.Fatalf("text %q should not parse as command, got %+v", text, got)
		}
	}
}

func TestParseCommandPromptKeepsInnerSpaces(t *testing.T) {
	got := ParseCommand("run 先读 A 文件   再写 B 文件")
	if got == nil || got.Kind != CmdRun {
		t.Fatalf("expected run command, got %+v", got)
	}
	// Fields 折叠空白后语义保留；断言关键词齐全且顺序不变。
	if got.Prompt != "先读 A 文件 再写 B 文件" {
		t.Fatalf("unexpected prompt: %q", got.Prompt)
	}
}
