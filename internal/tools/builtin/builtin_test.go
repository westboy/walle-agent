package builtin

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/tool"
)

func setupWorkspace(t *testing.T) string {
	t.Helper()
	ws := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(ws, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module demo\n\ngo 1.25\n")
	write("main.go", "package main\n\nfunc main() {\n\tprintln(\"hello walle\")\n}\n")
	write("src/util.go", "package src\n\nfunc Add(a, b int) int { return a + b }\n")
	write("src/data.bin", string([]byte{0x00, 0x01, 0x02}))
	write("README.md", "# demo\n\nA test project.\n")
	return ws
}

func invoke(t *testing.T, tl tool.InvokableTool, args string) (string, error) {
	t.Helper()
	return tl.InvokableRun(context.Background(), args)
}

func TestUnboundRunRejectsFileTool(t *testing.T) {
	workspace := setupWorkspace(t)
	fileRead, err := NewFileRead(workspace)
	if err != nil {
		t.Fatal(err)
	}
	ctx := tools.WithRunContext(context.Background(), &tools.RunContext{
		WorkspaceMode: "unbound", WorkspaceBound: true, Workspace: workspace,
	})
	if _, err := fileRead.InvokableRun(ctx, `{"path":"main.go"}`); err == nil {
		t.Fatal("unbound run must not execute a workspace file tool")
	}
}

func TestFileReadTool(t *testing.T) {
	ws := setupWorkspace(t)
	tl, err := NewFileRead(ws)
	if err != nil {
		t.Fatal(err)
	}

	out, err := invoke(t, tl, `{"path":"main.go"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "hello walle") || !strings.Contains(out, "1\t") {
		t.Fatalf("unexpected output: %s", out)
	}

	out, err = invoke(t, tl, `{"path":"main.go","limit":2}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "已截断") {
		t.Fatalf("expected truncation hint: %s", out)
	}

	if _, err := invoke(t, tl, `{"path":"src/data.bin"}`); err == nil {
		t.Fatal("expected binary rejection")
	}

	outside := filepath.Join(t.TempDir(), "x.txt")
	os.WriteFile(outside, []byte("x"), 0o644)
	if _, err := invoke(t, tl, `{"path":"`+filepath.ToSlash(outside)+`"}`); err == nil {
		t.Fatal("expected outside-workspace rejection")
	}
}

func TestFileReadMissingThroughGuardReturnsToolResult(t *testing.T) {
	ws := setupWorkspace(t)
	native, err := NewFileRead(ws)
	if err != nil {
		t.Fatal(err)
	}
	registry := tools.NewRegistry()
	if err := registry.Register(tools.Entry{Name: "file_read", Tool: native, Risk: tools.RiskLow, Effect: tools.EffectNone}); err != nil {
		t.Fatal(err)
	}
	guarded, err := registry.WrapWhitelist([]string{"file_read"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := tools.WithRunContext(context.Background(), &tools.RunContext{
		PermissionMode: tools.PermAuto, WorkspaceMode: "bound", WorkspaceBound: true, Workspace: ws,
	})
	out, err := guarded[0].(*tools.GuardedTool).InvokableRun(ctx, `{"path":"missing.go"}`)
	if err != nil {
		t.Fatalf("missing file must not escape the tool boundary: %v", err)
	}
	if !strings.Contains(out, "文件不存在") || !strings.Contains(out, "missing.go") {
		t.Fatalf("unexpected missing-file tool result: %q", out)
	}
}

func TestDirListTool(t *testing.T) {
	ws := setupWorkspace(t)
	tl, err := NewDirList(ws)
	if err != nil {
		t.Fatal(err)
	}
	out, err := invoke(t, tl, `{"path":".","depth":2}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"src/", "util.go", "go.mod", "README.md"} {
		if !strings.Contains(out, want) {
			t.Fatalf("dir_list missing %q in:\n%s", want, out)
		}
	}
}

func TestGrepTool(t *testing.T) {
	ws := setupWorkspace(t)
	tl, err := NewGrep(ws)
	if err != nil {
		t.Fatal(err)
	}

	out, err := invoke(t, tl, `{"pattern":"func Add"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "src/util.go:3") {
		t.Fatalf("unexpected grep output: %s", out)
	}

	out, err = invoke(t, tl, `{"pattern":"func Add","glob":"*.md"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "无匹配") {
		t.Fatalf("expected no match with glob filter: %s", out)
	}

	// 二进制文件被跳过，不应报错
	if _, err := invoke(t, tl, `{"pattern":"."}`); err != nil {
		t.Fatalf("grep over binary files should not fail: %v", err)
	}
}

func TestExtractText(t *testing.T) {
	html := `<html><head><style>body{color:red}</style></head><body><article><h1>Title</h1><p>Hello &amp; welcome</p><script>alert(1)</script></article></body></html>`
	got := extractText(html)
	if !strings.Contains(got, "Title") || !strings.Contains(got, "Hello & welcome") {
		t.Fatalf("unexpected extraction: %q", got)
	}
	if strings.Contains(got, "alert") || strings.Contains(got, "color:red") {
		t.Fatalf("script/style leaked: %q", got)
	}
}

func TestShellExecLargeOutputIsBounded(t *testing.T) {
	workspace := setupWorkspace(t)
	tl, err := NewShellExec(workspace)
	if err != nil {
		t.Fatal(err)
	}
	command := "i=0; while [ $i -lt 4000 ]; do echo 12345678901234567890; i=$((i+1)); done"
	if os.PathSeparator == '\\' {
		command = "for /l %i in (1,1,4000) do @echo 12345678901234567890"
	}
	ctx := tools.WithRunContext(context.Background(), &tools.RunContext{
		Workspace: workspace, WorkspaceMode: "bound", WorkspaceBound: true,
	})
	out, err := tl.InvokableRun(ctx, `{"command":"`+command+`"}`)
	if err != nil {
		t.Fatalf("large-output shell: %v", err)
	}
	if !strings.Contains(out, "已截断") {
		t.Fatalf("missing truncation marker in %q", out)
	}
	if len(out) > maxShellOutput+128 {
		t.Fatalf("returned output is not bounded: %d bytes", len(out))
	}
}

type grepErrorFS struct{}

func (grepErrorFS) Open(string) (fs.File, error) { return nil, errors.New("injected walk failure") }

func TestGrepInFSErrors(t *testing.T) {
	ctx := context.Background()
	re := regexp.MustCompile("match")
	display := func(path string) string { return path }
	readFrom := func(fsys fs.FS) func(string) ([]byte, error) {
		return func(path string) ([]byte, error) { return fs.ReadFile(fsys, path) }
	}

	t.Run("invalid glob", func(t *testing.T) {
		_, err := grepInFS(ctx, fstest.MapFS{}, ".", re, "[", readFrom(fstest.MapFS{}), display)
		if err == nil || !strings.Contains(err.Error(), "glob") {
			t.Fatalf("invalid glob error = %v", err)
		}
	})

	t.Run("read failure is not no match", func(t *testing.T) {
		files := fstest.MapFS{"bad.txt": {Data: []byte("match")}}
		read := func(path string) ([]byte, error) { return nil, errors.New("injected read failure") }
		_, err := grepInFS(ctx, files, ".", re, "", read, display)
		if err == nil || !strings.Contains(err.Error(), "bad.txt") || strings.Contains(err.Error(), "无匹配") {
			t.Fatalf("read failure error = %v", err)
		}
	})

	t.Run("partial matches cannot hide failure", func(t *testing.T) {
		files := fstest.MapFS{"good.txt": {Data: []byte("match")}, "bad.txt": {Data: []byte("match")}}
		read := func(path string) ([]byte, error) {
			if path == "bad.txt" {
				return nil, errors.New("injected read failure")
			}
			return fs.ReadFile(files, path)
		}
		_, err := grepInFS(ctx, files, ".", re, "", read, display)
		if err == nil || !strings.Contains(err.Error(), "搜索未完成") {
			t.Fatalf("partial search error = %v", err)
		}
	})

	t.Run("walk failure", func(t *testing.T) {
		_, err := grepInFS(ctx, grepErrorFS{}, ".", re, "", readFrom(grepErrorFS{}), display)
		if err == nil || !strings.Contains(err.Error(), "injected walk failure") {
			t.Fatalf("walk failure error = %v", err)
		}
	})

	t.Run("valid no match", func(t *testing.T) {
		files := fstest.MapFS{"plain.txt": {Data: []byte("plain")}}
		out, err := grepInFS(ctx, files, ".", re, "", readFrom(files), display)
		if err != nil || !strings.Contains(out, "无匹配") {
			t.Fatalf("valid empty result = %q, %v", out, err)
		}
	})
}
