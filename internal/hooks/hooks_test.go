package hooks

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeHooksFile(t *testing.T, dir, content string) {
	t.Helper()
	os.MkdirAll(dir, 0o755)
	if err := os.WriteFile(filepath.Join(dir, "hooks.json"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadMergeAndDefaults(t *testing.T) {
	userDir := t.TempDir()
	projDir := t.TempDir()

	writeHooksFile(t, userDir, `{"hooks":[{"event":"PreToolUse","command":"echo user"}]}`)
	writeHooksFile(t, projDir, `{"hooks":[{"event":"PreToolUse","matcher":"shell_exec","command":"echo proj","timeoutMs":1000}]}`)

	e, err := Load(userDir, projDir, filepath.Join(t.TempDir(), "missing"))
	if err != nil {
		t.Fatal(err)
	}
	configs := e.config[EventPreToolUse]
	if len(configs) != 2 {
		t.Fatalf("expected 2 merged configs, got %d", len(configs))
	}
	if configs[0].Matcher != "*" {
		t.Fatalf("default matcher should be *, got %s", configs[0].Matcher)
	}
	if configs[0].TimeoutMs != 5000 {
		t.Fatalf("default timeout should be 5000, got %d", configs[0].TimeoutMs)
	}
	if configs[1].Matcher != "shell_exec" || configs[1].TimeoutMs != 1000 {
		t.Fatalf("unexpected second config: %+v", configs[1])
	}
}

func TestLoadNoFiles(t *testing.T) {
	e, err := Load(filepath.Join(t.TempDir(), "a"), filepath.Join(t.TempDir(), "b"))
	if err != nil {
		t.Fatalf("missing files should not error: %v", err)
	}
	if e.HasHooks(EventPreToolUse) {
		t.Fatal("expected no hooks")
	}
}

func TestRunPreBlockAndMatcher(t *testing.T) {
	dir := t.TempDir()
	// exit 1 → 拦截；仅匹配 shell_exec
	writeHooksFile(t, dir, `{"hooks":[{"event":"PreToolUse","matcher":"shell_exec","command":"exit 1"}]}`)
	e, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	// 匹配的工具被拦截
	if err := e.RunPre(ctx, HookContext{Event: EventPreToolUse, Tool: "shell_exec", Input: json.RawMessage(`{"command":"ls"}`)}); err == nil {
		t.Fatal("expected shell_exec to be blocked")
	}
	// 不匹配的工具放行
	if err := e.RunPre(ctx, HookContext{Event: EventPreToolUse, Tool: "file_read"}); err != nil {
		t.Fatalf("file_read should pass: %v", err)
	}
}

func TestRunPrePassAndPost(t *testing.T) {
	dir := t.TempDir()
	writeHooksFile(t, dir, `{"hooks":[
		{"event":"PreToolUse","command":"exit 0"},
		{"event":"PostToolUse","command":"exit 0"}
	]}`)
	e, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := e.RunPre(ctx, HookContext{Event: EventPreToolUse, Tool: "any"}); err != nil {
		t.Fatalf("exit 0 should pass: %v", err)
	}
	// Post 不阻断（即使命令失败也不返回错误）
	e.RunPost(ctx, HookContext{Event: EventPostToolUse, Tool: "any", Output: "x"})
}

func TestRunPostResultPreservesProcessExit(t *testing.T) {
	dir := t.TempDir()
	writeHooksFile(t, dir, `{"hooks":[{"event":"PostToolUse","command":"exit 7"}]}`)
	engine, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	var exited *exec.ExitError
	if err := engine.RunPostResult(context.Background(), HookContext{Event: EventPostToolUse, Tool: "tested"}); !errors.As(err, &exited) || exited.ExitCode() != 7 {
		t.Fatalf("hook process result = %v", err)
	}
}

func TestRunPreCanceledBeforeStartDoesNotLaunchHook(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "hook-ran")
	config, err := json.Marshal(map[string]any{"hooks": []map[string]any{{
		"event": "PreToolUse", "command": "echo ran > \"" + filepath.ToSlash(marker) + "\"",
	}}})
	if err != nil {
		t.Fatal(err)
	}
	writeHooksFile(t, dir, string(config))
	e, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := e.RunPre(ctx, HookContext{Tool: "any"}); err == nil {
		t.Fatal("canceled hook must return an error")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("hook process started after cancellation: %v", err)
	}
}

func TestRunPreTimeout(t *testing.T) {
	dir := t.TempDir()
	// 睡眠命令 + 1 秒超时（跨平台：Windows 用 ping，其他用 sleep）
	sleepCmd := "sleep 5"
	if os.PathSeparator == '\\' {
		sleepCmd = "ping -n 6 127.0.0.1"
	}
	writeHooksFile(t, dir, `{"hooks":[{"event":"PreToolUse","command":"`+sleepCmd+`","timeoutMs":1000}]}`)
	e, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	err = e.RunPre(context.Background(), HookContext{Event: EventPreToolUse, Tool: "t"})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("timeout should surface as block")
	}
	if elapsed > 4*time.Second {
		t.Fatalf("timeout not enforced, took %v", elapsed)
	}
}

func TestRunCommandLargeOutputIsBoundedAndMarked(t *testing.T) {
	command := "i=0; while [ $i -lt 2000 ]; do echo 12345678901234567890; i=$((i+1)); done"
	if os.PathSeparator == '\\' {
		command = "for /l %i in (1,1,2000) do @echo 12345678901234567890"
	}
	out, err := runCommand(context.Background(), command, nil)
	if err != nil {
		t.Fatalf("large-output command: %v", err)
	}
	if !strings.Contains(out, "已截断") {
		t.Fatalf("missing truncation marker in %q", out)
	}
	if len(out) > 16*1024+128 {
		t.Fatalf("returned output is not bounded: %d bytes", len(out))
	}
}

func TestDigestForToolsBindsHooksWithoutExposingCommands(t *testing.T) {
	engine := &Engine{config: map[string][]HookConfig{
		EventPreToolUse: {{Event: EventPreToolUse, Matcher: "file_write", Command: "secret-command --token value", TimeoutMs: 5000}},
	}}
	first := engine.DigestForTools([]string{"file_write"})
	second := engine.DigestForTools([]string{"file_write"})
	if first == "" || first != second || strings.Contains(first, "secret-command") {
		t.Fatalf("hook digest is unstable or exposes command: %q", first)
	}
	engine.config[EventPreToolUse][0].Command = "different-command"
	if changed := engine.DigestForTools([]string{"file_write"}); changed == first {
		t.Fatal("hook command change did not change digest")
	}
	if unrelated := engine.DigestForTools([]string{"file_read"}); unrelated == first {
		t.Fatal("unrelated tool inherited hook digest")
	}
}
