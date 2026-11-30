package main

import (
	"strings"
	"testing"
)

// TestDispatchHelp 覆盖子命令分发的帮助与未知命令契约：
// help/--help 打印用法并成功退出；未知子命令返回错误。
func TestDispatchHelp(t *testing.T) {
	for _, args := range [][]string{
		{"help"},
		{"--help"},
		{"-h"},
		{"serve", "-h"},
		{"run", "-h"},
		{"update", "-h"},
	} {
		if err := run(args); err != nil {
			t.Fatalf("run(%v) = %v, want nil", args, err)
		}
	}
	err := run([]string{"nosuchcmd"})
	if err == nil || !strings.Contains(err.Error(), "未知子命令") {
		t.Fatalf("unknown command err = %v", err)
	}
}

// TestDispatchRunRequiresPrompt 覆盖 run 的必填校验：缺 --prompt 直接报错，
// 不进入装配（快速失败）。
func TestDispatchRunRequiresPrompt(t *testing.T) {
	err := run([]string{"run"})
	if err == nil || !strings.Contains(err.Error(), "--prompt") {
		t.Fatalf("expected prompt required error, got %v", err)
	}
}
