package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/tools/builtin"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// TestToolCallPayloadMarshalable 回归：tool_call 事件的 payload 必须可 JSON 序列化。
// 历史 bug：流式参数分片（""、'{"path":' 等非法 JSON）装入 json.RawMessage 后
// json.Marshal 直接失败，事件被 Wails 静默丢弃，前端工具卡片永不渲染。
func TestToolCallPayloadMarshalable(t *testing.T) {
	for _, args := range []string{"", `{"path":`, ` "go.mod"}`, `{"path":"go.mod"}`} {
		ev := events.StreamEvent{
			ConversationID: "c1",
			MessageID:      "m1",
			Type:           events.EventToolCall,
			Payload:        toolCallPayload("call-1", "file_read", args, "running"),
		}
		b, err := json.Marshal(ev)
		if err != nil {
			t.Fatalf("args=%q: 事件序列化失败（前端将收不到 tool_call）: %v", args, err)
		}
		if !strings.Contains(string(b), `"type":"tool_call"`) {
			t.Fatalf("args=%q: 序列化结果异常: %s", args, b)
		}
	}
	// 完整参数必须保持 JSON 对象形态（前端按对象解析高亮）
	p := toolCallPayload("call-1", "file_read", `{"path":"go.mod"}`, "running")
	b, _ := json.Marshal(p)
	var decoded struct {
		Input map[string]string `json:"input"`
	}
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatalf("payload 反序列化失败: %v", err)
	}
	if decoded.Input["path"] != "go.mod" {
		t.Fatalf("input 丢失: %s", b)
	}
}

// fragmentModel 模拟真实 OpenAI 兼容流：工具调用参数分多个 chunk 下发，
// 仅首片带 id 与名称，后续分片只有参数片段（线上 DeepSeek/OpenAI 均如此）。
type fragmentModel struct{ turn int }

func (m *fragmentModel) Generate(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	m.turn++
	if m.turn == 1 {
		return &schema.Message{
			Role:      schema.Assistant,
			ToolCalls: []schema.ToolCall{{ID: "call-frag", Type: "function", Function: schema.FunctionCall{Name: "file_read", Arguments: `{"path":"a.txt"}`}}},
		}, nil
	}
	return &schema.Message{Role: schema.Assistant, Content: "done"}, nil
}

func (m *fragmentModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	m.turn++
	if m.turn == 1 {
		zero := 0
		return schema.StreamReaderFromArray([]*schema.Message{
			{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{Index: &zero, ID: "call-frag", Type: "function", Function: schema.FunctionCall{Name: "file_read", Arguments: ""}}}},
			{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{Index: &zero, Function: schema.FunctionCall{Arguments: `{"path":`}}}},
			{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{Index: &zero, Function: schema.FunctionCall{Arguments: `"a.txt"}`}}}},
		}), nil
	}
	return schema.StreamReaderFromArray([]*schema.Message{{Role: schema.Assistant, Content: "done"}}), nil
}

func (m *fragmentModel) WithTools(tools []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

// TestStreamingToolCallFragments 回归：流式分片工具调用必须补发参数完整、
// 可被 Wails 投递的 tool_call 事件（分片直接 emit 会被序列化失败丢弃）。
func TestStreamingToolCallFragments(t *testing.T) {
	ws := t.TempDir()
	os.WriteFile(filepath.Join(ws, "a.txt"), []byte("frag-content"), 0o644)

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
			return &fragmentModel{}, nil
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

	var toolCallArgs string
	var toolResultOutput string
	var toolCallCount int
	deadline := time.After(10 * time.Second)
	for {
		select {
		case v := <-eventCh:
			ev := v.(events.StreamEvent)
			if ev.MessageID != assistantMsg.ID {
				continue
			}
			switch ev.Type {
			case events.EventToolCall:
				toolCallCount++
				// 投递前提：整个事件必须可序列化（Wails Emit 的 Marshal 失败即丢弃）
				if _, err := json.Marshal(ev); err != nil {
					t.Fatalf("tool_call 事件不可序列化: %v", err)
				}
				p := ev.Payload.(map[string]any)
				if raw, ok := p["input"]; ok {
					b, _ := json.Marshal(raw)
					toolCallArgs = string(b)
				}
			case events.EventToolResult:
				p := ev.Payload.(map[string]any)
				toolResultOutput, _ = p["output"].(string)
			case events.EventDone, events.EventError:
				goto finished
			}
		case <-deadline:
			t.Fatal("timed out")
		}
	}
finished:
	// 分片累积后只补发一次，且参数必须是完整 JSON
	if toolCallCount != 1 {
		t.Fatalf("tool_call 事件数量 = %d，期望 1（分片不应逐片 emit）", toolCallCount)
	}
	var args map[string]string
	if err := json.Unmarshal([]byte(toolCallArgs), &args); err != nil {
		t.Fatalf("tool_call 参数不是完整 JSON: %q err=%v", toolCallArgs, err)
	}
	if args["path"] != "a.txt" {
		t.Fatalf("tool_call 参数不完整: %q", toolCallArgs)
	}
	// 工具确实执行了
	if !strings.Contains(toolResultOutput, "frag-content") {
		t.Fatalf("tool_result 输出异常: %q", toolResultOutput)
	}
}
