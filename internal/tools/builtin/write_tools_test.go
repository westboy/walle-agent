package builtin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFileWriteTool(t *testing.T) {
	ws := setupWorkspace(t)
	tl, err := NewFileWrite(ws)
	if err != nil {
		t.Fatal(err)
	}

	// 新建 + 自动建目录
	out, err := invoke(t, tl, `{"path":"out/new.txt","content":"hello"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "已写入") {
		t.Fatalf("unexpected: %s", out)
	}
	data, err := os.ReadFile(filepath.Join(ws, "out/new.txt"))
	if err != nil || string(data) != "hello" {
		t.Fatalf("file not written: %v %q", err, data)
	}

	// 追加
	if _, err := invoke(t, tl, `{"path":"out/new.txt","content":" world","append":true}`); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(filepath.Join(ws, "out/new.txt"))
	if string(data) != "hello world" {
		t.Fatalf("append failed: %q", data)
	}

	// 覆盖
	if _, err := invoke(t, tl, `{"path":"out/new.txt","content":"reset"}`); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(filepath.Join(ws, "out/new.txt"))
	if string(data) != "reset" {
		t.Fatalf("overwrite failed: %q", data)
	}

	// workspace 外拒绝
	outside := filepath.Join(t.TempDir(), "evil.txt")
	if _, err := invoke(t, tl, `{"path":"`+filepath.ToSlash(outside)+`","content":"x"}`); err == nil {
		t.Fatal("expected outside rejection")
	}
}

func TestShellExecTool(t *testing.T) {
	ws := setupWorkspace(t)
	tl, err := NewShellExec(ws)
	if err != nil {
		t.Fatal(err)
	}

	// 正常命令（跨平台）
	cmd := "echo hello-shell"
	if os.PathSeparator == '\\' {
		cmd = "echo hello-shell"
	}
	out, err := invoke(t, tl, `{"command":"`+cmd+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "hello-shell") {
		t.Fatalf("unexpected shell output: %s", out)
	}

	// cwd 应为 workspace：创建文件后应落在 ws 内
	if _, err := invoke(t, tl, `{"command":"echo x > _probe.txt"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(ws, "_probe.txt")); err != nil {
		t.Fatalf("command did not run in workspace: %v", err)
	}

	// 非零退出码：不作为 error 返回（退出码写入输出，让模型自行调整——
	// M3 真机测试修复的行为：工具 error 会中断整个 ADK Run）
	out, err = invoke(t, tl, `{"command":"exit 3"}`)
	if err != nil {
		t.Fatalf("non-zero exit should not error, got %v", err)
	}
	if !strings.Contains(out, "退出码非零") {
		t.Fatalf("exit code should be reported in output: %q", out)
	}

	// 超时
	start := time.Now()
	sleepCmd := "sleep 5"
	if os.PathSeparator == '\\' {
		sleepCmd = "ping -n 6 127.0.0.1"
	}
	_, err = invoke(t, tl, `{"command":"`+sleepCmd+`","timeout":1}`)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout error, got %v", err)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatal("timeout did not kill command promptly")
	}
}
