package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"walle-agent/internal/tools"
)

func writePlugin(t *testing.T, dir, name, content string) {
	t.Helper()
	d := filepath.Join(dir, name)
	os.MkdirAll(d, 0o755)
	if err := os.WriteFile(filepath.Join(d, "plugin.json"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

const samplePlugin = `{
  "name": "echo_plugin",
  "description": "回显插件",
  "parameters": {"type":"object","properties":{"text":{"type":"string"}}},
  "entry": "run.py",
  "runtime": "python3",
  "riskLevel": "low",
  "timeoutMs": 5000
}`

func TestBuiltinLoaded(t *testing.T) {
	r, err := New("", "")
	if err != nil {
		t.Fatal(err)
	}
	p, ok := r.Get("json_format")
	if !ok {
		t.Fatal("builtin plugin json_format should load")
	}
	if p.RiskLevel != "low" || p.TimeoutMs != 10000 {
		t.Fatalf("unexpected manifest defaults: %+v", p)
	}
	if r.IndexText() == "" || !strings.Contains(r.IndexText(), "json_format") {
		t.Fatal("index should list builtin plugin")
	}
}

func TestScopeOverrideAndDisable(t *testing.T) {
	userDir := t.TempDir()
	writePlugin(t, userDir, "echo_plugin", samplePlugin)

	r, err := New(userDir, "")
	if err != nil {
		t.Fatal(err)
	}
	list := r.List()
	if len(list) != 2 { // builtin + user
		t.Fatalf("expected 2 plugins, got %d", len(list))
	}
	p, _ := r.Get("echo_plugin")
	if p.Scope != ScopeUser {
		t.Fatalf("scope = %s", p.Scope)
	}

	r.SetEnabled("echo_plugin", false)
	for _, s := range r.EnabledPlugins() {
		if s.Name == "echo_plugin" {
			t.Fatal("disabled plugin should not be enabled")
		}
	}
	if _, ok := r.Get("echo_plugin"); !ok {
		t.Fatal("Get should still return disabled plugin")
	}
}

func TestManifestValidation(t *testing.T) {
	if _, err := parseManifest([]byte(`{"description":"x","entry":"run.py"}`), ScopeUser, "/tmp"); err == nil {
		t.Fatal("missing name should error")
	}
	if _, err := parseManifest([]byte(`{"name":"x","description":"y"}`), ScopeUser, "/tmp"); err == nil {
		t.Fatal("missing entry should error")
	}
	// 缺省值：riskLevel 缺省 high，timeoutMs 缺省 30000，runtime 推断
	p, err := parseManifest([]byte(`{"name":"x","description":"y","entry":"run.py"}`), ScopeUser, "/tmp")
	if err != nil {
		t.Fatal(err)
	}
	if p.RiskLevel != "high" || p.TimeoutMs != 30000 || p.Runtime != "python3" {
		t.Fatalf("bad defaults: %+v", p)
	}
	if _, err := parseManifest([]byte(`{"name":"x","description":"y","entry":"run.py","riskLevel":"unknown"}`), ScopeUser, "/tmp"); err == nil {
		t.Fatal("invalid risk level should error")
	}
	for _, entry := range []string{"../run.py", "dir/run.py", `dir\run.py`, "/tmp/run.py"} {
		if _, err := parseManifest([]byte(`{"name":"x","description":"y","entry":`+strconv.Quote(entry)+`}`), ScopeUser, "/tmp"); err == nil {
			t.Fatalf("unsafe entry %q should error", entry)
		}
	}
}

// TestExecuteEchoPlugin 端到端执行 python 插件（需要 python，缺失则跳过）。
func TestExecuteEchoPlugin(t *testing.T) {
	// 真实探测：Windows 上 python3 可能是 Store 占位别名（执行报 9009）
	pythonOK := false
	for _, name := range []string{"python3", "python"} {
		cmd := exec.Command(name, "--version")
		if err := cmd.Run(); err == nil {
			pythonOK = true
			break
		}
	}
	if !pythonOK {
		t.Skip("python not available")
	}
	dir := t.TempDir()
	writePlugin(t, dir, "echo_plugin", samplePlugin)
	os.WriteFile(filepath.Join(dir, "echo_plugin", "run.py"), []byte(
		`import json,sys
args=json.loads(sys.stdin.read())
print(json.dumps({"output":"echo:"+args.get("text","")}))`), 0o644)

	r, err := New(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	p, _ := r.Get("echo_plugin")
	tl, err := NewInvokableTool(p)
	if err != nil {
		t.Fatal(err)
	}
	out, err := tl.InvokableRun(context.Background(), `{"text":"hello"}`)
	if err != nil {
		t.Fatalf("invoke: %v", err)
	}
	if out != "echo:hello" {
		t.Fatalf("unexpected output: %q", out)
	}

	// 插件返回 error 字段 → Go error
	os.WriteFile(filepath.Join(dir, "echo_plugin", "run.py"), []byte(
		`import json,sys
print(json.dumps({"error":"boom"}))`), 0o644)
	out, err = tl.InvokableRun(context.Background(), `{}`)
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("expected plugin error, got out=%q err=%v", out, err)
	}

	// 参数 JSON 透传验证（探针：把参数写文件）
	_ = json.Marshal
}

// execLookPath 跨平台查找可执行文件。
func execLookPath(name string) (string, error) {
	return osExecLookPath(name)
}

// osExecLookPath 封装 exec.LookPath。
func osExecLookPath(name string) (string, error) {
	return lookPath(name)
}

func lookPath(name string) (string, error) {
	return exec.LookPath(name)
}

func TestExecuteLargeJSONOutputReturnsExplicitError(t *testing.T) {
	pythonOK := false
	for _, name := range []string{"python3", "python"} {
		if err := exec.Command(name, "--version").Run(); err == nil {
			pythonOK = true
			break
		}
	}
	if !pythonOK {
		t.Skip("python not available")
	}
	dir := t.TempDir()
	writePlugin(t, dir, "echo_plugin", samplePlugin)
	entry := filepath.Join(dir, "echo_plugin", "run.py")
	if err := os.WriteFile(entry, []byte(`import json
print(json.dumps({"output":"x"*70000}))`), 0o644); err != nil {
		t.Fatal(err)
	}
	registry, err := New(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	p, _ := registry.Get("echo_plugin")
	tl, err := NewInvokableTool(p)
	if err != nil {
		t.Fatal(err)
	}
	out, err := tl.InvokableRun(context.Background(), `{}`)
	if err == nil || !strings.Contains(err.Error(), "输出超过") {
		t.Fatalf("truncated JSON must fail explicitly, got out=%q err=%v", out, err)
	}
}

func TestPluginPrestartFailureIsTypedNotStarted(t *testing.T) {
	p := &Plugin{
		Name: "missing_entry", Description: "fixture", Parameters: json.RawMessage(`{"type":"object"}`),
		Entry: "missing.py", Runtime: "python", RiskLevel: "low", TimeoutMs: 1000, Path: t.TempDir(),
	}
	tl, err := NewInvokableTool(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tl.InvokableRun(context.Background(), `{}`); !errors.Is(err, tools.ErrToolNotStarted) {
		t.Fatalf("prestart plugin error = %v", err)
	}
}

func TestRegistryReloadIsAtomic(t *testing.T) {
	userDir := t.TempDir()
	projectDir := t.TempDir()
	writePlugin(t, userDir, "echo_plugin", samplePlugin)
	projectManifest := strings.Replace(samplePlugin, "echo_plugin", "project_plugin", 1)
	writePlugin(t, projectDir, "project_plugin", projectManifest)
	registry, err := New(userDir, projectDir)
	if err != nil {
		t.Fatal(err)
	}
	brokenDir := filepath.Join(userDir, "broken")
	if err := os.MkdirAll(brokenDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(brokenDir, "plugin.json"), []byte(`{"name":`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := registry.Reload(userDir, projectDir); err == nil {
		t.Fatal("invalid manifest must fail the reload")
	}
	if _, ok := registry.Get("echo_plugin"); !ok {
		t.Fatal("failed reload discarded the user plugin")
	}
	if _, ok := registry.Get("project_plugin"); !ok {
		t.Fatal("failed reload discarded the project plugin")
	}
	if err := os.RemoveAll(brokenDir); err != nil {
		t.Fatal(err)
	}
	newManifest := strings.Replace(samplePlugin, "echo_plugin", "new_plugin", 1)
	writePlugin(t, userDir, "new_plugin", newManifest)
	if err := registry.Reload(userDir, projectDir); err != nil {
		t.Fatal(err)
	}
	if _, ok := registry.Get("new_plugin"); !ok {
		t.Fatal("successful reload did not publish the new plugin")
	}

	done := make(chan struct{})
	sawEmpty := make(chan bool, 1)
	go func() {
		for {
			select {
			case <-done:
				return
			default:
				if len(registry.List()) == 0 {
					sawEmpty <- true
					return
				}
			}
		}
	}()
	for i := 0; i < 20; i++ {
		if err := registry.Reload(userDir, projectDir); err != nil {
			t.Fatal(err)
		}
	}
	close(done)
	select {
	case <-sawEmpty:
		t.Fatal("concurrent reader observed an empty registry")
	default:
	}
}
