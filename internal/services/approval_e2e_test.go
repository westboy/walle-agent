package services

import (
	"context"
	"errors"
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
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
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
	return setupApprovalE2EForTool(t, "shell_exec", `{"command":"echo approved-ran"}`, tools.RiskHigh, builtin.NewShellExec)
}

func setupMediumRiskApprovalE2E(t *testing.T) (*agent.Engine, *storage.ConversationRepo, *storage.MessageRepo, *eventbus.Bus, string) {
	t.Helper()
	return setupApprovalE2EForTool(t, "test_medium_risk", `{"text":"approved-ran"}`, tools.RiskMedium, func(string) (tool.InvokableTool, error) {
		return utils.InferTool("test_medium_risk", "测试审批档位", func(_ context.Context, input struct {
			Text string `json:"text"`
		}) (string, error) {
			return input.Text, nil
		})
	})
}

func setupApprovalE2EForTool(t *testing.T, name, args string, risk tools.RiskLevel, makeTool func(string) (tool.InvokableTool, error)) (*agent.Engine, *storage.ConversationRepo, *storage.MessageRepo, *eventbus.Bus, string) {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	ws := t.TempDir()
	toolReg := tools.NewRegistry()
	registeredTool, err := makeTool(ws)
	if err != nil {
		t.Fatal(err)
	}
	if err := toolReg.Register(tools.Entry{Name: name, Risk: risk, Tool: registeredTool}); err != nil {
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
			return &scriptedModel{toolName: name, toolArgs: args}, nil
		},
	})
	return engine, convRepo, msgRepo, bus, ws
}

func TestChatApprovalOverrideAppliesOnlyToRun(t *testing.T) {
	engine, convRepo, msgRepo, bus, _ := setupMediumRiskApprovalE2E(t)
	conv := &storage.Conversation{Title: "t", ModelID: agent.MakeModelRef("p", "m"), PresetID: "standard"}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	service := NewChatService(engine, convRepo, msgRepo)
	if _, err := service.SendMessageWithApproval(conv.ID, "跑个命令", conv.ModelID, "", "", "unknown"); err == nil {
		t.Fatal("invalid approval mode was accepted")
	}
	if messages, err := msgRepo.ListByConversation(context.Background(), conv.ID); err != nil || len(messages) != 0 {
		t.Fatalf("invalid approval mode created messages: %v, %v", messages, err)
	}

	ch, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()
	sent, err := service.SendMessageWithApproval(conv.ID, "跑个命令", conv.ModelID, "", "", string(tools.PermAuto))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.After(10 * time.Second)
	var output string
	for {
		select {
		case v := <-ch:
			ev := v.(events.StreamEvent)
			if ev.RunID != sent.RunID {
				continue
			}
			switch ev.Type {
			case events.EventInterrupt, events.EventError:
				t.Fatalf("unexpected event for auto override: %+v", ev)
			case events.EventToolResult:
				output, _ = ev.Payload.(map[string]any)["output"].(string)
			case events.EventDone:
				if !strings.Contains(output, "approved-ran") {
					t.Fatalf("tool did not execute, output = %q", output)
				}
				if preset := engine.Preset("standard"); preset.PermissionMode != tools.PermBalanced {
					t.Fatalf("preset default changed to %q", preset.PermissionMode)
				}
				return
			}
		case <-deadline:
			t.Fatal("timed out waiting for run completion")
		}
	}
}

func TestAutoApprovalGatesHighRiskSideEffects(t *testing.T) {
	const markerName = "approval-marker.txt"
	const markerContent = "approved-ran"
	cases := []struct {
		name     string
		args     string
		makeTool func(string) (tool.InvokableTool, error)
	}{
		{"file_write", `{"path":"approval-marker.txt","content":"approved-ran"}`, builtin.NewFileWrite},
		{"shell_exec", `{"command":"echo approved-ran> approval-marker.txt"}`, builtin.NewShellExec},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			engine, convRepo, msgRepo, bus, ws := setupApprovalE2EForTool(t, tc.name, tc.args, tools.RiskHigh, tc.makeTool)
			service := NewChatService(engine, convRepo, msgRepo)
			marker := filepath.Join(ws, markerName)
			for _, decision := range []struct {
				name  string
				allow bool
			}{{"denied", false}, {"allowed", true}} {
				t.Run(decision.name, func(t *testing.T) {
					conv := &storage.Conversation{Title: "审批验证", ModelID: agent.MakeModelRef("p", "m"), PresetID: "standard"}
					if err := convRepo.Create(context.Background(), conv); err != nil {
						t.Fatal(err)
					}
					ch, unsubscribe := bus.Subscribe("chat:event")
					defer unsubscribe()
					sent, err := service.SendMessageWithApproval(conv.ID, "执行测试工具", conv.ModelID, "", "", string(tools.PermAuto))
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { engine.Cancel(sent.RunID) })

					deadline := time.After(10 * time.Second)
					var sawApproval bool
					for {
						select {
						case value := <-ch:
							event := value.(events.StreamEvent)
							if event.RunID != sent.RunID {
								continue
							}
							switch event.Type {
							case events.EventInterrupt:
								request := event.Payload.(tools.ApprovalRequest)
								if sawApproval || request.ToolName != tc.name || request.Risk != tools.RiskHigh || request.ConversationID != conv.ID {
									t.Fatalf("unexpected approval request: %+v", request)
								}
								assertApprovalMarkerMissing(t, marker)
								sawApproval = true
								if err := service.ResolveApproval(request.ToolCallID, decision.allow, false); err != nil {
									t.Fatal(err)
								}
							case events.EventToolResult:
								if !sawApproval {
									t.Fatal("high-risk tool returned before approval")
								}
							case events.EventError:
								t.Fatalf("unexpected run error: %+v", event.Payload)
							case events.EventDone:
								if !sawApproval {
									t.Fatal("run completed without asking to approve the high-risk tool")
								}
								if !decision.allow {
									assertApprovalMarkerMissing(t, marker)
									return
								}
								data, err := os.ReadFile(marker)
								if err != nil || strings.TrimSpace(string(data)) != markerContent {
									t.Fatalf("approved tool marker = %q, %v", data, err)
								}
								return
							}
						case <-deadline:
							t.Fatal("timed out waiting for the high-risk tool approval flow")
						}
					}
				})
			}
		})
	}
}

func assertApprovalMarkerMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected approval marker to be absent, stat error = %v", err)
	}
}

func TestChatSetConversationPresetPersistsValidatedSelection(t *testing.T) {
	engine, convRepo, msgRepo, _, _ := setupApprovalE2E(t)
	conv := &storage.Conversation{Title: "t", ModelID: agent.MakeModelRef("p", "m"), PresetID: "standard"}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	service := NewChatService(engine, convRepo, msgRepo)
	if err := service.SetConversationPreset(conv.ID, "minimal"); err != nil {
		t.Fatal(err)
	}
	if err := service.SetConversationPreset(conv.ID, "missing-preset"); err == nil {
		t.Fatal("unknown preset was accepted")
	}
	if err := service.SetConversationPreset("missing-conversation", "standard"); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("error for missing conversation = %v, want ErrNotFound", err)
	}
	stored, err := convRepo.Get(context.Background(), conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.PresetID != "minimal" || !stored.UpdatedAt.Equal(conv.UpdatedAt) {
		t.Fatalf("stored preset = %q, activity time = %v, want minimal and %v", stored.PresetID, stored.UpdatedAt, conv.UpdatedAt)
	}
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

	service := NewChatService(engine, convRepo, msgRepo)
	sent, err := service.SendMessage(conv.ID, "跑个命令", conv.ModelID, "", "")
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
				if req.ConversationID != conv.ID || req.RunID != sent.RunID || req.Workspace == "" || req.ToolIdentity != "shell_exec" || req.ToolRevision == 0 {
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

// TestApprovalDenyFlow 覆盖：审批上限优先于本轮选择；用户拒绝后，工具不执行，模型正常收尾。
func TestApprovalDenyFlow(t *testing.T) {
	engine, convRepo, _, bus, _ := setupMediumRiskApprovalE2E(t)

	conv := &storage.Conversation{Title: "t", ModelID: agent.MakeModelRef("p", "m")}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}

	ch, unsub := bus.Subscribe("chat:event")
	defer unsub()

	_, _, _, err := engine.RunWithOptions(context.Background(), conv.ID, "跑个命令", conv.ModelID, "", agent.RunOptions{
		ApprovalMode: tools.PermAuto, PermissionCeiling: tools.PermBalanced,
	})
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

// TestApprovalRememberFlow 覆盖：自动档仍要求高风险审批，并复用本会话已记住的授权。
func TestApprovalRememberFlow(t *testing.T) {
	engine, convRepo, _, bus, _ := setupApprovalE2E(t)

	conv := &storage.Conversation{Title: "t", ModelID: agent.MakeModelRef("p", "m")}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}

	ch, unsub := bus.Subscribe("chat:event")
	defer unsub()

	// 第一轮：审批并记住
	options := agent.RunOptions{ApprovalMode: tools.PermAuto}
	_, _, done, err := engine.RunWithOptions(context.Background(), conv.ID, "第一次", conv.ModelID, "", options)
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
	if result := <-done; result.Err != nil {
		t.Fatal(result.Err)
	}
	// 第二轮：同会话同工具，不应再出现 interrupt
	_, _, _, err = engine.RunWithOptions(context.Background(), conv.ID, "第二次", conv.ModelID, "", options)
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
