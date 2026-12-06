package services

import (
	"context"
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
	"github.com/cloudwego/eino/schema"
)

// scriptedModel 按脚本行动：第一轮调用指定工具，第二轮返回最终文本。
type scriptedModel struct {
	turn     int
	toolName string
	toolArgs string
}

func (m *scriptedModel) Generate(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	m.turn++
	if m.turn == 1 {
		return &schema.Message{
			Role: schema.Assistant,
			ToolCalls: []schema.ToolCall{{
				ID: "call-ap-1", Type: "function",
				Function: schema.FunctionCall{Name: m.toolName, Arguments: m.toolArgs},
			}},
		}, nil
	}
	return &schema.Message{Role: schema.Assistant, Content: "final-answer"}, nil
}

func (m *scriptedModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{msg}), nil
}

func (m *scriptedModel) WithTools(tls []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

// setupApprovalE2E 搭建带 shell_exec 工具的引擎。
func setupApprovalE2E(t *testing.T) (*agent.Engine, *storage.ConversationRepo, *storage.MessageRepo, *eventbus.Bus, string) {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	ws := t.TempDir()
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
		ToolReg:   toolReg,
		Hooks:     hooks.Empty(),
		Workspace: ws,
		Approval:  tools.NewApprovalManager(bus),
		ModelFactory: func(providerID, modelID string) (model.ToolCallingChatModel, error) {
			return &scriptedModel{toolName: "shell_exec", toolArgs: `{"command":"echo approved-ran"}`}, nil
		},
	})
	return engine, convRepo, msgRepo, bus, ws
}

// TestApprovalAllowFlow 覆盖：interrupt → ResolveApproval(allow) → 工具执行 → done。
func TestApprovalAllowFlow(t *testing.T) {
	engine, convRepo, msgRepo, bus, _ := setupApprovalE2E(t)

	conv := &storage.Conversation{Title: "t", ModelID: agent.MakeModelRef("p", "m")}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}

	ch, unsub := bus.Subscribe("chat:event")
	defer unsub()

	_, assistantMsg, _, err := engine.Run(context.Background(), conv.ID, "跑个命令", agent.MakeModelRef("p", "m"), "")
	if err != nil {
		t.Fatal(err)
	}

	// 等待 interrupt 事件
	var toolCallID string
	deadline := time.After(10 * time.Second)
	for toolCallID == "" {
		select {
		case v := <-ch:
			ev := v.(events.StreamEvent)
			if ev.Type == events.EventInterrupt {
				req := ev.Payload.(tools.ApprovalRequest)
				toolCallID = req.ToolCallID
				if req.ToolName != "shell_exec" {
					t.Fatalf("unexpected tool in interrupt: %s", req.ToolName)
				}
				if req.ConversationID != conv.ID || req.RunID != assistantMsg.RunID || req.Workspace == "" || req.ToolIdentity != "shell_exec" || req.ToolRevision == 0 {
					t.Fatalf("approval source mismatch: %+v", req)
				}
			}
		case <-deadline:
			t.Fatal("timed out waiting for interrupt")
		}
	}

	// 允许执行
	if err := engine.Approval().Resolve(toolCallID, tools.ApprovalDecision{Allow: true}); err != nil {
		t.Fatal(err)
	}

	// 等待 done，并收集 tool_result
	var toolOutput string
	deadline = time.After(10 * time.Second)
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
			t.Fatal("timed out waiting for done")
		}
	}
finished:
	if !strings.Contains(toolOutput, "approved-ran") {
		t.Fatalf("tool did not execute after approval, output=%q", toolOutput)
	}

	// 落库：assistant 消息 done 且含最终文本
	all, err := msgRepo.ListByConversation(context.Background(), conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if all[1].Message.Status != storage.StatusDone {
		t.Fatalf("status = %s", all[1].Message.Status)
	}
	var text string
	for _, p := range all[1].Parts {
		if p.Type == storage.PartText {
			text += p.Content
		}
	}
	if text != "final-answer" {
		t.Fatalf("final text = %q", text)
	}
}

// TestApprovalDenyFlow 覆盖：拒绝后工具不执行，模型收到拒绝原因并正常收尾。
func TestApprovalDenyFlow(t *testing.T) {
	engine, convRepo, _, bus, _ := setupApprovalE2E(t)

	conv := &storage.Conversation{Title: "t", ModelID: agent.MakeModelRef("p", "m")}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}

	ch, unsub := bus.Subscribe("chat:event")
	defer unsub()

	_, _, _, err := engine.Run(context.Background(), conv.ID, "跑个命令", agent.MakeModelRef("p", "m"), "")
	if err != nil {
		t.Fatal(err)
	}

	var toolCallID string
	deadline := time.After(10 * time.Second)
	for toolCallID == "" {
		select {
		case v := <-ch:
			ev := v.(events.StreamEvent)
			if ev.Type == events.EventInterrupt {
				toolCallID = ev.Payload.(tools.ApprovalRequest).ToolCallID
			}
		case <-deadline:
			t.Fatal("timed out waiting for interrupt")
		}
	}

	if err := engine.Approval().Resolve(toolCallID, tools.ApprovalDecision{Allow: false}); err != nil {
		t.Fatal(err)
	}

	deadline = time.After(10 * time.Second)
	for {
		select {
		case v := <-ch:
			ev := v.(events.StreamEvent)
			if ev.Type == events.EventToolResult {
				out, _ := ev.Payload.(map[string]any)["output"].(string)
				if !strings.Contains(out, "拒绝") {
					t.Fatalf("denied tool should report rejection, got %q", out)
				}
			}
			if ev.Type == events.EventDone {
				return // 正常收尾即通过
			}
			if ev.Type == events.EventError {
				t.Fatalf("unexpected error: %+v", ev.Payload)
			}
		case <-deadline:
			t.Fatal("timed out waiting for done")
		}
	}
}

// TestApprovalRememberFlow 覆盖："总是允许"后同类工具不再触发 interrupt。
func TestApprovalRememberFlow(t *testing.T) {
	engine, convRepo, _, bus, _ := setupApprovalE2E(t)

	conv := &storage.Conversation{Title: "t", ModelID: agent.MakeModelRef("p", "m")}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}

	ch, unsub := bus.Subscribe("chat:event")
	defer unsub()

	// 第一轮：审批并记住
	_, _, _, err := engine.Run(context.Background(), conv.ID, "第一次", agent.MakeModelRef("p", "m"), "")
	if err != nil {
		t.Fatal(err)
	}
	var toolCallID string
	deadline := time.After(10 * time.Second)
	for toolCallID == "" {
		select {
		case v := <-ch:
			ev := v.(events.StreamEvent)
			if ev.Type == events.EventInterrupt {
				toolCallID = ev.Payload.(tools.ApprovalRequest).ToolCallID
			}
		case <-deadline:
			t.Fatal("timed out waiting for interrupt")
		}
	}
	if err := engine.Approval().Resolve(toolCallID, tools.ApprovalDecision{Allow: true, Remember: true}); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case v := <-ch:
			ev := v.(events.StreamEvent)
			if ev.Type == events.EventDone {
				goto second
			}
		case <-time.After(10 * time.Second):
			t.Fatal("timed out")
		}
	}
second:
	// 第二轮：同会话同工具，不应再出现 interrupt
	_, _, _, err = engine.Run(context.Background(), conv.ID, "第二次", agent.MakeModelRef("p", "m"), "")
	if err != nil {
		t.Fatal(err)
	}
	sawInterrupt := false
	deadline = time.After(10 * time.Second)
	for {
		select {
		case v := <-ch:
			ev := v.(events.StreamEvent)
			if ev.Type == events.EventInterrupt {
				sawInterrupt = true
			}
			if ev.Type == events.EventDone {
				if sawInterrupt {
					t.Fatal("remembered tool should not interrupt again")
				}
				return
			}
		case <-deadline:
			t.Fatal("timed out in second run")
		}
	}
}
