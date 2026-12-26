package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/skills"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/tools/builtin"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"
)

// probeModel 按脚本返回：第一轮发起 file_read 工具调用，第二轮返回最终文本。
type probeModel struct {
	turn int
}

func (m *probeModel) Generate(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	m.turn++
	if m.turn == 1 {
		return &schema.Message{
			Role:      schema.Assistant,
			ToolCalls: []schema.ToolCall{{ID: "call-1", Type: "function", Function: schema.FunctionCall{Name: "file_read", Arguments: `{"path":"a.txt"}`}}},
		}, nil
	}
	return &schema.Message{Role: schema.Assistant, Content: "done"}, nil
}

func (m *probeModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{msg}), nil
}

func (m *probeModel) WithTools(tools []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

// TestADKToolCallSequence 验证 T5 验收：tool_call → tool_result → delta → done 事件序列。
func TestADKToolCallSequence(t *testing.T) {
	ws := t.TempDir()
	os.WriteFile(filepath.Join(ws, "a.txt"), []byte("probe-content-123"), 0o644)

	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	bus := eventbus.New(256)
	convRepo := storage.NewConversationRepo(db)
	msgRepo := storage.NewMessageRepo(db)

	toolReg := tools.NewRegistry()
	fileRead, err := builtin.NewFileRead(ws)
	if err != nil {
		t.Fatal(err)
	}
	if err := toolReg.Register(tools.Entry{Name: "file_read", Risk: tools.RiskLow, Tool: fileRead}); err != nil {
		t.Fatal(err)
	}

	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: convRepo, MsgRepo: msgRepo,
		Workspace: ws,
		ToolReg:   toolReg,
		Approval:  tools.NewApprovalManager(bus),
		ModelFactory: func(providerID, modelID string) (model.ToolCallingChatModel, error) {
			return &probeModel{}, nil
		},
	})

	conv := &storage.Conversation{Title: "t", ModelID: MakeModelRef("p1", "m1")}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}

	eventCh, unsub := bus.Subscribe("chat:event")
	defer unsub()

	_, assistantMsg, _, err := engine.Run(context.Background(), conv.ID, "读一下 a.txt", MakeModelRef("p1", "m1"), "")
	if err != nil {
		t.Fatal(err)
	}

	// 收集事件直到 done
	var seq []string
	deadline := time.After(10 * time.Second)
	for {
		select {
		case v := <-eventCh:
			ev := v.(events.StreamEvent)
			if ev.MessageID != assistantMsg.ID {
				continue
			}
			if ev.Type == events.EventRunMetrics {
				continue
			}
			seq = append(seq, string(ev.Type))
			if ev.Type == events.EventDone || ev.Type == events.EventError {
				if ev.Type == events.EventError {
					t.Fatalf("unexpected error event: %+v", ev.Payload)
				}
				goto finished
			}
		case <-deadline:
			t.Fatal("timed out; got events: ", seq)
		}
	}
finished:
	// 断言：tool_call → tool_result → delta → done
	if len(seq) < 4 {
		t.Fatalf("event sequence too short: %v", seq)
	}
	if seq[0] != "tool_call" || seq[1] != "tool_result" || seq[2] != "delta" {
		t.Fatalf("unexpected event order: %v", seq)
	}
	if seq[len(seq)-1] != "done" {
		t.Fatalf("last event should be done: %v", seq)
	}

	// 落库验证：assistant 消息 done，且含文本 part
	all, err := msgRepo.ListByConversation(context.Background(), conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(all))
	}
	if all[1].Message.Status != storage.StatusDone {
		t.Fatalf("assistant status = %s", all[1].Message.Status)
	}
	var text string
	for _, p := range all[1].Parts {
		if p.Type == storage.PartText {
			text += p.Content
		}
	}
	if text != "done" {
		t.Fatalf("persisted assistant text = %q", text)
	}
}

// TestPresetWhitelist 验证预设白名单决定工具集（计划模式不含写工具）。
func TestPresetWhitelist(t *testing.T) {
	var plan Preset
	for _, preset := range BuiltinPresets() {
		if preset.ID == "plan" {
			plan = preset
			break
		}
	}
	if plan.ID != "plan" {
		t.Fatal("expected plan preset")
	}
	for _, name := range plan.Tools {
		if name == "file_write" || name == "shell_exec" {
			t.Fatalf("plan preset must not contain write tools, got %s", name)
		}
	}

	reg := tools.NewRegistry()
	echo, err := newProbeEcho()
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"file_read", "dir_list", "grep", "project_map", "web_fetch", "file_write", "shell_exec"} {
		risk := tools.RiskLow
		if n == "file_write" || n == "shell_exec" {
			risk = tools.RiskHigh
		}
		if n == "web_fetch" {
			risk = tools.RiskMedium
		}
		if err := reg.Register(tools.Entry{Name: n, Risk: risk, Tool: echo}); err != nil {
			t.Fatal(err)
		}
	}
	resolved, err := reg.WrapWhitelist(plan.Tools, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(resolved) != len(plan.Tools) {
		t.Fatalf("plan preset resolved %d tools, want %d", len(resolved), len(plan.Tools))
	}

	// 白名单中的未知工具必须报错
	if _, err := reg.WrapWhitelist([]string{"nonexistent"}, nil, nil); err == nil {
		t.Fatal("expected error for unknown tool in whitelist")
	}
}

func newProbeEcho() (tool.InvokableTool, error) {
	return utils.InferTool("echo", "回显", func(ctx context.Context, in struct {
		Text string `json:"text"`
	}) (string, error) {
		return in.Text, nil
	})
}

// TestInstructionIncludesSkillIndex 验证技能索引注入系统提示。
func TestInstructionIncludesSkillIndex(t *testing.T) {
	userDir := t.TempDir()
	os.WriteFile(filepath.Join(userDir, "demo", "SKILL.md"), []byte(
		"---\nname: demo\ndescription: 演示技能\n---\n\n# demo\n"), 0o644)
	// 修正：目录结构 userDir/demo/SKILL.md
	_ = userDir

	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "demo"), 0o755)
	os.WriteFile(filepath.Join(dir, "demo", "SKILL.md"), []byte(
		"---\nname: demo\ndescription: 演示技能\n---\n\n# demo\n"), 0o644)

	reg, err := skills.New(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	e := NewEngine(EngineDeps{Skills: reg})
	instruction := e.buildInstruction(DefaultPreset())
	if !strings.Contains(instruction, "load_skill") {
		t.Fatal("instruction should mention load_skill tool")
	}
	if !strings.Contains(instruction, "demo：演示技能") {
		t.Fatalf("skill index missing from instruction:\n%s", instruction)
	}
	// 停用后索引消失
	reg.SetEnabled("demo", false)
	if strings.Contains(e.buildInstruction(DefaultPreset()), "演示技能") {
		t.Fatal("disabled skill should not be in instruction")
	}
}

// TestAgentsMdInjection 验证 AGENTS.md 注入系统提示（T9）。
func TestAgentsMdInjection(t *testing.T) {
	ws := t.TempDir()
	os.WriteFile(filepath.Join(ws, "AGENTS.md"), []byte("# 项目规则\n\n提交信息必须用中文。"), 0o644)

	e := NewEngine(EngineDeps{Workspace: ws})
	instruction := e.buildInstruction(DefaultPreset())
	if !strings.Contains(instruction, "项目规则") || !strings.Contains(instruction, "提交信息必须用中文") {
		t.Fatalf("AGENTS.md not injected:\n%s", instruction)
	}

	// 无 AGENTS.md 的 workspace 不注入项目记忆章节
	e2 := NewEngine(EngineDeps{Workspace: t.TempDir()})
	if strings.Contains(e2.buildInstruction(DefaultPreset()), "## 项目记忆（AGENTS.md）") {
		t.Fatal("should not inject project memory when AGENTS.md is missing")
	}
}
