package plugin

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

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/tools"
)

// creatorToolReg 测试用工具注册表（真实 tools.Registry）。
type creatorToolReg = tools.Registry

// setupCreator 搭建创造器测试环境。
func setupCreator(t *testing.T) (*Creator, *Registry, *tools.Registry, *tools.ApprovalManager, *eventbus.Bus, string) {
	t.Helper()
	pluginsDir := filepath.Join(t.TempDir(), "plugins")
	reg, err := New(pluginsDir, "")
	if err != nil {
		t.Fatal(err)
	}
	toolReg := tools.NewRegistry()
	bus := eventbus.New(256)
	approval := tools.NewApprovalManager(bus)
	creator := NewCreator(pluginsDir, "", reg, toolReg, approval, bus)
	return creator, reg, toolReg, approval, bus, pluginsDir
}

// echoScript 回显插件脚本（python）。
const echoScript = `import json, sys
args = json.loads(sys.stdin.read())
print(json.dumps({"output": "echo:" + str(args.get("text", ""))}))`

// TestCreatorFullCycle 覆盖 T4 验收：create → test → 审批 → register → 固化可用。
func TestCreatorFullCycle(t *testing.T) {
	creator, _, toolReg, approval, bus, pluginsDir := setupCreator(t)

	// python 可用性探测（与 executor 测试同款）
	pythonOK := false
	for _, name := range []string{"python3", "python"} {
		if err := runProbe(name); err == nil {
			pythonOK = true
			break
		}
	}
	if !pythonOK {
		t.Skip("python not available")
	}

	create, test, register, err := creator.Tools()
	if err != nil {
		t.Fatal(err)
	}
	toolReg.Register(tools.Entry{Name: "create_tool", Risk: tools.RiskMedium, Tool: create})
	toolReg.Register(tools.Entry{Name: "test_tool", Risk: tools.RiskHigh, Tool: test})
	toolReg.Register(tools.Entry{Name: "register_tool", Risk: tools.RiskHigh, Tool: register})

	ctx := tools.WithRunContext(context.Background(), &tools.RunContext{ConversationID: "c1", RunID: "r1", MessageID: "m1", PermissionMode: tools.PermBalanced})

	// 1. create
	out, err := create.InvokableRun(ctx, `{"name":"echo_created","description":"回显测试插件","parameters":{"type":"object","properties":{"text":{"type":"string"}}},"entry":"run.py","runtime":"python3","script":`+jsonStr(echoScript)+`}`)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if !strings.Contains(out, "staging") {
		t.Fatalf("unexpected create output: %s", out)
	}
	// staging 文件存在
	if _, err := os.Stat(filepath.Join(pluginsDir, ".staging", "echo_created", "plugin.json")); err != nil {
		t.Fatalf("staging manifest missing: %v", err)
	}
	// staging 只能由 test_tool 按会话所有权调用，不能进入全局工具表。
	if _, ok := toolReg.Get("echo_created"); ok {
		t.Fatal("staging tool must not be globally registered")
	}

	// 2. test（staging 插件真实执行）
	out, err = test.InvokableRun(ctx, `{"name":"echo_created","sampleInput":{"text":"hello"}}`)
	if err != nil {
		t.Fatalf("test: %v", err)
	}
	if !strings.Contains(out, "echo:hello") {
		t.Fatalf("unexpected test output: %s", out)
	}

	// 3. register 需审批：先挂起等决策
	rc := &tools.RunContext{ConversationID: "c1", RunID: "r1", MessageID: "m1", PermissionMode: tools.PermBalanced, Approval: approval}
	regCtx := tools.WithRunContext(ctx, rc)

	// 订阅 interrupt 事件
	ch, unsub := bus.Subscribe("chat:event")
	defer unsub()

	type regResult struct {
		out string
		err error
	}
	resCh := make(chan regResult, 1)
	go func() {
		out, err := register.InvokableRun(regCtx, `{"name":"echo_created"}`)
		resCh <- regResult{out, err}
	}()

	// 等待 interrupt 并允许
	var toolCallID string
	deadline := time.After(5 * time.Second)
	for toolCallID == "" {
		select {
		case v := <-ch:
			ev := v.(events.StreamEvent)
			if ev.Type == events.EventInterrupt {
				toolCallID = ev.Payload.(tools.ApprovalRequest).ToolCallID
			}
		case <-deadline:
			t.Fatal("register did not trigger approval")
		}
	}
	if err := approval.Resolve(toolCallID, tools.ApprovalDecision{Allow: true}); err != nil {
		t.Fatal(err)
	}

	select {
	case r := <-resCh:
		if r.err != nil {
			t.Fatalf("register: %v", r.err)
		}
		if !strings.Contains(r.out, "已固化") {
			t.Fatalf("unexpected register output: %s", r.out)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("register did not complete after approval")
	}

	// 4. 固化验证：staging 清空、正式目录有文件、注册表可加载
	if _, err := os.Stat(filepath.Join(pluginsDir, ".staging", "echo_created")); !os.IsNotExist(err) {
		t.Fatal("staging dir should be moved away")
	}
	if _, err := os.Stat(filepath.Join(pluginsDir, "echo_created", "plugin.json")); err != nil {
		t.Fatalf("solidified manifest missing: %v", err)
	}
	// 重载注册表（模拟重启）
	reg2, err := New(pluginsDir, "")
	if err != nil {
		t.Fatal(err)
	}
	p, ok := reg2.Get("echo_created")
	if !ok {
		t.Fatal("solidified plugin should load after restart")
	}
	if p.CreatedBy != "agent" || p.RiskLevel != "high" {
		t.Fatalf("unexpected solidified plugin: %+v", p)
	}
}

// TestCreatorDenyKeepsStagingWithAutoApproval 保证自动审批下的插件固化仍需单独授权。
func TestCreatorDenyKeepsStagingWithAutoApproval(t *testing.T) {
	creator, _, toolReg, approval, bus, pluginsDir := setupCreator(t)
	_, _, register, err := creator.Tools()
	if err != nil {
		t.Fatal(err)
	}
	toolReg.Register(tools.Entry{Name: "register_tool", Risk: tools.RiskHigh, Tool: register})

	// 手工造一个 staging 插件
	staging := filepath.Join(pluginsDir, ".staging", "deny_plugin")
	os.MkdirAll(staging, 0o755)
	os.WriteFile(filepath.Join(staging, "plugin.json"), []byte(
		`{"name":"deny_plugin","description":"x","entry":"run.py","runtime":"python3"}`), 0o644)
	os.WriteFile(filepath.Join(staging, "run.py"), []byte("print('{}')"), 0o644)
	creator.staging["deny_plugin"] = "c1"

	rc := &tools.RunContext{ConversationID: "c1", RunID: "r1", MessageID: "m1", PermissionMode: tools.PermAuto, Approval: approval}
	ctx := tools.WithRunContext(context.Background(), rc)

	ch, unsub := bus.Subscribe("chat:event")
	defer unsub()

	resCh := make(chan string, 1)
	go func() {
		out, _ := register.InvokableRun(ctx, `{"name":"deny_plugin"}`)
		resCh <- out
	}()

	var toolCallID string
	deadline := time.After(5 * time.Second)
	for toolCallID == "" {
		select {
		case v := <-ch:
			ev := v.(events.StreamEvent)
			if ev.Type == events.EventInterrupt {
				toolCallID = ev.Payload.(tools.ApprovalRequest).ToolCallID
			}
		case <-deadline:
			t.Fatal("no approval request")
		}
	}
	approval.Resolve(toolCallID, tools.ApprovalDecision{Allow: false})

	out := <-resCh
	if !strings.Contains(out, "拒绝") {
		t.Fatalf("expected rejection message, got %s", out)
	}
	if _, err := os.Stat(filepath.Join(pluginsDir, "deny_plugin")); !os.IsNotExist(err) {
		t.Fatal("denied plugin must not be solidified")
	}
	if _, err := os.Stat(staging); err != nil {
		t.Fatal("staging should remain after denial")
	}
}

// TestCreateValidation 验证：非法名字/覆盖正式插件被拒绝。
func TestCreateValidation(t *testing.T) {
	creator, reg, _, _, _, _ := setupCreator(t)
	create, _, _, err := creator.Tools()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// 非法名
	if _, err := create.InvokableRun(ctx, `{"name":"bad name!","description":"x","entry":"run.py","script":"print(1)"}`); err == nil {
		t.Fatal("invalid name should error")
	}
	// 覆盖内置插件被拒绝
	if _, err := create.InvokableRun(ctx, `{"name":"json_format","description":"x","entry":"run.py","script":"print(1)"}`); err == nil {
		t.Fatal("overwriting builtin should error")
	}
	_ = reg
}

// TestCleanStaging 验证：重启清理 staging。
func TestCleanStaging(t *testing.T) {
	creator, _, _, _, _, pluginsDir := setupCreator(t)
	staging := filepath.Join(pluginsDir, ".staging", "leftover")
	os.MkdirAll(staging, 0o755)
	os.WriteFile(filepath.Join(staging, "plugin.json"), []byte("{}"), 0o644)

	if err := creator.CleanStaging(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(staging); !os.IsNotExist(err) {
		t.Fatal("staging should be cleaned")
	}
}

// runProbe 探测解释器可用。
func runProbe(name string) error {
	return execProbe(name)
}

// execProbe / jsonStr 辅助。
func execProbe(name string) error {
	return execCommandProbe(name)
}

func jsonStr(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func execCommandProbe(name string) error {
	return exec.Command(name, "--version").Run()
}

func TestCreatorStagingIsConversationScoped(t *testing.T) {
	pythonOK := false
	for _, name := range []string{"python3", "python"} {
		if err := runProbe(name); err == nil {
			pythonOK = true
			break
		}
	}
	if !pythonOK {
		t.Skip("python not available")
	}
	creator, _, toolReg, _, _, _ := setupCreator(t)
	create, test, register, err := creator.Tools()
	if err != nil {
		t.Fatal(err)
	}
	ownerCtx := tools.WithRunContext(context.Background(), &tools.RunContext{ConversationID: "owner", RunID: "owner-run", PermissionMode: tools.PermAuto})
	otherCtx := tools.WithRunContext(context.Background(), &tools.RunContext{ConversationID: "other", RunID: "other-run", PermissionMode: tools.PermAuto})
	_, err = create.InvokableRun(ownerCtx, `{"name":"echo_created","description":"回显测试插件","parameters":{"type":"object","properties":{"text":{"type":"string"}}},"entry":"run.py","runtime":"python3","script":`+jsonStr(echoScript)+`}`)
	if err != nil {
		t.Fatalf("create staging plugin: %v", err)
	}

	t.Run("not registered globally", func(t *testing.T) {
		if _, ok := toolReg.Get("echo_created"); ok {
			t.Fatal("staging plugin leaked into the global tool registry")
		}
	})
	t.Run("other conversation cannot test", func(t *testing.T) {
		if _, err := test.InvokableRun(otherCtx, `{"name":"echo_created","sampleInput":{"text":"hello"}}`); err == nil {
			t.Fatal("other conversation must not execute staging plugin")
		}
	})
	t.Run("other conversation cannot register", func(t *testing.T) {
		ctx := tools.WithoutApprovalPrompts(otherCtx)
		if _, err := register.InvokableRun(ctx, `{"name":"echo_created"}`); err == nil {
			t.Fatal("other conversation must not solidify staging plugin")
		}
	})
	t.Run("owner can test", func(t *testing.T) {
		out, err := test.InvokableRun(ownerCtx, `{"name":"echo_created","sampleInput":{"text":"hello"}}`)
		if err != nil || !strings.Contains(out, "echo:hello") {
			t.Fatalf("owner staging test = %q, %v", out, err)
		}
	})
}

func TestCreatorSolidifyKeepsProjectPlugins(t *testing.T) {
	pluginsDir := filepath.Join(t.TempDir(), "plugins")
	projectDir := t.TempDir()
	projectManifest := strings.Replace(samplePlugin, "echo_plugin", "project_plugin", 1)
	writePlugin(t, projectDir, "project_plugin", projectManifest)
	registry, err := New(pluginsDir, projectDir)
	if err != nil {
		t.Fatal(err)
	}
	toolReg := tools.NewRegistry()
	bus := eventbus.New(256)
	approval := tools.NewApprovalManager(bus)
	creator := NewCreator(pluginsDir, projectDir, registry, toolReg, approval, bus)
	writePlugin(t, filepath.Join(pluginsDir, stagingSubdir), "echo_created", strings.Replace(samplePlugin, "echo_plugin", "echo_created", 1))
	stagingEntry := filepath.Join(pluginsDir, stagingSubdir, "echo_created", "run.py")
	if err := os.WriteFile(stagingEntry, []byte(echoScript), 0o644); err != nil {
		t.Fatal(err)
	}
	creator.staging["echo_created"] = "c1"
	_, _, register, err := creator.Tools()
	if err != nil {
		t.Fatal(err)
	}
	ctx := tools.WithRunContext(context.Background(), &tools.RunContext{ConversationID: "c1", RunID: "r1", PermissionMode: tools.PermAuto, Approval: approval})
	eventsCh, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()
	type registerResult struct {
		out string
		err error
	}
	resultCh := make(chan registerResult, 1)
	go func() {
		out, err := register.InvokableRun(ctx, `{"name":"echo_created"}`)
		resultCh <- registerResult{out: out, err: err}
	}()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case value := <-eventsCh:
			event := value.(events.StreamEvent)
			if event.Type != events.EventInterrupt {
				continue
			}
			request := event.Payload.(tools.ApprovalRequest)
			if err := approval.Resolve(request.ToolCallID, tools.ApprovalDecision{Allow: true}); err != nil {
				t.Fatal(err)
			}
			goto approved
		case <-deadline:
			t.Fatal("solidify did not request approval")
		}
	}

approved:
	result := <-resultCh
	if result.err != nil {
		t.Fatalf("solidify: %v", result.err)
	}
	if _, ok := registry.Get("project_plugin"); !ok {
		t.Fatal("solidifying a user plugin discarded the project plugin")
	}
	if _, ok := registry.Get("echo_created"); !ok {
		t.Fatal("solidified plugin is not registered")
	}

	writePlugin(t, filepath.Join(pluginsDir, stagingSubdir), "second_plugin", strings.Replace(samplePlugin, "echo_plugin", "second_plugin", 1))
	if err := os.WriteFile(filepath.Join(pluginsDir, stagingSubdir, "second_plugin", "run.py"), []byte(echoScript), 0o644); err != nil {
		t.Fatal(err)
	}
	creator.staging["second_plugin"] = "c1"
	creator.OnSolidify = func(string) error { return errors.New("injected sync failure") }
	go func() {
		out, err := register.InvokableRun(ctx, `{"name":"second_plugin"}`)
		resultCh <- registerResult{out: out, err: err}
	}()
	for {
		select {
		case value := <-eventsCh:
			event := value.(events.StreamEvent)
			if event.Type != events.EventInterrupt {
				continue
			}
			request := event.Payload.(tools.ApprovalRequest)
			if err := approval.Resolve(request.ToolCallID, tools.ApprovalDecision{Allow: true}); err != nil {
				t.Fatal(err)
			}
			goto rollbackChecked
		case <-deadline:
			t.Fatal("second solidify did not request approval")
		}
	}

rollbackChecked:
	result = <-resultCh
	if result.err == nil {
		t.Fatal("injected sync failure must be returned")
	}
	if _, ok := registry.Get("project_plugin"); !ok {
		t.Fatal("rollback discarded the project plugin")
	}
	if _, ok := registry.Get("second_plugin"); ok {
		t.Fatal("failed solidify left the new plugin registered")
	}
	if _, err := os.Stat(filepath.Join(pluginsDir, "second_plugin")); !os.IsNotExist(err) {
		t.Fatalf("failed solidify left the formal directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(pluginsDir, stagingSubdir, "second_plugin")); err != nil {
		t.Fatalf("failed solidify did not restore staging: %v", err)
	}
}
