package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/plugin"
	"walle-agent/internal/skills"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/tools/builtin"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

func TestToolFreePresetOmitsToolsAndCapabilityIndexes(t *testing.T) {
	bus, db := newTestEnv(t)
	workspaceDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspaceDir, "AGENTS.md"), []byte("PROJECT_CONTEXT_MARKER"), 0o644); err != nil {
		t.Fatal(err)
	}
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{Title: "纯对话", ModelID: MakeModelRef("p", "m"), PresetID: "chat"}
	if err := conversations.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	registry := tools.NewRegistry()
	reader, err := builtin.NewFileRead(workspaceDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(tools.Entry{Name: "file_read", Tool: reader, Risk: tools.RiskLow, Effect: tools.EffectNone}); err != nil {
		t.Fatal(err)
	}
	skillRegistry, err := skills.New("", "")
	if err != nil {
		t.Fatal(err)
	}
	skillTool, err := builtin.NewLoadSkill(skillRegistry)
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(tools.Entry{Name: "load_skill", Tool: skillTool, Risk: tools.RiskLow, Effect: tools.EffectNone}); err != nil {
		t.Fatal(err)
	}
	pluginRegistry, err := plugin.New("", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, installed := range pluginRegistry.EnabledPlugins() {
		pluginTool, err := plugin.NewInvokableTool(installed)
		if err != nil {
			t.Fatal(err)
		}
		if err := registry.Register(tools.Entry{Name: installed.Name, Tool: pluginTool, Risk: tools.RiskLevel(installed.RiskLevel), Effect: tools.EffectNone}); err != nil {
			t.Fatal(err)
		}
	}
	var captures []*workspaceCaptureModel
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db), RunRepo: storage.NewRunRepo(db, testTaskPolicy()),
		Workspace: workspaceDir, ToolReg: registry, Approval: tools.NewApprovalManager(bus), Skills: skillRegistry, Plugins: pluginRegistry,
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) {
			capture := &workspaceCaptureModel{}
			captures = append(captures, capture)
			return capture, nil
		},
	})

	run := func(presetID string) *workspaceCaptureModel {
		t.Helper()
		preset, ok := FindBuiltinPreset(presetID)
		if !ok {
			t.Fatalf("preset %q not found", presetID)
		}
		_, _, done, err := engine.RunWithPresetAndOptions(context.Background(), conversation.ID, "你好", MakeModelRef("p", "m"), preset, RunOptions{maxIterations: 1})
		if err != nil {
			t.Fatal(err)
		}
		select {
		case result := <-done:
			if result.Err != nil {
				t.Fatal(result.Err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("run did not finish")
		}
		return captures[len(captures)-1]
	}

	chatCapture := run("chat")
	if len(chatCapture.toolNames) != 0 {
		t.Fatalf("tool-free preset exposed tools: %v", chatCapture.toolNames)
	}
	if !strings.Contains(chatCapture.system, "PROJECT_CONTEXT_MARKER") {
		t.Fatal("tool-free preset unexpectedly removed project context")
	}
	if strings.Contains(chatCapture.system, "可用技能") || strings.Contains(chatCapture.system, "已安装插件") || strings.Contains(chatCapture.system, "load_skill") {
		t.Fatalf("tool-free preset injected unavailable capability indexes: %q", chatCapture.system)
	}

	standardCapture := run("standard")
	if !containsWorkspaceTool(standardCapture.toolNames, "file_read") {
		t.Fatalf("standard preset lost tools: %v", standardCapture.toolNames)
	}
	if !strings.Contains(standardCapture.system, "可用技能") || !strings.Contains(standardCapture.system, "已安装插件") {
		t.Fatal("standard preset did not inject capability indexes")
	}
}

func TestToolFreePresetReturnsCapabilityReceiptWithoutExecution(t *testing.T) {
	model := &mixedBatchModel{calls: []schema.ToolCall{
		mixedCall("blocked-read", "file_read", `{"path":"existing.txt"}`),
	}}
	fixture := newProgressTestFixture(t, model)
	preset, ok := FindBuiltinPreset("chat")
	if !ok {
		t.Fatal("chat preset not found")
	}
	_, _, done, err := fixture.engine.RunWithPresetAndOptions(context.Background(), fixture.conversation.ID, "读取文件", MakeModelRef("p", "m"), preset, RunOptions{maxIterations: 3})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.Err != nil || result.StopReason != storage.RunStopCapabilityUnavailable {
		t.Fatalf("result = %+v, want capability unavailable", result)
	}
	if fixture.invocations.Load() != 0 || model.results["blocked-read"] != capabilityUnavailableNotice {
		t.Fatalf("invocations=%d receipt=%q", fixture.invocations.Load(), model.results["blocked-read"])
	}
}
