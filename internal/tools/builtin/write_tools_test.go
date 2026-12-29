package builtin

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"walle-agent/internal/gitdiff"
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

func TestFileWriteSchemaKeepsOldTextOptional(t *testing.T) {
	tl, err := NewFileWrite(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	info, err := tl.Info(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	params, err := info.ParamsOneOf.ToJSONSchema()
	if err != nil {
		t.Fatal(err)
	}
	for _, required := range params.Required {
		if required == "oldText" {
			t.Fatalf("file_write schema must not require oldText: %v", params.Required)
		}
	}
	if _, ok := params.Properties.Get("oldText"); !ok {
		t.Fatal("file_write schema must expose optional oldText property")
	}
}

func TestFileWriteEmptyOldTextMeansFullWrite(t *testing.T) {
	ws := setupWorkspace(t)
	writer, err := NewFileWrite(ws)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(ws, "empty-old-text.txt")
	for _, tc := range []struct {
		name string
		args string
		want string
	}{
		{name: "create", args: `{"path":"empty-old-text.txt","oldText":"","content":"first"}`, want: "first"},
		{name: "overwrite", args: `{"path":"empty-old-text.txt","oldText":"","content":"second"}`, want: "second"},
		{name: "append", args: `{"path":"empty-old-text.txt","oldText":"","content":"+third","append":true}`, want: "second+third"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := writer.InvokableRun(t.Context(), tc.args); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(path)
			if err != nil || string(got) != tc.want {
				t.Fatalf("file = %q, %v; want %q", got, err, tc.want)
			}
		})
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
	writer, err := NewFileWriteWithRecorder(ws, func(_ context.Context, file *storage.RunFile) error { latest = file; return nil }, func(string) (string, error) { return "before", nil })
	if err != nil {
		t.Fatal(err)
	}
	ctx := tools.WithRunContext(t.Context(), &tools.RunContext{RunID: "test", Workspace: ws})
	for _, args := range []string{
		`{"path":"README.v2.md","oldText":"missing","content":"new"}`,
		`{"path":"README.v2.md","oldText":"first","content":"new"}`,
		`{"path":"README.v2.md","oldText":"草案","append":true,"content":"new"}`,
	} {
		if _, err := writer.InvokableRun(ctx, args); err == nil {
			t.Fatal("invalid replacement accepted", args)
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
	if _, err := writer.InvokableRun(ctx, `{"path":"README.v2.md","content":"overwrite"}`); !errors.Is(err, tools.ErrToolRejected) || !errors.Is(err, gitdiff.ErrWriteConflict) || errors.Is(err, tools.ErrOperationScope) {
		t.Fatalf("late write error = %v, want ErrToolRejected and ErrWriteConflict", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "manual" {
		t.Fatalf("lost manual change: %q %v", got, err)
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
	out, err = invoke(t, tl, `{"command":"`+sleepCmd+`","timeout":1}`)
	if err != nil || !strings.Contains(out, "命令执行超时") {
		t.Fatalf("expected a model-visible timeout result, got %q, %v", out, err)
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

func TestFileWriteManagedEditNormalizesLineEndings(t *testing.T) {
	ws := setupWorkspace(t)
	path := filepath.Join(ws, "application.yml")
	original := "province-alias: 湖北省\r\n          province: hubei\r\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	writer, err := NewFileWrite(ws)
	if err != nil {
		t.Fatal(err)
	}
	out, err := invoke(t, writer, `{"path":"application.yml","oldText":"province-alias: 湖北省\n          province: hubei","content":"province-alias: 湖北省\n          province: hunan"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "换行兼容匹配") {
		t.Fatalf("missing normalized-match feedback: %q", out)
	}
	want := "province-alias: 湖北省\r\n          province: hunan\r\n"
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Fatalf("edited file = %q, %v; want %q", got, err, want)
	}
}

func TestFileWriteRejectsSnapshotExpansionBeforeWrite(t *testing.T) {
	ws := setupWorkspace(t)
	path := filepath.Join(ws, "x")
	original := "a\r\nb" + strings.Repeat("z", (512<<10)-4)
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	saved := 0
	writer, err := NewFileWriteWithRecorder(ws, func(context.Context, *storage.RunFile) error {
		t.Fatal("rejected edit recorded")
		return nil
	}, func(string) (string, error) {
		saved++
		return "hash", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := tools.WithRunContext(t.Context(), &tools.RunContext{RunID: "test", Workspace: ws})
	_, err = writer.InvokableRun(ctx, `{"path":"x","oldText":"a\nb","content":"X\n\nY"}`)
	if !errors.Is(err, tools.ErrToolRejected) || !errors.Is(err, gitdiff.ErrSnapshotLimit) {
		t.Fatalf("expanded edit error = %v", err)
	}
	if saved != 0 {
		t.Fatalf("backup called %d times", saved)
	}
	if got, _ := os.ReadFile(path); string(got) != original {
		t.Fatalf("rejected expansion changed file: %d bytes", len(got))
	}
}

func TestExternalDriftAllowsCurrentOldTextButRejectsStaleOldText(t *testing.T) {
	ws := setupWorkspace(t)
	path := filepath.Join(ws, "x")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	writer, err := NewFileWriteWithRecorder(ws, func(context.Context, *storage.RunFile) error { return nil }, func(string) (string, error) { return "hash", nil })
	if err != nil {
		t.Fatal(err)
	}
	reader, err := NewFileRead(ws)
	if err != nil {
		t.Fatal(err)
	}
	ctx := tools.WithRunContext(t.Context(), &tools.RunContext{RunID: "test", Workspace: ws})
	if _, err := writer.InvokableRun(ctx, `{"path":"x","oldText":"x","content":"new"}`); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("external"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 外部改动后仍拿漂移前的 oldText 修改：基于当前磁盘文本匹配不到，必须写前拒绝且不覆盖外部改动。
	if _, err := writer.InvokableRun(ctx, `{"path":"x","oldText":"absent-original","content":"stale"}`); !errors.Is(err, tools.ErrToolRejected) || errors.Is(err, tools.ErrOperationScope) {
		t.Fatalf("stale oldText after external drift = %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != "external" {
		t.Fatalf("stale oldText overwrote external content = %q", got)
	}
	if _, err := reader.InvokableRun(ctx, `{"path":"x"}`); err != nil {
		t.Fatal(err)
	}
	// 读取当前版本后基于当前文本提交 oldText：外部格式化/漂移由 rebase 归因吸收，局部修改直接成功。
	if _, err := writer.InvokableRun(ctx, `{"path":"x","oldText":"external","content":"edited"}`); err != nil {
		t.Fatalf("current oldText local edit after reread = %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != "edited" {
		t.Fatalf("edited file = %q, want edited", got)
	}
}

func TestFileWritePathErrorsAreRejected(t *testing.T) {
	ws := setupWorkspace(t)
	writer, err := NewFileWrite(ws)
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.txt")
	_, err = writer.InvokableRun(t.Context(), `{"path":"`+filepath.ToSlash(outside)+`","oldText":"x","content":"y"}`)
	if !errors.Is(err, tools.ErrToolRejected) {
		t.Fatalf("path error = %v, want ErrToolRejected", err)
	}
	if errors.Is(err, tools.ErrOperationScope) {
		t.Fatalf("ordinary path rejection must not invalidate the workspace: %v", err)
	}
	if strings.Contains(err.Error(), outside) {
		t.Fatalf("path rejection leaked the host path: %v", err)
	}
}

func TestFileWriteRunFilesRecordFailureDegradesAfterSuccess(t *testing.T) {
	ws := setupWorkspace(t)
	if err := os.WriteFile(filepath.Join(ws, "x"), []byte("a\r\nb\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	evidenceErr := errors.New("evidence unavailable")
	writer, err := NewFileWriteWithRecorder(ws, func(context.Context, *storage.RunFile) error { return evidenceErr }, func(string) (string, error) { return "before", nil })
	if err != nil {
		t.Fatal(err)
	}
	ctx := tools.WithRunContext(t.Context(), &tools.RunContext{RunID: "test", Workspace: ws})
	out, err := writer.InvokableRun(ctx, `{"path":"x","oldText":"a\nb","content":"c\nd"}`)
	// run_files 只是变更面板展示记录：写入已成功且已报 Succeeded，记录失败只降级为说明文本，不包 operation_evidence（§5.7）。
	if err != nil || !strings.Contains(out, "变更面板记录暂不可用") {
		t.Fatalf("run_files record failure must degrade to success notice: out=%q err=%v", out, err)
	}
	if got, _ := os.ReadFile(filepath.Join(ws, "x")); string(got) != "c\r\nd\r\n" {
		t.Fatalf("post-write evidence fixture = %q", got)
	}
}

func TestFileWriteOpenFailureRecordsNotStarted(t *testing.T) {
	ws := t.TempDir()
	if err := os.Mkdir(filepath.Join(ws, "target"), 0o755); err != nil {
		t.Fatal(err)
	}
	writer, err := NewFileWrite(ws)
	if err != nil {
		t.Fatal(err)
	}
	journal := &taskEffectReceiptJournal{}
	ctx := tools.WithRunContext(t.Context(), &tools.RunContext{
		PermissionMode: tools.PermAuto, RunID: "run", ConversationID: "conversation",
		Workspace: ws, WorkspaceMode: storage.WorkspaceBound, WorkspaceBound: true,
		OperationJournal: journal,
	})
	guard := &tools.GuardedTool{Entry: tools.Entry{
		Name: "file_write", Identity: "builtin:file_write", Risk: tools.RiskLow,
		Effect: tools.EffectReported, Tool: writer,
	}}
	out, err := guard.InvokableRun(ctx, `{"path":"target","content":"must not write"}`)
	if err != nil {
		t.Fatalf("pre-write open failure escaped the tool boundary: %v", err)
	}
	if !strings.Contains(out, "工具调用未执行") {
		t.Fatalf("output = %q", out)
	}
	if journal.result.Status != storage.TaskOperationFailed || !journal.result.NotStarted {
		t.Fatalf("open failure receipt = %+v", journal.result)
	}
}

func TestFileWriteReleasesPendingAfterPreWriteFailure(t *testing.T) {
	ws := t.TempDir()
	blocker := filepath.Join(ws, "blocker")
	if err := os.WriteFile(blocker, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	recorded := 0
	writer, err := NewFileWriteWithRecorder(ws, func(context.Context, *storage.RunFile) error {
		recorded++
		return nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	journal := &taskEffectReceiptJournal{}
	ctx := tools.WithRunContext(t.Context(), &tools.RunContext{
		PermissionMode: tools.PermAuto, RunID: "run", ConversationID: "conversation",
		Workspace: ws, WorkspaceMode: storage.WorkspaceBound, WorkspaceBound: true,
		OperationJournal: journal,
	})
	guard := &tools.GuardedTool{Entry: tools.Entry{
		Name: "file_write", Identity: "builtin:file_write", Risk: tools.RiskLow,
		Effect: tools.EffectReported, Tool: writer,
	}}
	args := `{"path":"blocker/child.txt","content":"after correction"}`
	if out, err := guard.InvokableRun(ctx, args); err != nil || !strings.Contains(out, "工具调用未执行") {
		t.Fatalf("first write = %q, %v", out, err)
	}
	if recorded != 0 {
		t.Fatalf("failed write recorded %d times", recorded)
	}
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	if out, err := guard.InvokableRun(ctx, args); err != nil || !strings.Contains(out, "已写入") {
		t.Fatalf("corrected write = %q, %v", out, err)
	}
	if got, err := os.ReadFile(filepath.Join(ws, "blocker", "child.txt")); err != nil || string(got) != "after correction" {
		t.Fatalf("corrected file = %q, %v", got, err)
	}
	if recorded != 1 {
		t.Fatalf("successful write recorded %d times", recorded)
	}
}

func TestFileWriteEffectErrorRechecksFullAccessScope(t *testing.T) {
	ctx := tools.WithRunContext(context.Background(), &tools.RunContext{
		FullAccess: &tools.FullAccessGrant{},
		ValidateFullAccessSession: func(context.Context) error {
			return errors.New("revoked")
		},
	})
	err := fileWriteAfterEffectError(ctx, errors.New("handle closed"))
	// 写后效果未确认时撤权：保留 unknown 普通错误供回执审计与现场核对，不谎称未执行、不冒充工作区身份失效或 operation_evidence。
	if err == nil || !strings.Contains(err.Error(), "完全访问授权校验未通过") ||
		errors.Is(err, tools.ErrToolRejected) || errors.Is(err, tools.ErrToolNotStarted) ||
		errors.Is(err, tools.ErrOperationScope) || errors.Is(err, tools.ErrWorkspaceIdentity) ||
		errors.Is(err, tools.ErrOperationEvidence) || errors.Is(err, tools.ErrOperationOutcome) {
		t.Fatalf("revocation error = %v", err)
	}
}

func TestFileWriteRejectsNullOldText(t *testing.T) {
	ws := setupWorkspace(t)
	path := filepath.Join(ws, "x.txt")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	writer, err := NewFileWrite(ws)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.InvokableRun(t.Context(), `{"path":"x.txt","oldText":null,"content":"new"}`); err == nil {
		t.Fatal("oldText null was accepted")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "old" {
		t.Fatalf("null oldText changed file: %q, %v", got, err)
	}
}

func TestFileReadRejectsOversizedFile(t *testing.T) {
	ws := setupWorkspace(t)
	if err := os.WriteFile(filepath.Join(ws, "large.txt"), []byte(strings.Repeat("x", maxFileReadBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	reader, err := NewFileRead(ws)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reader.InvokableRun(t.Context(), `{"path":"large.txt"}`); err == nil || !strings.Contains(err.Error(), "超过") {
		t.Fatalf("oversized read error = %v", err)
	}
}

func TestGrepDirectOversizedFileIsSkipped(t *testing.T) {
	ws := setupWorkspace(t)
	if err := os.WriteFile(filepath.Join(ws, "large.txt"), []byte(strings.Repeat("x", maxGrepFileBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	grepTool, err := NewGrep(ws)
	if err != nil {
		t.Fatal(err)
	}
	out, err := grepTool.InvokableRun(t.Context(), `{"path":"large.txt","pattern":"x"}`)
	if err != nil || !strings.Contains(out, "无匹配") {
		t.Fatalf("oversized grep = %q, %v", out, err)
	}
}

func TestTruncatePreservesUTF8(t *testing.T) {
	out := truncate(strings.Repeat("a", maxOutputChars-1) + "中")
	if !utf8.ValidString(out) || !strings.Contains(out, "已截断") {
		t.Fatalf("truncate produced invalid UTF-8: %q", out)
	}
}

func TestFileWriteAllowsVerifiedBinaryOverwrite(t *testing.T) {
	ws := setupWorkspace(t)
	path := filepath.Join(ws, "binary.dat")
	if err := os.WriteFile(path, []byte{0, 1, 2}, 0o600); err != nil {
		t.Fatal(err)
	}
	writer, err := NewFileWrite(ws)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.InvokableRun(t.Context(), `{"path":"binary.dat","content":"new"}`); err != nil {
		t.Fatalf("verified binary overwrite failed: %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "new" {
		t.Fatalf("verified binary target = %q, %v", got, err)
	}
}
