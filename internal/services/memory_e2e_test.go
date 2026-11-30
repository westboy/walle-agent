package services

import (
	"context"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/memory"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/tools/builtin"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// memoryScriptModel 第一轮保存记忆，后续轮直接回答。
type memoryScriptModel struct {
	turn int
}

func (m *memoryScriptModel) Generate(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	m.turn++
	if m.turn == 1 {
		return &schema.Message{
			Role: schema.Assistant,
			ToolCalls: []schema.ToolCall{{
				ID: "call-mem-1", Type: "function",
				Function: schema.FunctionCall{Name: "save_memory", Arguments: `{"category":"profile","content":"用户在使用 StepFun API"}`},
			}},
		}, nil
	}
	return &schema.Message{Role: schema.Assistant, Content: "好的，已记住"}, nil
}

func (m *memoryScriptModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{msg}), nil
}

func (m *memoryScriptModel) WithTools(tls []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

// TestMemorySaveE2E 覆盖 T10 验收：模型调 save_memory → 记忆落库 → 跨轮可召回。
func TestMemorySaveE2E(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	memoryMgr := memory.NewManager(storage.NewMemoryRepo(db))

	toolReg := tools.NewRegistry()
	saveMem, err := builtin.NewSaveMemory(memoryMgr)
	if err != nil {
		t.Fatal(err)
	}
	recallMem, err := builtin.NewRecallMemory(memoryMgr)
	if err != nil {
		t.Fatal(err)
	}
	if err := toolReg.Register(tools.Entry{Name: "save_memory", Risk: tools.RiskMedium, Tool: saveMem}); err != nil {
		t.Fatal(err)
	}
	if err := toolReg.Register(tools.Entry{Name: "recall_memory", Risk: tools.RiskLow, Tool: recallMem}); err != nil {
		t.Fatal(err)
	}

	bus := eventbus.New(256)
	convRepo := storage.NewConversationRepo(db)
	msgRepo := storage.NewMessageRepo(db)
	shared := &memoryScriptModel{}
	engine := agent.NewEngine(agent.EngineDeps{
		Bus: bus, ConvRepo: convRepo, MsgRepo: msgRepo,
		ToolReg:  toolReg,
		Approval: tools.NewApprovalManager(bus),
		Memory:   memoryMgr,
		ModelFactory: func(providerID, modelID string) (model.ToolCallingChatModel, error) {
			return shared, nil
		},
	})

	conv := &storage.Conversation{Title: "t", ModelID: agent.MakeModelRef("p", "m")}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}

	ch, unsub := bus.Subscribe("chat:event")
	defer unsub()

	// 第一轮：模型请求保存记忆（balanced 下 medium 需审批）
	_, _, _, err = engine.Run(context.Background(), conv.ID, "记住我用 StepFun API", agent.MakeModelRef("p", "m"), "")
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
			t.Fatal("timed out waiting for save_memory approval")
		}
	}
	if err := engine.Approval().Resolve(toolCallID, tools.ApprovalDecision{Allow: true}); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case v := <-ch:
			ev := v.(events.StreamEvent)
			if ev.Type == events.EventDone {
				goto saved
			}
			if ev.Type == events.EventError {
				t.Fatalf("unexpected error: %+v", ev.Payload)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("timed out")
		}
	}
saved:
	// 记忆已落库且可召回
	memories, err := memoryMgr.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(memories) != 1 {
		t.Fatalf("expected 1 memory, got %d", len(memories))
	}
	if memories[0].Category != "profile" || !strings.Contains(memories[0].Content, "StepFun") {
		t.Fatalf("unexpected memory: %+v", memories[0])
	}
	got, err := memoryMgr.Recall(context.Background(), "StepFun")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "StepFun") {
		t.Fatalf("recall failed:\n%s", got)
	}

	// 第二轮：新会话的系统提示应包含记忆索引（save 的跨会话价值）
	conv2 := &storage.Conversation{Title: "t2", ModelID: agent.MakeModelRef("p", "m")}
	if err := convRepo.Create(context.Background(), conv2); err != nil {
		t.Fatal(err)
	}
	instruction := engine.BuildInstructionForTest("standard")
	if !strings.Contains(instruction, "StepFun") {
		t.Fatalf("memory index missing from instruction:\n%s", instruction)
	}
}
