package main

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"walle-agent/internal/storage"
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
		{"maintenance", "-h"},
		{"maintenance", "help"},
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

func TestCmdRunRejectsInvalidWorkspace(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	t.Setenv("WALLE_WORKSPACE", t.TempDir())
	err := cmdRun([]string{"--prompt", "hello", "--model", "p::m", "--workspace", filepath.Join(t.TempDir(), "missing")})
	if err == nil || !strings.Contains(err.Error(), "无效的工作目录") {
		t.Fatalf("cmdRun invalid workspace error = %v", err)
	}
}

func TestCmdRunReportsBusyDataDir(t *testing.T) {
	dir := t.TempDir()
	lock, err := storage.AcquireExecutionLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	t.Setenv("WALLE_DATA_DIR", dir)

	err = cmdRun([]string{"--prompt", "hello", "--model", "p::m"})
	if !errors.Is(err, storage.ErrDataDirBusy) {
		t.Fatalf("cmdRun error = %v, want ErrDataDirBusy", err)
	}
	var busy *storage.DataDirBusyError
	if !errors.As(err, &busy) {
		t.Fatalf("cmdRun error = %T, want DataDirBusyError", err)
	}
	want, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	if busy.Dir != want {
		t.Fatalf("busy data dir = %q, want %q", busy.Dir, want)
	}
}
