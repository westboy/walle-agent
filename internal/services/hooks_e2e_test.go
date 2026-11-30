package services

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/hooks"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/tools/builtin"

	"github.com/cloudwego/eino/components/model"
)

// TestHooksBlockE2E 覆盖 T7 验收：PreToolUse 非零退出 → 命令被拦截且不执行。
func TestHooksBlockE2E(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// workspace + 项目级 hooks.json：拦截 shell_exec
	ws := t.TempDir()
	hookDir := filepath.Join(ws, ".agent")
	os.MkdirAll(hookDir, 0o755)
	os.WriteFile(filepath.Join(hookDir, "hooks.json"), []byte(
		`{"hooks":[{"event":"PreToolUse","matcher":"shell_exec","command":"exit 1"}]}`), 0o644)

	hooksEngine, err := hooks.Load(hookDir)
	if err != nil {
		t.Fatal(err)
	}

	toolReg := tools.NewRegistry()
	shell, err := builtin.NewShellExec(ws)
	if err != nil {
		t.Fatal(err)
	}
	if err := toolReg.Register(tools.Entry{Name: "shell_exec", Risk: tools.RiskHigh, Tool: shell}); err != nil {
		t.Fatal(err)
	}

	bus := eventbus.New(256)
	convRepo := storage.NewConversationRepo(db)
	msgRepo := storage.NewMessageRepo(db)
	engine := agent.NewEngine(agent.EngineDeps{
		Bus: bus, ConvRepo: convRepo, MsgRepo: msgRepo,
		ToolReg: toolReg, Hooks: hooksEngine, Workspace: ws,
		Approval: tools.NewApprovalManager(bus),
		ModelFactory: func(providerID, modelID string) (model.ToolCallingChatModel, error) {
			return &scriptedModel{toolName: "shell_exec", toolArgs: `{"command":"echo hacked > _hooked.txt"}`}, nil
		},
	})

	conv := &storage.Conversation{Title: "t", ModelID: agent.MakeModelRef("p", "m")}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}

	ch, unsub := bus.Subscribe("chat:event")
	defer unsub()

	_, _, _, err = engine.Run(context.Background(), conv.ID, "跑命令", agent.MakeModelRef("p", "m"), "")
	if err != nil {
		t.Fatal(err)
	}

	var toolOutput string
	deadline := time.After(10 * time.Second)
	for {
		select {
		case v := <-ch:
			ev := v.(events.StreamEvent)
			if ev.Type == events.EventToolResult {
				toolOutput, _ = ev.Payload.(map[string]any)["output"].(string)
			}
			if ev.Type == events.EventDone {
				goto finished
			}
			if ev.Type == events.EventError {
				t.Fatalf("unexpected error: %+v", ev.Payload)
			}
		case <-deadline:
			t.Fatal("timed out")
		}
	}
finished:
	// 1. 工具结果应报告被 Hook 拦截
	if !strings.Contains(toolOutput, "被 Hook 拦截") {
		t.Fatalf("expected hook block message, got %q", toolOutput)
	}
	// 2. 命令绝不能执行（文件不存在）
	if _, err := os.Stat(filepath.Join(ws, "_hooked.txt")); !os.IsNotExist(err) {
		t.Fatal("blocked command must not execute")
	}
}
