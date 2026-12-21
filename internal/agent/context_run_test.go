package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/provider"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/workspace"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/schema"
)

// 同一个 ADK Run 逐步产生大结果。检查传给模型的实际消息，而非中间件是否调用。
type contextScript struct {
	t                                    *testing.T
	rounds, calls, summaries, executions int
	summaryErr                           error
}

func (m *contextScript) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func (m *contextScript) Generate(_ context.Context, in []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.summaries++
	if m.summaryErr != nil {
		return nil, m.summaryErr
	}
	for _, msg := range in {
		if strings.Contains(msg.Content, "current-instruction") || strings.Contains(msg.Content, "protected-system") {
			m.t.Error("摘要包含了当前指令或系统消息")
		}
	}
	return &schema.Message{Role: schema.Assistant, Content: "old-summary", ResponseMeta: &schema.ResponseMeta{Usage: &schema.TokenUsage{PromptTokens: 321, CompletionTokens: 5}}}, nil
}

func (m *contextScript) Stream(_ context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	var body strings.Builder
	for i, msg := range in {
		body.WriteString(msg.Content)
		if msg.Role == schema.Tool && (i == 0 || len(in[i-1].ToolCalls) != 1 || in[i-1].ToolCalls[0].ID != msg.ToolCallID) {
			m.t.Error("工具结果已失去配对")
		}
	}
	if !strings.Contains(body.String(), "current-instruction") || !strings.Contains(body.String(), "protected-system") {
		m.t.Errorf("未保留原始指令")
	}
	if m.calls > 0 && !strings.Contains(body.String(), fmt.Sprintf("result-%d:", m.calls)) {
		m.t.Errorf("最新工具结果丢失")
	}
	m.calls++
	reply := schema.AssistantMessage("completed", nil)
	if m.calls <= m.rounds {
		reply = schema.AssistantMessage("", []schema.ToolCall{{ID: fmt.Sprintf("call-%d", m.calls), Type: "function", Function: schema.FunctionCall{Name: "file_read", Arguments: "{}"}}})
	}
	reply.ResponseMeta = &schema.ResponseMeta{Usage: &schema.TokenUsage{PromptTokens: 50, CompletionTokens: 5}}
	return schema.StreamReaderFromArray([]*schema.Message{reply}), nil
}

func runContextScript(t *testing.T, m *contextScript, history int, resultSize int, enabled bool, configure ...func(*eventbus.Bus)) (RunResult, *goalTokenBudget) {
	t.Helper()
	bus, db := newTestEnv(t)
	for _, apply := range configure {
		apply(bus)
	}
	ctx := t.Context()
	repo := storage.NewProviderRepo(db)
	metadata, _ := json.Marshal([]provider.ModelMeta{{ID: "local", ContextWindow: 4096}})
	if err := repo.Create(ctx, &storage.Provider{ID: "p", BaseURL: "http://localhost:11434/v1", Name: "test", Enabled: true, ModelsJSON: string(metadata)}); err != nil {
		t.Fatal(err)
	}
	registry, err := provider.NewRegistry(repo)
	if err != nil {
		t.Fatal(err)
	}
	convs := storage.NewConversationRepo(db)
	messages := storage.NewMessageRepo(db)
	conv := &storage.Conversation{Title: "压缩测试", SystemPrompt: "protected-system", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: t.TempDir()}
	if err := convs.Create(ctx, conv); err != nil {
		t.Fatal(err)
	}
	for range history {
		addTextMessage(t, messages, conv.ID, storage.RoleUser, strings.Repeat("早", 350))
		addTextMessage(t, messages, conv.ID, storage.RoleAssistant, strings.Repeat("答", 350))
	}
	settings := storage.NewSettingsRepo(db)
	if err := settings.Set(ctx, settingContextSummarizeModel, "unauthorized::other"); err != nil {
		t.Fatal(err)
	}
	if !enabled {
		if err := settings.Set(ctx, settingContextCompressEnabled, "0"); err != nil {
			t.Fatal(err)
		}
	}
	reg := tools.NewRegistry()
	read, err := utils.InferTool("file_read", "read", func(context.Context, struct{}) (string, error) {
		m.executions++
		return fmt.Sprintf("result-%d:", m.executions) + strings.Repeat("文", resultSize), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(tools.Entry{Name: "file_read", Tool: read, Risk: tools.RiskLow, Effect: tools.EffectNone}); err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(EngineDeps{Bus: bus, Registry: registry, ConvRepo: convs, MsgRepo: messages, RunRepo: storage.NewRunRepo(db, testTaskPolicy()), ToolReg: reg, Approval: tools.NewApprovalManager(bus), Settings: settings, Resolver: workspace.NewResolver(convs, t.TempDir()), ModelFactory: func(p, id string) (model.ToolCallingChatModel, error) {
		if p != "p" || id != "local" {
			t.Errorf("固定模型被切换为 %s::%s", p, id)
		}
		return m, nil
	}})
	preset := &Preset{ID: "test", SystemPrompt: "protected-system", Tools: []string{"file_read"}, PermissionMode: tools.PermBalanced}
	budget := &goalTokenBudget{limit: 200000}
	_, _, done, err := engine.RunWithPresetAndOptions(ctx, conv.ID, "current-instruction", "p::local", preset, RunOptions{PinModel: true, Source: storage.RunSourceGoal, tokenBudget: budget, maxIterations: 40})
	if err != nil {
		t.Fatal(err)
	}
	return <-done, budget
}

func TestGoalContextAfterThirtyTools(t *testing.T) {
	m := &contextScript{t: t, rounds: 30}
	result, _ := runContextScript(t, m, 0, 900, true)
	if result.Status != storage.StatusDone || m.executions != 30 || m.calls != 31 {
		t.Fatalf("calls=%d executions=%d err=%v", m.calls, m.executions, result.Err)
	}
}

func TestGoalContextCompressionStatusOnlyForHistorySummary(t *testing.T) {
	cases := []struct {
		name                    string
		history, rounds, result int
		enabled                 bool
		wantStatuses            int
	}{
		{name: "history summary", history: 7, enabled: true, wantStatuses: 1},
		{name: "tool result reduction", rounds: 1, result: 10000, enabled: true},
		{name: "below threshold", enabled: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			eventCh := make(chan events.StreamEvent, 128)
			m := &contextScript{t: t, rounds: tc.rounds}
			result, _ := runContextScript(t, m, tc.history, tc.result, tc.enabled, func(bus *eventbus.Bus) {
				ch, unsubscribe := bus.Subscribe("chat:event")
				t.Cleanup(unsubscribe)
				go func() {
					for payload := range ch {
						if ev, ok := payload.(events.StreamEvent); ok {
							eventCh <- ev
						}
					}
				}()
			})
			if result.Status != storage.StatusDone {
				t.Fatalf("run failed: %+v", result)
			}
			var statuses []events.StreamEvent
			var terminal events.StreamEvent
			deadline := time.After(5 * time.Second)
		collect:
			for {
				select {
				case ev := <-eventCh:
					if ev.Type == events.EventContextCompressionStatus {
						statuses = append(statuses, ev)
					}
					if ev.Type == events.EventDone {
						terminal = ev
						break collect
					}
				case <-deadline:
					t.Fatal("run did not emit its terminal event")
				}
			}
			if len(statuses) != tc.wantStatuses {
				t.Fatalf("compression statuses=%d, want %d", len(statuses), tc.wantStatuses)
			}
			if len(statuses) == 0 {
				return
			}
			status := statuses[0]
			payload, ok := status.Payload.(events.ContextCompressionStatusPayload)
			if !ok || payload.Status != "running" {
				t.Fatalf("unexpected compression payload: %#v", status.Payload)
			}
			if status.ConversationID == "" || status.MessageID == "" || status.RunID == "" ||
				status.ConversationID != terminal.ConversationID || status.MessageID != terminal.MessageID || status.RunID != terminal.RunID {
				t.Fatalf("compression status lost its run identity: %+v", status)
			}
			if status.Seq <= 0 || status.Seq >= terminal.Seq || !status.OmitDiagnostics {
				t.Fatalf("compression status must be ordered and excluded from diagnostics: %+v", status)
			}
		})
	}
}

func TestGoalContextSummaryTimeoutIsNotWorkTimeout(t *testing.T) {
	m := &contextScript{t: t, summaryErr: context.DeadlineExceeded}
	result, _ := runContextScript(t, m, 7, 0, true)
	if result.FailureCode != "context_compression_failed" || m.summaries != 1 || m.calls != 0 {
		t.Fatalf("摘要超时不应变成本轮超时或预算耗尽: %s", result.FailureCode)
	}
}

func TestTaskBudgetRespectsModelOutputLimit(t *testing.T) {
	m := &goalBudgetModel{budget: &goalTokenBudget{limit: 2_000_000}, limits: modelLimits{window: 128_000, output: 8192}}
	_, options, err := m.requestOptions([]*schema.Message{schema.UserMessage("继续")}, nil)
	limit := model.GetCommonOptions(nil, options...).MaxTokens
	if err != nil || limit == nil || *limit != 8192 {
		t.Fatalf("output limit = %v, err = %v", limit, err)
	}
}

func TestGoalContextIncludesBoundToolSchemas(t *testing.T) {
	base := &contextScript{t: t}
	m := &goalBudgetModel{ToolCallingChatModel: base, budget: &goalTokenBudget{limit: 3000}, limits: modelLimits{window: 300}}
	bound, err := m.WithTools([]*schema.ToolInfo{{Name: "file_read", Desc: strings.Repeat("工具", 300)}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bound.Generate(t.Context(), []*schema.Message{schema.UserMessage("读取")}); err != errContextWindow || base.summaries != 0 {
		t.Fatal(err)
	}
}

func TestGoalContextSummaryIsNotRetriedAfterEveryTool(t *testing.T) {
	m := &contextScript{t: t, rounds: 7, summaryErr: fmt.Errorf("unavailable")}
	result, _ := runContextScript(t, m, 5, 20, true)
	if m.summaries != 1 || result.Status != storage.StatusDone || m.executions != m.rounds {
		t.Fatalf("summaries=%d calls=%d executions=%d err=%v", m.summaries, m.calls, m.executions, result.Err)
	}
}

func TestGoalContextTrimsOnlyResultsAndKeepsParallelCalls(t *testing.T) {
	system := schema.SystemMessage("must stay")
	latest := schema.UserMessage("current")
	prev := schema.AssistantMessage("", []schema.ToolCall{{ID: "a"}, {ID: "b"}})
	responses := []*schema.Message{{Role: schema.Tool, ToolCallID: "a", Content: strings.Repeat("文", 6000)}, {Role: schema.Tool, ToolCallID: "b", Content: "small-result"}}
	original := []*schema.Message{system, latest, prev, responses[0], responses[1]}
	compact := fitToolResults(t.Context(), original, 1000)
	if compact[0] != system || compact[1] != latest || compact[2] != prev || compact[3].ToolCallID != "a" || compact[4].Content != "small-result" || len(original[3].Content) != 18000 || estimateTokens(compact) > 1000 {
		t.Fatalf("损坏工具批次或覆盖了原始结果")
	}
}

func TestGoalSummaryRetainsCurrentInstructionAndTaskFacts(t *testing.T) {
	prefix := []*schema.Message{schema.SystemMessage("system"), schema.UserMessage("早期"), schema.AssistantMessage(strings.Repeat("文", 5000), nil)}
	msgs := append(prefix, schema.UserMessage("事实和已完成工作"), schema.UserMessage("current-instruction"))
	start, end := historyRange(msgs, 4, 1000)
	if start != 1 || end != 3 {
		t.Fatalf("不可将本轮事实交给摘要模型: %d..%d", start, end)
	}
}

func TestGoalContextPinnedSummary(t *testing.T) {
	m := &contextScript{t: t}
	result, budget := runContextScript(t, m, 7, 0, true)
	input, output := budget.totals()
	if result.Status != storage.StatusDone || m.summaries != 1 || input != 371 || output != 10 {
		t.Fatalf("summaries=%d budget=%d/%d err=%v", m.summaries, input, output, result.Err)
	}
}

func TestGoalContextOneLargeResult(t *testing.T) {
	m := &contextScript{t: t, rounds: 1}
	result, _ := runContextScript(t, m, 0, 10000, true)
	if result.Status != storage.StatusDone || m.executions != 1 {
		t.Fatalf("executions=%d err=%v", m.executions, result.Err)
	}
}

func TestGoalContextDisabledIsNotNetwork(t *testing.T) {
	m := &contextScript{t: t}
	result, _ := runContextScript(t, m, 7, 0, false)
	if result.FailureCode != "context_window_exceeded" || m.calls != 0 || m.summaries != 0 {
		t.Fatalf("code=%s calls=%d err=%v", result.FailureCode, m.calls, result.Err)
	}
}

func TestGoalContextSummaryFailureDoesNotRepeatWork(t *testing.T) {
	m := &contextScript{t: t, summaryErr: fmt.Errorf("summary unavailable")}
	result, _ := runContextScript(t, m, 7, 0, true)
	if result.FailureCode != "context_compression_failed" || m.summaries != 1 || m.calls != 0 {
		t.Fatalf("summary failure: %s %d %d", result.FailureCode, m.summaries, m.calls)
	}
}

func TestGoalContextInputLimitAndBudgetAreIndependent(t *testing.T) {
	m := &contextScript{t: t}
	guarded := goalBudgetModel{ToolCallingChatModel: m, budget: &goalTokenBudget{limit: 5000}, limits: modelLimits{window: 4096, input: 20}}
	for _, stream := range []bool{false, true} {
		messages := []*schema.Message{schema.UserMessage(strings.Repeat("文", 30))}
		var err error
		if stream {
			_, err = guarded.Stream(t.Context(), messages)
		} else {
			_, err = guarded.Generate(t.Context(), messages)
		}
		if err != errContextWindow || m.calls+m.summaries != 0 {
			t.Fatal(stream, err)
		}
	}
}

func TestGoalContextFailurePausesAtReview(t *testing.T) {
	g, goals, _, c := setupGoalEngine(t, func(context.Context, string, string, string) (bool, string, error) {
		return false, "", errContextWindow
	}, "交付")
	goal, err := g.StartWithOptions(t.Context(), c.ID, "目标", "通过", DefaultGoalBudget(), GoalOptions{RequestID: "review-context"})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(4 * time.Second)
	for g.HasActiveRun(goal.ID) && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	got, err := goals.Get(t.Context(), goal.ID)
	if err != nil || got.Status != storage.GoalPaused || got.StopReason != "context_window_exceeded" || progressInt(g.loadProgress(got), "turn") != 1 {
		t.Fatalf("验收超窗后不能再次执行: %+v %v", got, err)
	}
}
