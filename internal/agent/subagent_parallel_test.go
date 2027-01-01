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

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// batchScriptModel 主 Agent 第一轮派发 task_batch（3 个子任务，其中 1 个失败），
// 第二轮汇总；子任务各自返回结果（B 失败）。记录并发在途数以验证并行度。
type batchScriptModel struct {
	mu          sync.Mutex
	parentTurn  int
	inFlight    int32
	maxInFlight int32
	overlap     chan struct{}
	overlapOnce sync.Once
}

func (m *batchScriptModel) Generate(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	var joined strings.Builder
	for _, msg := range in {
		joined.WriteString(msg.Content)
	}
	text := joined.String()

	if strings.Contains(text, "批量处理三个目录") {
		m.mu.Lock()
		m.parentTurn++
		turn := m.parentTurn
		m.mu.Unlock()
		if turn == 1 {
			return &schema.Message{
				Role: schema.Assistant,
				ToolCalls: []schema.ToolCall{{
					ID: "call-batch-1", Type: "function",
					Function: schema.FunctionCall{Name: "task_batch", Arguments: `{"tasks":[
						{"brief":"子任务A：分析目录 a"},
						{"brief":"子任务B：分析目录 b"},
						{"brief":"子任务C：分析目录 c"}
					]}`},
				}},
			}, nil
		}
		return &schema.Message{Role: schema.Assistant, Content: "批量汇总完成"}, nil
	}

	cur := atomic.AddInt32(&m.inFlight, 1)
	for {
		max := atomic.LoadInt32(&m.maxInFlight)
		if cur <= max || atomic.CompareAndSwapInt32(&m.maxInFlight, max, cur) {
			break
		}
	}
	defer atomic.AddInt32(&m.inFlight, -1)
	// 子模型在至少两个子任务实际就绪后继续，避免依赖本机 I/O 耗时。
	if cur >= 2 {
		m.overlapOnce.Do(func() { close(m.overlap) })
	}
	select {
	case <-m.overlap:
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	switch {
	case strings.Contains(text, "子任务A"):
		return &schema.Message{Role: schema.Assistant, Content: "结果A-ok"}, nil
	case strings.Contains(text, "子任务B"):
		return nil, errors.New("HTTP 401 Unauthorized")
	case strings.Contains(text, "子任务C"):
		return &schema.Message{Role: schema.Assistant, Content: "结果C-ok"}, nil
	}
	return &schema.Message{Role: schema.Assistant, Content: "未知子任务"}, nil
}

func (m *batchScriptModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{msg}), nil
}

func (m *batchScriptModel) WithTools(tls []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

// TestTaskBatchParallelFlow 覆盖 M6 T4 验收：并行派发、并发度可观测、按序聚合、单失败不影响其余。
func TestTaskBatchParallelFlow(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	bus := eventbus.New(512)
	convRepo := storage.NewConversationRepo(db)
	msgRepo := storage.NewMessageRepo(db)

	shared := &batchScriptModel{overlap: make(chan struct{})}
	toolReg := tools.NewRegistry()
	echo, err := newEchoToolForTest()
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"file_read", "file_write", "shell_exec"} {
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
	batchTool, err := spawner.BatchTool()
	if err != nil {
		t.Fatal(err)
	}
	if err := toolReg.Register(tools.Entry{Name: "task_batch", Risk: tools.RiskMedium, Tool: batchTool}); err != nil {
		t.Fatal(err)
	}

	conv := &storage.Conversation{Title: "t", ModelID: MakeModelRef("p", "m")}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}

	ch, unsub := bus.Subscribe("chat:event")
	defer unsub()

	_, assistantMsg, done, err := engine.Run(t.Context(), conv.ID, "批量处理三个目录", MakeModelRef("p", "m"), "")
	if err != nil {
		t.Fatal(err)
	}

	var toolOutput string
	var childConvIDs []string
	startN, endN := 0, 0
	deadline := time.After(20 * time.Second)
	for {
		select {
		case v := <-ch:
			ev := v.(events.StreamEvent)
			if ev.MessageID != assistantMsg.ID {
				continue
			}
			switch ev.Type {
			case events.EventInterrupt:
				req := ev.Payload.(tools.ApprovalRequest)
				if err := engine.Approval().Resolve(req.ToolCallID, tools.ApprovalDecision{Allow: true}); err != nil {
					t.Fatal(err)
				}
			case events.EventToolResult:
				toolOutput, _ = ev.Payload.(map[string]any)["output"].(string)
			case events.EventSubagentStart:
				startN++
				if p, ok := ev.Payload.(subagentEvent); ok {
					childConvIDs = append(childConvIDs, p.ChildConversationID)
				}
			case events.EventSubagentEnd:
				endN++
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

	// 1. 并行度：3 个子任务默认并行上限 3，至少两个重叠执行
	if shared.maxInFlight < 2 {
		t.Fatalf("expected concurrent execution (maxInFlight=%d)", shared.maxInFlight)
	}
	if shared.maxInFlight > defaultBatchParallel {
		t.Fatalf("maxInFlight=%d exceeds default parallel cap %d", shared.maxInFlight, defaultBatchParallel)
	}
	// 2. 聚合按输入序：A 成功、B 失败、C 成功
	for _, want := range []string{
		"[1] 子任务A：分析目录 a: 结果A-ok",
		"[2] 子任务B：分析目录 b: 未完成",
		"子任务未正常完成",
		"[3] 子任务C：分析目录 c: 结果C-ok",
	} {
		if !strings.Contains(toolOutput, want) {
			t.Fatalf("aggregated output missing %q:\n%s", want, toolOutput)
		}
	}
	// 3. 每个子任务一对 start/end 事件
	if startN != 3 || endN != 3 {
		t.Fatalf("subagent events: start=%d end=%d, want 3/3", startN, endN)
	}
	// 4. 三个隐藏子会话
	if len(childConvIDs) != 3 {
		t.Fatalf("expected 3 child conversations, got %d", len(childConvIDs))
	}
	for _, id := range childConvIDs {
		child, err := convRepo.Get(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if !child.Archived {
			t.Fatalf("child conversation %s should be archived", id)
		}
	}
	// 5. 父会话终态：user + assistant（汇总文本）
	mainMsgs, _ := msgRepo.ListByConversation(context.Background(), conv.ID)
	if len(mainMsgs) != 2 {
		t.Fatalf("parent should have user+assistant, got %d", len(mainMsgs))
	}
	var finalText string
	for _, p := range mainMsgs[1].Parts {
		if p.Type == storage.PartText {
			finalText += p.Content
		}
	}
	if !strings.Contains(finalText, "批量汇总完成") {
		t.Fatalf("final answer = %q", finalText)
	}
}

type batchAnchorModel struct {
	mu        sync.Mutex
	parentRun int
}

func (m *batchAnchorModel) Generate(_ context.Context, in []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	var text strings.Builder
	for _, message := range in {
		text.WriteString(message.Content)
	}
	if !strings.Contains(text.String(), "ANCHOR_PARENT_TRIGGER") {
		return schema.AssistantMessage("子任务结果", nil), nil
	}
	m.mu.Lock()
	m.parentRun++
	turn := m.parentRun
	m.mu.Unlock()
	if turn == 1 {
		return &schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{
			ID: "call-batch-anchor", Type: "function",
			Function: schema.FunctionCall{Name: "task_batch", Arguments: `{"tasks":[{"brief":"锚点子任务A"},{"brief":"锚点子任务B"}]}`},
		}}}, nil
	}
	return schema.AssistantMessage("锚点批次完成", nil), nil
}

func (m *batchAnchorModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	message, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{message}), nil
}

func (m *batchAnchorModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

// TestTaskBatchProgressAnchorsAndInputOrder 验证并发隔离不丢父调用锚点，且批次序号来自输入而非到达顺序。
func TestTaskBatchProgressAnchorsAndInputOrder(t *testing.T) {
	bus, db := newTestEnv(t)
	convRepo := storage.NewConversationRepo(db)
	msgRepo := storage.NewMessageRepo(db)
	runRepo := storage.NewRunRepo(db, testTaskPolicy())
	toolReg := tools.NewRegistry()
	echo, err := newEchoToolForTest()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"file_read", "file_write", "shell_exec"} {
		if err := toolReg.Register(tools.Entry{Name: name, Risk: tools.RiskLow, Tool: echo}); err != nil {
			t.Fatal(err)
		}
	}
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: convRepo, MsgRepo: msgRepo, RunRepo: runRepo,
		ToolReg: toolReg, Approval: tools.NewApprovalManager(bus), EnableConversationProgress: true,
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) {
			return &batchAnchorModel{}, nil
		},
	})
	spawner := NewSubagentSpawner(engine, convRepo, msgRepo, bus)
	batchTool, err := spawner.BatchTool()
	if err != nil {
		t.Fatal(err)
	}
	if err := toolReg.Register(tools.Entry{Name: "task_batch", Risk: tools.RiskMedium, Tool: batchTool}); err != nil {
		t.Fatal(err)
	}
	conversation := &storage.Conversation{Title: "anchors", ModelID: MakeModelRef("p", "m")}
	if err := convRepo.Create(t.Context(), conversation); err != nil {
		t.Fatal(err)
	}
	ch, unsub := bus.Subscribe("chat:event")
	defer unsub()
	_, assistant, done, err := engine.Run(t.Context(), conversation.ID, "ANCHOR_PARENT_TRIGGER", MakeModelRef("p", "m"), "")
	if err != nil {
		t.Fatal(err)
	}
	starts := map[string]subagentEvent{}
	ends := map[string]subagentEvent{}
	deadline := time.After(20 * time.Second)
	for {
		select {
		case value := <-ch:
			event := value.(events.StreamEvent)
			if event.MessageID != assistant.ID {
				continue
			}
			switch event.Type {
			case events.EventInterrupt:
				request := event.Payload.(tools.ApprovalRequest)
				if err := engine.Approval().Resolve(request.ToolCallID, tools.ApprovalDecision{Allow: true}); err != nil {
					t.Fatal(err)
				}
			case events.EventSubagentStart:
				payload := event.Payload.(subagentEvent)
				starts[payload.Brief] = payload
			case events.EventSubagentEnd:
				payload := event.Payload.(subagentEvent)
				ends[payload.Brief] = payload
			case events.EventDone:
				goto finished
			case events.EventError:
				t.Fatalf("unexpected error: %+v", event.Payload)
			}
		case <-deadline:
			t.Fatal("timed out waiting for anchor batch")
		}
	}
finished:
	<-done
	progress, err := msgRepo.GetMessageProgress(t.Context(), conversation.ID, assistant.RunID, assistant.ID)
	if err != nil {
		t.Fatal(err)
	}
	var batchID, callID string
	for _, part := range progress.Parts {
		if part.Kind != storage.ProgressPartToolBatch {
			continue
		}
		for _, call := range part.Calls {
			if call.Name == "task_batch" {
				batchID, callID = part.ID, call.ID
			}
		}
	}
	if batchID == "" || callID == "" {
		t.Fatalf("task_batch progress anchor missing: batch=%q call=%q", batchID, callID)
	}
	for index, brief := range []string{"锚点子任务A", "锚点子任务B"} {
		start, ok := starts[brief]
		if !ok {
			t.Fatalf("missing start for %s", brief)
		}
		end, ok := ends[brief]
		if !ok {
			t.Fatalf("missing end for %s", brief)
		}
		for _, payload := range []subagentEvent{start, end} {
			if payload.ProgressBatchID != batchID || payload.ProgressCallID != callID {
				t.Fatalf("%s anchor = %q/%q, want %q/%q", brief, payload.ProgressBatchID, payload.ProgressCallID, batchID, callID)
			}
			if payload.BatchIndex == nil || *payload.BatchIndex != index {
				t.Fatalf("%s batch index = %v, want %d", brief, payload.BatchIndex, index)
			}
		}
	}
}

type emptyBatchThenFinalModel struct {
	mu        sync.Mutex
	parent    int
	corrected bool
}

func (m *emptyBatchThenFinalModel) Generate(_ context.Context, in []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	var text strings.Builder
	for _, msg := range in {
		text.WriteString(msg.Content)
	}
	if strings.Contains(text.String(), "批量子任务不能为空") && strings.Contains(text.String(), "task_batch") {
		m.mu.Lock()
		m.corrected = true
		m.mu.Unlock()
		return &schema.Message{Role: schema.Assistant, Content: "已修正空批次参数"}, nil
	}
	m.mu.Lock()
	m.parent++
	turn := m.parent
	m.mu.Unlock()
	if turn == 1 {
		return &schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{
			ID: "call-empty-batch", Type: "function",
			Function: schema.FunctionCall{Name: "task_batch", Arguments: `{"tasks":[]}`},
		}}}, nil
	}
	return &schema.Message{Role: schema.Assistant, Content: "未收到参数纠正结果"}, nil
}

func (m *emptyBatchThenFinalModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{msg}), nil
}

func (m *emptyBatchThenFinalModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func TestTaskBatchInvalidInputReturnsToModel(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	bus := eventbus.New(512)
	convRepo := storage.NewConversationRepo(db)
	msgRepo := storage.NewMessageRepo(db)
	toolReg := tools.NewRegistry()
	script := &emptyBatchThenFinalModel{}
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: convRepo, MsgRepo: msgRepo, ToolReg: toolReg,
		Approval: tools.NewApprovalManager(bus),
		ModelFactory: func(providerID, modelID string) (model.ToolCallingChatModel, error) {
			return script, nil
		},
	})
	spawner := NewSubagentSpawner(engine, convRepo, msgRepo, bus)
	batchTool, err := spawner.BatchTool()
	if err != nil {
		t.Fatal(err)
	}
	if err := toolReg.Register(tools.Entry{Name: "task_batch", Risk: tools.RiskMedium, Effect: tools.EffectOpaque, Tool: batchTool}); err != nil {
		t.Fatal(err)
	}
	conv := &storage.Conversation{Title: "t", ModelID: MakeModelRef("p", "m")}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	preset := &Preset{ID: "batch-input-test", Tools: []string{"task_batch"}, PermissionMode: tools.PermAuto}
	_, assistant, done, err := engine.RunWithPresetAndOptions(t.Context(), conv.ID, "调用空批次", MakeModelRef("p", "m"), preset, RunOptions{maxIterations: 5})
	if err != nil {
		t.Fatal(err)
	}
	result := <-done
	if result.Status != storage.StatusDone {
		t.Fatalf("run result = %+v", result)
	}
	script.mu.Lock()
	corrected := script.corrected
	script.mu.Unlock()
	if !corrected {
		t.Fatal("model did not receive the task_batch validation result")
	}
	assistant, err = msgRepo.Get(t.Context(), assistant.ID)
	if err != nil {
		t.Fatal(err)
	}
	parts, err := msgRepo.ListParts(t.Context(), assistant.ID)
	if err != nil {
		t.Fatal(err)
	}
	var finalText string
	for _, part := range parts {
		if part.Type == storage.PartText {
			finalText += part.Content
		}
	}
	if !strings.Contains(finalText, "已修正空批次参数") {
		t.Fatalf("final text = %q", finalText)
	}
}

// TestTaskBatchValidation 覆盖入参契约：空批、超量、空简报、缺 run context。
func TestTaskBatchValidation(t *testing.T) {
	spawner := NewSubagentSpawner(nil, nil, nil, nil)

	if _, err := spawner.runBatch(context.Background(), batchInput{}); !errors.Is(err, tools.ErrToolInput) {
		t.Fatalf("empty batch error = %v, want ErrToolInput", err)
	}
	tooMany := batchInput{Tasks: make([]batchTask, maxBatchTasks+1)}
	for i := range tooMany.Tasks {
		tooMany.Tasks[i].Brief = "x"
	}
	if _, err := spawner.runBatch(context.Background(), tooMany); !errors.Is(err, tools.ErrToolInput) {
		t.Fatalf("oversized batch error = %v, want ErrToolInput", err)
	}
	if _, err := spawner.runBatch(context.Background(), batchInput{Tasks: []batchTask{{Brief: "  "}}}); !errors.Is(err, tools.ErrToolInput) {
		t.Fatalf("blank brief error = %v, want ErrToolInput", err)
	}
	// 缺 run context 在参数合法之后才报（与 spawn 一致）
	if _, err := spawner.runBatch(context.Background(), batchInput{Tasks: []batchTask{{Brief: "ok"}}}); err == nil {
		t.Fatal("expected error without run context")
	}
}

// TestBatchParallelCapClamp 覆盖 MaxParallel 收敛：超上限截断、缺省 3、不小于任务数。
func TestBatchParallelCapClamp(t *testing.T) {
	cases := []struct {
		name        string
		maxParallel int
		tasks       int
		want        int
	}{
		{"default", 0, 3, defaultBatchParallel},
		{"over-cap", 99, 2, 2},
		{"below-task-count", 2, 5, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tasks := make([]batchTask, tc.tasks)
			for i := range tasks {
				tasks[i].Brief = "x"
			}
			got := clampParallel(tc.maxParallel, len(tasks))
			if got != tc.want {
				t.Fatalf("clampParallel(%d, %d) = %d, want %d", tc.maxParallel, tc.tasks, got, tc.want)
			}
		})
	}
}
