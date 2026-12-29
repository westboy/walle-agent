package agent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// subagentScriptModel 主 Agent 第一轮派生子任务，第三轮汇总；
// 子任务（独立调用序列）返回子任务结果。
type subagentScriptModel struct {
	mu   sync.Mutex
	turn int
}

func (m *subagentScriptModel) Generate(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	m.mu.Lock()
	m.turn++
	turn := m.turn
	m.mu.Unlock()

	// 子任务会话的输入就是任务简报本身（无历史 system 之外的对话）
	isSubtask := false
	for _, msg := range in {
		if strings.Contains(msg.Content, "分析 src/a 目录") {
			isSubtask = true
			break
		}
	}
	if isSubtask {
		return &schema.Message{Role: schema.Assistant, Content: "子任务结果：src/a 包含 3 个 Go 文件"}, nil
	}
	switch turn {
	case 1:
		return &schema.Message{
			Role: schema.Assistant,
			ToolCalls: []schema.ToolCall{{
				ID: "call-task-1", Type: "function",
				Function: schema.FunctionCall{Name: "task", Arguments: `{"brief":"分析 src/a 目录"}`},
			}},
		}, nil
	default:
		return &schema.Message{Role: schema.Assistant, Content: "汇总：src/a 有 3 个 Go 文件"}, nil
	}
}

func (m *subagentScriptModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{msg}), nil
}

func (m *subagentScriptModel) WithTools(tls []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

type failingSubagentModel struct{}

func (m *failingSubagentModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func (m *failingSubagentModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	return nil, errors.New("child model failed")
}

func (m *failingSubagentModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("child model failed")
}

func TestTaskToolReturnsChildFailureSummaryWithoutAbortingParent(t *testing.T) {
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
	echo, err := newEchoToolForTest()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"file_read", "file_write", "shell_exec"} {
		if err := toolReg.Register(tools.Entry{Name: name, Tool: echo}); err != nil {
			t.Fatal(err)
		}
	}
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: convRepo, MsgRepo: msgRepo, ToolReg: toolReg,
		Approval: tools.NewApprovalManager(bus),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) {
			return &failingSubagentModel{}, nil
		},
	})
	spawner := NewSubagentSpawner(engine, convRepo, msgRepo, bus)
	taskTool, err := spawner.TaskTool()
	if err != nil {
		t.Fatal(err)
	}
	parent := &storage.Conversation{Title: "parent", ModelID: MakeModelRef("p", "m")}
	if err := convRepo.Create(context.Background(), parent); err != nil {
		t.Fatal(err)
	}
	ctx := tools.WithRunContext(context.Background(), &tools.RunContext{
		ConversationID: parent.ID, RunID: "parent-run", MessageID: "parent-message",
		Workspace: t.TempDir(), WorkspaceBound: true, PermissionMode: tools.PermAuto,
	})
	out, err := taskTool.InvokableRun(ctx, `{"brief":"fail child"}`)
	if err != nil || !strings.Contains(out, "子任务未正常完成") {
		t.Fatalf("child failure must return non-fatal summary text to parent model, out=%q err=%v", out, err)
	}
}

func TestSubagentDisplayDegradationDoesNotFailParentTask(t *testing.T) {
	for _, tc := range []struct {
		name    string
		trigger string
	}{
		{name: "thinking", trigger: `CREATE TRIGGER reject_child_thinking BEFORE INSERT ON message_parts
			WHEN NEW.type = 'thinking' AND NEW.progress_part_id IS NOT NULL AND NEW.message_id IN (SELECT m.id FROM messages m JOIN conversations c ON c.id = m.conversation_id WHERE c.archived = 1)
			BEGIN SELECT RAISE(ABORT, 'injected child thinking display failure'); END`},
		{name: "call", trigger: `CREATE TRIGGER reject_child_call BEFORE UPDATE OF state ON message_progress_calls
			WHEN NEW.state = 'succeeded' AND NEW.batch_id IN (SELECT p.id FROM message_progress_parts p JOIN messages m ON m.id = p.message_id
				JOIN conversations c ON c.id = m.conversation_id WHERE c.archived = 1)
			BEGIN SELECT RAISE(ABORT, 'injected child call display failure'); END`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bus, db := newTestEnv(t)
			convRepo := storage.NewConversationRepo(db)
			msgRepo := storage.NewMessageRepo(db)
			runRepo := storage.NewRunRepo(db, testTaskPolicy())
			registry := tools.NewRegistry()
			invocations := new(atomic.Int32)
			for _, name := range []string{"file_read", "file_write", "shell_exec"} {
				implementation, err := utils.InferTool(name, name, func(_ context.Context, in struct {
					Text string `json:"text"`
				}) (string, error) {
					if name == "file_read" {
						invocations.Add(1)
					}
					return in.Text, nil
				})
				if err != nil {
					t.Fatal(err)
				}
				entry := tools.Entry{Name: name, Tool: implementation, Risk: tools.RiskLow, Effect: tools.EffectNone}
				if name != "file_read" {
					entry.Risk, entry.Effect = tools.RiskHigh, tools.EffectReported
				}
				if err := registry.Register(entry); err != nil {
					t.Fatal(err)
				}
			}
			childModel := &autoTaskModel{script: func(_ context.Context, turn int) (*schema.Message, error) {
				if turn == 1 {
					return &schema.Message{Role: schema.Assistant, Content: "子任务执行中。", ReasoningContent: "子任务思考", ToolCalls: []schema.ToolCall{{
						ID: "child-read", Type: "function", Function: schema.FunctionCall{Name: "file_read", Arguments: `{"text":"child"}`},
					}}}, nil
				}
				return schema.AssistantMessage("子任务展示降级但业务完成。", nil), nil
			}}
			engine := NewEngine(EngineDeps{Bus: bus, ConvRepo: convRepo, MsgRepo: msgRepo, RunRepo: runRepo,
				ToolReg: registry, Approval: tools.NewApprovalManager(bus), EnableConversationProgress: true,
				ModelFactory: func(string, string) (model.ToolCallingChatModel, error) { return childModel, nil }})
			spawner := NewSubagentSpawner(engine, convRepo, msgRepo, bus)
			taskTool, err := spawner.TaskTool()
			if err != nil {
				t.Fatal(err)
			}
			parent := &storage.Conversation{Title: "parent", ModelID: MakeModelRef("p", "m")}
			if err := convRepo.Create(t.Context(), parent); err != nil {
				t.Fatal(err)
			}
			if _, err := db.SQL.Exec(tc.trigger); err != nil {
				t.Fatal(err)
			}
			ctx := tools.WithRunContext(t.Context(), &tools.RunContext{ConversationID: parent.ID, RunID: "parent-run", MessageID: "parent-message",
				Workspace: t.TempDir(), WorkspaceBound: true, PermissionMode: tools.PermAuto})
			summary, err := taskTool.InvokableRun(ctx, `{"brief":"验证子任务展示降级"}`)
			if err != nil || !strings.Contains(summary, "子任务展示降级但业务完成") || invocations.Load() != 1 {
				t.Fatalf("display degradation changed child result: summary=%q err=%v calls=%d", summary, err, invocations.Load())
			}
			var childID string
			if err := db.SQL.QueryRowContext(t.Context(), `SELECT id FROM conversations WHERE archived = 1 ORDER BY created_at LIMIT 1`).Scan(&childID); err != nil {
				t.Fatalf("child conversation was not created: %v", err)
			}
			child, err := convRepo.Get(t.Context(), childID)
			if err != nil || !child.Archived {
				t.Fatalf("child conversation = %+v, err=%v", child, err)
			}
			runs, err := runRepo.ListByConversation(t.Context(), child.ID)
			if err != nil || len(runs) != 1 || runs[0].Status != storage.RunDone {
				t.Fatalf("child run did not complete: runs=%+v err=%v", runs, err)
			}
			progress, err := msgRepo.GetMessageProgress(t.Context(), child.ID, runs[0].ID, runs[0].AssistantMessageID)
			if err != nil || !progress.Finalized {
				t.Fatalf("child progress was not finalized: progress=%+v err=%v", progress, err)
			}
			if tc.name == "thinking" {
				foundFallback := false
				for _, part := range progress.Parts {
					if !part.IsThinking {
						continue
					}
					foundFallback = true
					if part.Thinking != "子任务思考" || part.Sealed {
						t.Fatalf("thinking fallback was not preserved: %+v", part)
					}
				}
				if !foundFallback {
					t.Fatalf("thinking display failure was not exercised: %+v", progress.Parts)
				}
			}
			if tc.name == "call" {
				for _, part := range progress.Parts {
					for _, call := range part.Calls {
						if call.State == storage.ProgressCallSucceeded {
							t.Fatalf("call display failure was not exercised: %+v", call)
						}
					}
				}
			}
		})
	}
}

func TestSubagentBatchProgressFailureDegradesAndCompletesChildRun(t *testing.T) {
	bus, db := newTestEnv(t)
	convRepo := storage.NewConversationRepo(db)
	msgRepo := storage.NewMessageRepo(db)
	runRepo := storage.NewRunRepo(db, testTaskPolicy())
	registry := tools.NewRegistry()
	invocations := new(atomic.Int32)
	for _, name := range []string{"file_read", "file_write", "shell_exec"} {
		implementation, err := utils.InferTool(name, name, func(_ context.Context, in struct {
			Text string `json:"text"`
		}) (string, error) {
			invocations.Add(1)
			return in.Text, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		entry := tools.Entry{Name: name, Tool: implementation, Risk: tools.RiskLow, Effect: tools.EffectNone}
		if name != "file_read" {
			entry.Risk, entry.Effect = tools.RiskHigh, tools.EffectReported
		}
		if err := registry.Register(entry); err != nil {
			t.Fatal(err)
		}
	}
	childModel := &autoTaskModel{script: func(_ context.Context, turn int) (*schema.Message, error) {
		if turn == 1 {
			return schema.AssistantMessage("准备调用工具。", []schema.ToolCall{{ID: "child-read", Type: "function",
				Function: schema.FunctionCall{Name: "file_read", Arguments: `{"text":"child"}`}}}), nil
		}
		return schema.AssistantMessage("不应到达", nil), nil
	}}
	engine := NewEngine(EngineDeps{Bus: bus, ConvRepo: convRepo, MsgRepo: msgRepo, RunRepo: runRepo,
		ToolReg: registry, Approval: tools.NewApprovalManager(bus), EnableConversationProgress: true,
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) { return childModel, nil }})
	spawner := NewSubagentSpawner(engine, convRepo, msgRepo, bus)
	taskTool, err := spawner.TaskTool()
	if err != nil {
		t.Fatal(err)
	}
	parent := &storage.Conversation{Title: "parent", ModelID: MakeModelRef("p", "m")}
	if err := convRepo.Create(t.Context(), parent); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL.Exec(`CREATE TRIGGER reject_child_batch BEFORE INSERT ON message_progress_parts
		WHEN NEW.kind = 'tool_batch' AND NEW.message_id IN (SELECT m.id FROM messages m JOIN conversations c ON c.id = m.conversation_id WHERE c.archived = 1)
		BEGIN SELECT RAISE(ABORT, 'injected child batch failure'); END`); err != nil {
		t.Fatal(err)
	}
	ctx := tools.WithRunContext(t.Context(), &tools.RunContext{ConversationID: parent.ID, RunID: "parent-run", MessageID: "parent-message",
		Workspace: t.TempDir(), WorkspaceBound: true, PermissionMode: tools.PermAuto})
	out, err := taskTool.InvokableRun(ctx, `{"brief":"验证子任务批次失败降级"}`)
	if err != nil || strings.TrimSpace(out) == "" || invocations.Load() != 1 {
		t.Fatalf("child batch display failure must degrade without blocking dispatch: out=%q err=%v calls=%d", out, err, invocations.Load())
	}
	var childID string
	if err := db.SQL.QueryRowContext(t.Context(), `SELECT id FROM conversations WHERE archived = 1 ORDER BY created_at LIMIT 1`).Scan(&childID); err != nil {
		t.Fatal(err)
	}
	runs, err := runRepo.ListByConversation(t.Context(), childID)
	if err != nil || len(runs) != 1 || runs[0].Status != storage.RunDone {
		t.Fatalf("child run must complete done despite tool_batch display failure: %+v, err=%v", runs, err)
	}
}

// TestSubagentTaskFlow 覆盖 T4 验收：主 Agent 派生子任务 → 子会话独立执行 → 摘要回填。
func TestSubagentTaskFlow(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	bus := eventbus.New(256)
	convRepo := storage.NewConversationRepo(db)
	msgRepo := storage.NewMessageRepo(db)

	shared := &subagentScriptModel{}
	toolReg := tools.NewRegistry()
	// minimal 预设白名单需要这些工具存在（子会话用 minimal）
	echo, err := newEchoToolForTest()
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"file_read", "file_write", "shell_exec", "task"} {
		if err := toolReg.Register(tools.Entry{Name: n, Risk: tools.RiskLow, Tool: echo}); err != nil {
			t.Fatal(err)
		}
	}
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: convRepo, MsgRepo: msgRepo,
		ToolReg:  toolReg,
		Approval: tools.NewApprovalManager(bus),
		ModelFactory: func(providerID, modelID string) (model.ToolCallingChatModel, error) {
			return shared, nil
		},
	})
	spawner := NewSubagentSpawner(engine, convRepo, msgRepo, bus)
	taskTool, err := spawner.TaskTool()
	if err != nil {
		t.Fatal(err)
	}
	if err := toolReg.Register(tools.Entry{Name: "task", Risk: tools.RiskMedium, Tool: taskTool}); err != nil {
		t.Fatal(err)
	}

	conv := &storage.Conversation{Title: "t", ModelID: MakeModelRef("p", "m")}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}

	ch, unsub := bus.Subscribe("chat:event")
	defer unsub()

	_, assistantMsg, done, err := engine.Run(context.Background(), conv.ID, "分别总结目录", MakeModelRef("p", "m"), "")
	if err != nil {
		t.Fatal(err)
	}

	// 收集事件直到 done
	var toolOutput string
	var childConvID string
	sawStart, sawEnd := false, false
	deadline := time.After(10 * time.Second)
	for {
		select {
		case v := <-ch:
			ev := v.(events.StreamEvent)
			if ev.MessageID != assistantMsg.ID {
				continue
			}
			switch ev.Type {
			case events.EventInterrupt:
				// task 是 medium 风险，balanced 下需审批
				req := ev.Payload.(tools.ApprovalRequest)
				if err := engine.Approval().Resolve(req.ToolCallID, tools.ApprovalDecision{Allow: true}); err != nil {
					t.Fatal(err)
				}
			case events.EventToolResult:
				toolOutput, _ = ev.Payload.(map[string]any)["output"].(string)
			case events.EventSubagentStart:
				sawStart = true
				if p, ok := ev.Payload.(subagentEvent); ok {
					childConvID = p.ChildConversationID
				}
			case events.EventSubagentEnd:
				sawEnd = true
			case events.EventDone:
				goto finished
			case events.EventError:
				t.Fatalf("unexpected error: %+v", ev.Payload)
			}
		case <-deadline:
			t.Fatal("timed out")
		}
	}
finished:
	<-done

	// 1. 摘要回填：主 Agent 收到子任务结果
	if !strings.Contains(toolOutput, "src/a 包含 3 个 Go 文件") {
		t.Fatalf("subagent summary not returned: %q", toolOutput)
	}
	// 2. subagent 事件成对出现
	if !sawStart || !sawEnd {
		t.Fatalf("subagent events missing: start=%v end=%v", sawStart, sawEnd)
	}
	// 3. 子会话是隐藏的（archived=1）且有两条消息
	if childConvID == "" {
		t.Fatal("child conversation id not reported")
	}
	childConv, err := convRepo.Get(context.Background(), childConvID)
	if err != nil {
		t.Fatalf("child conversation not found: %v", err)
	}
	if !childConv.Archived {
		t.Fatal("child conversation should be archived (hidden)")
	}
	childMsgs, err := msgRepo.ListByConversation(context.Background(), childConv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(childMsgs) != 2 {
		t.Fatalf("child conversation should have user+assistant, got %d", len(childMsgs))
	}
	// 4. 父会话结构：user + 最终 assistant（子任务结果经 tool_result 回到模型，
	// 由 ADK 内部会话保留，不落 message_parts——轨迹见 run_events）
	mainMsgs, _ := msgRepo.ListByConversation(context.Background(), conv.ID)
	if len(mainMsgs) != 2 {
		t.Fatalf("parent conversation should have user+assistant, got %d", len(mainMsgs))
	}
	var finalText string
	for _, p := range mainMsgs[1].Parts {
		if p.Type == storage.PartText {
			finalText += p.Content
		}
	}
	if !strings.Contains(finalText, "src/a 有 3 个 Go 文件") {
		t.Fatalf("final answer should summarize subagent result: %q", finalText)
	}
}

func TestFilterSubagentTools(t *testing.T) {
	registry := tools.NewRegistry()
	echo, err := newEchoToolForTest()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"file_read", "task", "task_batch", "TaskCreate", "TaskList", "TaskGet", "TaskUpdate", "TaskComplete", "mcp__srv__read",
	} {
		if err := registry.Register(tools.Entry{Name: name, Tool: echo}); err != nil {
			t.Fatalf("register %s: %v", name, err)
		}
	}
	tests := []struct {
		name      string
		requested []string
		want      string
	}{
		{name: "recursive suffix wildcard", requested: []string{"task*"}, want: ""},
		{name: "work item suffix wildcard", requested: []string{"Task*"}, want: ""},
		{name: "all tools expanded before filtering", requested: []string{"*"}, want: "file_read,mcp__srv__read"},
		{name: "unrelated wildcard retained", requested: []string{"mcp__*"}, want: "mcp__srv__read"},
		{name: "exact names filtered", requested: []string{"file_read", "task", "TaskCreate"}, want: "file_read"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := filterSubagentTools(registry, tt.requested)
			if err != nil {
				t.Fatalf("filter tools: %v", err)
			}
			if strings.Join(got, ",") != tt.want {
				t.Fatalf("filtered tools = %v, want %q", got, tt.want)
			}
		})
	}
}

func TestFilterSubagentToolsIgnoresUnregisteredWorkItemTools(t *testing.T) {
	registry := tools.NewRegistry()
	echo, err := newEchoToolForTest()
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(tools.Entry{Name: "file_read", Tool: echo}); err != nil {
		t.Fatal(err)
	}
	got, err := filterSubagentTools(registry, []string{"file_read", "TaskCreate", "TaskList", "TaskGet", "TaskUpdate", "TaskComplete"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "file_read" {
		t.Fatalf("filtered tools = %v, want [file_read]", got)
	}
}

func TestFilterSubagentToolsRejectsUnknown(t *testing.T) {
	registry := tools.NewRegistry()
	if _, err := filterSubagentTools(registry, []string{"missing"}); err == nil {
		t.Fatal("unknown tool must fail closed")
	}
}

// newEchoToolForTest 创建回显工具（测试替身）。
func newEchoToolForTest() (tool.InvokableTool, error) {
	return utils.InferTool("echo", "回显", func(ctx context.Context, in struct {
		Text string `json:"text"`
	}) (string, error) {
		return in.Text, nil
	})
}

func TestSubagentLastAssistantTextReturnsReadError(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	spawner := &SubagentSpawner{msgRepo: storage.NewMessageRepo(db)}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := spawner.lastAssistantText(context.Background(), "child"); err == nil {
		t.Fatal("child history read failure must be returned")
	}
}
