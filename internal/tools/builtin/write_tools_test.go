package builtin

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/tool"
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

func TestFileWriteRecordsRunEvidence(t *testing.T) {
	ws := setupWorkspace(t)
	var gotRunID, gotWorkspace, gotPath string
	tl, err := NewFileWriteWithRecorder(ws, func(_ context.Context, file *storage.RunFile) error {
		gotRunID, gotWorkspace, gotPath = file.RunID, file.WorkspacePath, file.RelativePath
		if file.DiffState != "added" || file.Added != 1 || !strings.Contains(file.Diff, "+proof") {
			t.Fatalf("missing new file patch: %+v", file)
		}
		return nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := tools.WithRunContext(context.Background(), &tools.RunContext{RunID: "run-evidence", Workspace: ws})
	if _, err := tl.InvokableRun(ctx, `{"path":"evidence.txt","content":"proof"}`); err != nil {
		t.Fatal(err)
	}
	if gotRunID != "run-evidence" || gotWorkspace != ws || gotPath != "evidence.txt" {
		t.Fatalf("evidence callback = %q %q %q", gotRunID, gotWorkspace, gotPath)
	}
}

func TestFileWriteManagedEdit(t *testing.T) {
	ws := setupWorkspace(t)
	path := filepath.Join(ws, "README.v2.md")
	if err := os.WriteFile(path, []byte("first\r\n草案\r\nfirst\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var latest *storage.RunFile
	writer, err := NewFileWriteWithRecorder(ws, func(_ context.Context, file *storage.RunFile) error { latest = file; return nil }, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := tools.WithRunContext(t.Context(), &tools.RunContext{RunID: "test", Workspace: ws})
	for _, args := range []string{
		`{"path":"README.v2.md","oldText":"missing","content":"new"}`,
		`{"path":"README.v2.md","oldText":"first","content":"new"}`,
		`{"path":"README.v2.md","oldText":"","content":"new"}`,
		`{"path":"README.v2.md","oldText":"草案","append":true,"content":"new"}`,
		`{"path":"missing.txt","oldText":"missing","content":"new"}`,
	} {
		if _, err := writer.InvokableRun(ctx, args); !errors.Is(err, tools.ErrToolRejected) {
			t.Fatalf("invalid replacement error = %v, want ErrToolRejected: %s", err, args)
		}
	}
	if latest != nil {
		t.Fatal("invalid edit recorded")
	}
	if _, err := writer.InvokableRun(ctx, `{"path":"README.v2.md","oldText":"草案","content":"新版"}`); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "first\r\n新版\r\nfirst\r\n" {
		t.Fatalf("edit: %q %v", got, err)
	}
	if latest == nil || latest.Added != 1 || latest.Removed != 1 || !strings.Contains(latest.Diff, "-草案") {
		t.Fatalf("patch: %+v", latest)
	}
	if err := os.WriteFile(path, []byte("manual"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.InvokableRun(ctx, `{"path":"README.v2.md","content":"overwrite"}`); err == nil {
		t.Fatal("late write accepted")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "manual" {
		t.Fatalf("lost manual change: %q %v", got, err)
	}
}

func TestFileWriteRejectionReturnsToolResult(t *testing.T) {
	ws := setupWorkspace(t)
	writer, err := NewFileWrite(ws)
	if err != nil {
		t.Fatal(err)
	}
	registry := tools.NewRegistry()
	if err := registry.Register(tools.Entry{Name: "file_write", Tool: writer, Effect: tools.EffectReported}); err != nil {
		t.Fatal(err)
	}
	guarded, err := registry.WrapWhitelist([]string{"file_write"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := tools.WithRunContext(context.Background(), &tools.RunContext{
		PermissionMode: tools.PermAuto, WorkspaceMode: "bound", WorkspaceBound: true, Workspace: ws,
	})
	out, err := guarded[0].(*tools.GuardedTool).InvokableRun(ctx, `{"path":"README.md","oldText":"missing","content":"new"}`)
	if err != nil {
		t.Fatalf("recoverable file_write rejection escaped the tool boundary: %v", err)
	}
	if !strings.Contains(out, "[工具调用失败] file_write") || !strings.Contains(out, "原文未匹配或匹配多处") {
		t.Fatalf("unexpected tool result: %q", out)
	}
}

func TestSnapshotFailureStopsBeforeTruncate(t *testing.T) {
	ws := setupWorkspace(t)
	path := filepath.Join(ws, "original.txt")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	writer, err := NewFileWriteWithRecorder(ws, func(context.Context, *storage.RunFile) error {
		t.Fatal("failed write recorded")
		return nil
	}, func(text string) (string, error) {
		if text != "original" {
			t.Fatalf("wrong original: %q", text)
		}
		return "", errors.New("backup unavailable")
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := tools.WithRunContext(t.Context(), &tools.RunContext{RunID: "test", Workspace: ws})
	if _, err := writer.InvokableRun(ctx, `{"path":"original.txt","content":"after"}`); err == nil {
		t.Fatal("expected backup failure")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "original" {
		t.Fatalf("lost original: %q %v", got, err)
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

func TestBuiltinToolsUseRunWorkspace(t *testing.T) {
	workspace := t.TempDir()
	checkout := filepath.Join(workspace, "checkout")
	if err := os.Mkdir(checkout, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "result.txt"), []byte("main checkout"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(checkout, "result.txt"), []byte("child checkout"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := tools.WithRunContext(context.Background(), &tools.RunContext{Workspace: checkout})
	for _, tc := range []struct {
		name string
		make func(string) (tool.InvokableTool, error)
		args string
		want string
	}{
		{name: "read", make: NewFileRead, args: `{"path":"result.txt"}`, want: "child checkout"},
		{name: "grep", make: NewGrep, args: `{"pattern":"child checkout"}`, want: "result.txt:1:child checkout"},
		{name: "list", make: NewDirList, args: `{}`, want: "checkout/\n  result.txt"},
		{name: "write", make: NewFileWrite, args: `{"path":"result.txt","content":"child changed"}`, want: "已写入"},
		{name: "shell", make: NewShellExec, args: `{"command":"echo child shell > shell-result.txt"}`, want: "无输出"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry, err := tc.make(workspace)
			if err != nil {
				t.Fatal(err)
			}
			out, err := entry.InvokableRun(ctx, tc.args)
			if err != nil || !strings.Contains(out, tc.want) {
				t.Fatalf("expected output containing %q, got %q, %v", tc.want, out, err)
			}
		})
	}
	for name, want := range map[string]string{
		filepath.Join(workspace, "result.txt"):      "main checkout",
		filepath.Join(checkout, "result.txt"):       "child changed",
		filepath.Join(checkout, "shell-result.txt"): "child shell",
	} {
		got, err := os.ReadFile(name)
		if err != nil || strings.TrimSpace(string(got)) != want {
			t.Fatalf("file %s = %q, %v; want %q", name, got, err, want)
		}
	}
	if _, err := os.Stat(filepath.Join(workspace, "shell-result.txt")); !os.IsNotExist(err) {
		t.Fatalf("shell wrote outside its configured checkout: %v", err)
	}
}
