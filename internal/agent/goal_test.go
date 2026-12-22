package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// goalScriptModel 共享脚本模型：按 prompt 区分主循环与 judge 调用。
// constant 非空时主循环输出恒定内容（无进展测试用）。
type goalScriptModel struct {
	mu       sync.Mutex
	turn     int
	constant string
}

func (m *goalScriptModel) Generate(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	isJudge := false
	for _, msg := range in {
		if strings.Contains(msg.Content, "请判断目标是否已达成") {
			isJudge = true
			break
		}
	}
	m.mu.Lock()
	m.turn++
	turn := m.turn
	m.mu.Unlock()

	if isJudge {
		if turn >= 4 {
			return &schema.Message{Role: schema.Assistant, Content: "YES 目标已达成"}, nil
		}
		return &schema.Message{Role: schema.Assistant, Content: "NO 尚未完成，还需推进"}, nil
	}
	if m.constant != "" {
		return &schema.Message{Role: schema.Assistant, Content: m.constant}, nil
	}
	if turn <= 2 {
		return &schema.Message{Role: schema.Assistant, Content: "第一轮工作结果"}, nil
	}
	return &schema.Message{Role: schema.Assistant, Content: "第二轮工作结果，任务完成"}, nil
}

func (m *goalScriptModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{msg}), nil
}

func (m *goalScriptModel) WithTools(tls []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

// setupGoalEngine 搭建带 GoalEngine 的测试环境；judge 为空时用共享模型默认判定。
func setupGoalEngine(t *testing.T, judge JudgeFunc, constantOutput string) (*GoalEngine, *storage.GoalRepo, *eventbus.Bus, *storage.Conversation) {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	bus := eventbus.New(256)
	convRepo := storage.NewConversationRepo(db)
	msgRepo := storage.NewMessageRepo(db)

	shared := &goalScriptModel{constant: constantOutput}
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: convRepo, MsgRepo: msgRepo,
		ToolReg:  tools.NewRegistry(),
		Approval: tools.NewApprovalManager(bus),
		ModelFactory: func(providerID, modelID string) (model.ToolCallingChatModel, error) {
			return shared, nil
		},
	})
	if judge == nil {
		judge = func(ctx context.Context, objective, criterion, lastOutput string) (bool, string, error) {
			resp, err := shared.Generate(ctx, []*schema.Message{schema.UserMessage("请判断目标是否已达成")})
			if err != nil {
				return false, "", err
			}
			return strings.HasPrefix(resp.Content, "YES"), resp.Content, nil
		}
	}
	goalRepo := storage.NewGoalRepo(db)
	goalEngine := NewGoalEngine(engine, goalRepo, judge)

	conv := &storage.Conversation{Title: "t", ModelID: MakeModelRef("p", "m")}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	return goalEngine, goalRepo, bus, conv
}

// TestGoalLoopCompletes 验证模型的达成建议需要用户确认。
func TestGoalLoopCompletes(t *testing.T) {
	goalEngine, goalRepo, bus, conv := setupGoalEngine(t, nil, "")

	ch, unsub := bus.Subscribe("chat:event")
	defer unsub()

	if _, err := goalEngine.StartWithOptions(context.Background(), conv.ID, "完成测试任务", "", DefaultGoalBudget(), GoalOptions{ApprovalMode: "unknown"}); err == nil {
		t.Fatal("invalid Goal approval mode was accepted")
	}
	goal, err := goalEngine.StartWithOptions(context.Background(), conv.ID, "完成测试任务", "输出包含任务完成", DefaultGoalBudget(), GoalOptions{ApprovalMode: tools.PermAuto})
	if err != nil {
		t.Fatal(err)
	}

	deadline := time.After(10 * time.Second)
	for {
		select {
		case v := <-ch:
			ev := v.(events.StreamEvent)
			if ev.Type == events.EventGoalProgress {
				p := ev.Payload.(GoalProgress)
				if p.Status == storage.GoalAwaitingReview {
					goto done
				}
				if p.Status == storage.GoalFailed || p.Status == storage.GoalBlocked {
					t.Fatalf("goal ended unexpectedly: %s %s", p.Status, p.Detail)
				}
			}
		case <-deadline:
			t.Fatal("goal did not complete in time")
		}
	}
done:
	if _, err := goalEngine.Start(context.Background(), conv.ID, "再创建一个目标", "目标达成", DefaultGoalBudget()); err == nil {
		t.Fatal("a Goal awaiting review must retain its conversation")
	}
	if err := goalEngine.Confirm(context.Background(), goal.ID); err != nil {
		t.Fatal(err)
	}
	final, err := goalRepo.Get(context.Background(), goal.ID)
	if err != nil {
		t.Fatal(err)
	}
	if final.Status != storage.GoalCompleted {
		t.Fatalf("status = %s", final.Status)
	}
	var execution goalExecution
	if err := json.Unmarshal([]byte(final.ExecutionJSON), &execution); err != nil {
		t.Fatal(err)
	}
	if execution.Preset == nil || execution.Preset.ID != "standard" || execution.Preset.PermissionMode != tools.PermAuto {
		t.Fatalf("stored Goal preset = %+v, want standard with auto approval", execution.Preset)
	}
	if preset := goalEngine.engine.Preset("standard"); preset.PermissionMode != tools.PermBalanced {
		t.Fatalf("preset default changed to %q", preset.PermissionMode)
	}
}

// TestGoalBudgetExhausted 验证：maxTurns=1 且未达成 → failed（带原因）。
func TestGoalBudgetExhausted(t *testing.T) {
	judge := func(ctx context.Context, objective, criterion, lastOutput string) (bool, string, error) {
		return false, "永远完不成", nil
	}
	goalEngine, goalRepo, _, conv := setupGoalEngine(t, judge, "")

	budget := DefaultGoalBudget()
	budget.MaxTurns = 1
	goal, err := goalEngine.Start(context.Background(), conv.ID, "不可能的任务", "", budget)
	if err != nil {
		t.Fatal(err)
	}

	deadline := time.After(10 * time.Second)
	for {
		final, err := goalRepo.Get(context.Background(), goal.ID)
		if err != nil {
			t.Fatal(err)
		}
		if final.Status == storage.GoalFailed {
			if !strings.Contains(final.ProgressJSON, "轮次") {
				t.Fatalf("failure reason not persisted: %s", final.ProgressJSON)
			}
			return
		}
		select {
		case <-deadline:
			t.Fatalf("goal did not fail on budget, status=%s", final.Status)
		default:
			time.Sleep(50 * time.Millisecond)
		}
	}
}

// TestGoalNoProgressBlocked 验证：输出恒定 + judge 恒 NO → 无进展 blocked。
func TestGoalNoProgressBlocked(t *testing.T) {
	judge := func(ctx context.Context, objective, criterion, lastOutput string) (bool, string, error) {
		return false, "NO 没完成", nil
	}
	goalEngine, goalRepo, _, conv := setupGoalEngine(t, judge, "每次都一样的输出")

	goal, err := goalEngine.Start(context.Background(), conv.ID, "卡住的任务", "", GoalBudget{})
	if err != nil {
		t.Fatal(err)
	}

	deadline := time.After(15 * time.Second)
	for {
		final, _ := goalRepo.Get(context.Background(), goal.ID)
		if final.Status == storage.GoalBlocked {
			return
		}
		select {
		case <-deadline:
			t.Fatalf("goal did not block, status=%s", final.Status)
		default:
			time.Sleep(50 * time.Millisecond)
		}
	}
}

// TestGoalRejectsDisabledEntryPreset 验证：不允许目标入口的预设在创建 Goal 前失败且不落库。
func TestGoalRejectsDisabledEntryPreset(t *testing.T) {
	for _, presetID := range []string{"plan", "chat"} {
		t.Run(presetID, func(t *testing.T) {
			goalEngine, goalRepo, _, _ := setupGoalEngine(t, nil, "")
			conversation := &storage.Conversation{Title: presetID, ModelID: MakeModelRef("p", "m"), PresetID: presetID}
			if err := goalEngine.engine.convRepo.Create(context.Background(), conversation); err != nil {
				t.Fatal(err)
			}

			if _, err := goalEngine.Start(context.Background(), conversation.ID, "完成测试任务", "", DefaultGoalBudget()); !errors.Is(err, errGoalEntryDisabled) {
				t.Fatalf("Start error = %v, want errGoalEntryDisabled", err)
			}
			goals, err := goalRepo.ListByConversation(context.Background(), conversation.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(goals) != 0 {
				t.Fatalf("disabled preset created %d goals", len(goals))
			}
		})
	}
}

func TestGoalDeadlineCoversVerification(t *testing.T) {
	t.Run("legacy", func(t *testing.T) {
		checkGoalDeadline(t, GoalBudget{MaxDurationMs: 1000}, "")
	})
	t.Run("active duration only", func(t *testing.T) {
		checkGoalDeadline(t, GoalBudget{MaxActiveDurationMs: 1000}, "active-duration")
	})
}

func checkGoalDeadline(t *testing.T, budget GoalBudget, requestID string) {
	t.Helper()
	judgeDeadline := make(chan error, 1)
	judge := func(ctx context.Context, _, _, _ string) (bool, string, error) {
		<-ctx.Done()
		judgeDeadline <- ctx.Err()
		return false, "", ctx.Err()
	}
	goalEngine, goalRepo, bus, conv := setupGoalEngine(t, judge, "待验收")
	ch, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()
	goal, err := goalEngine.StartWithOptions(context.Background(), conv.ID, "执行测试任务", "有执行结果", budget,
		GoalOptions{PresetID: "auto", ModelRef: "p::chosen", RequestID: requestID})
	if err != nil {
		t.Fatal(err)
	}

	timeout := time.After(5 * time.Second)
	select {
	case err := <-judgeDeadline:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("judge context = %v", err)
		}
	case <-timeout:
		t.Fatal("judge did not receive the Goal deadline")
	}
	for {
		select {
		case v := <-ch:
			ev := v.(events.StreamEvent)
			progress, ok := ev.Payload.(GoalProgress)
			if !ok || progress.Status != storage.GoalFailed {
				continue
			}
			final, err := goalRepo.Get(context.Background(), goal.ID)
			if err != nil {
				t.Fatal(err)
			}
			var execution goalExecution
			if err := json.Unmarshal([]byte(final.ExecutionJSON), &execution); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(final.ProgressJSON, "时长预算耗尽") ||
				execution.ModelRef != "p::chosen" ||
				execution.Preset == nil || execution.Preset.ID != "auto" {
				t.Fatalf("goal deadline or execution snapshot missing: %+v", final)
			}
			return
		case <-timeout:
			t.Fatal("goal did not persist a deadline failure")
		}
	}
}

func TestGoalOptionalBudgetKeepsProgressAndUsage(t *testing.T) {
	if DefaultGoalBudget() != (GoalBudget{}) {
		t.Fatal("defaults must not impose any goal limit")
	}
	legacy := DecodeGoalBudget(`{"maxTurns":10,"maxTokens":200000,"maxActiveDurationMs":1800000}`)
	if legacy.MaxTurns != 10 || legacy.MaxTokens != 200000 || legacy.MaxActiveDurationMs != 1800000 {
		t.Fatalf("lost saved limits: %+v", legacy)
	}
	t.Run("unlimited", func(t *testing.T) {
		checkGoalTokenUsage(t, GoalBudget{}, 12, storage.GoalAwaitingReview)
	})
	t.Run("token limit only", func(t *testing.T) {
		checkGoalTokenUsage(t, GoalBudget{MaxTokens: 50_020}, 2, storage.GoalFailed)
	})
}

func checkGoalTokenUsage(t *testing.T, budget GoalBudget, wantTurns int, wantStatus string) {
	t.Helper()
	g, goals, _, conv := setupGoalEngine(t, func(ctx context.Context, _, _, output string) (bool, string, error) {
		if _, limited := ctx.Deadline(); limited {
			t.Error("unexpected goal deadline")
		}
		return output == "结果12", "", nil
	}, "")
	script := &autoTaskModel{script: func(_ context.Context, turn int) (*schema.Message, error) {
		if turn > 12 {
			return nil, errors.New("unexpected extra turn")
		}
		reply := schema.AssistantMessage(fmt.Sprintf("结果%d", turn), nil)
		reply.ResponseMeta = &schema.ResponseMeta{Usage: &schema.TokenUsage{PromptTokens: 25_000, CompletionTokens: 10}}
		return reply, nil
	}}
	g.engine.modelFactory = func(string, string) (model.ToolCallingChatModel, error) { return script, nil }
	goal, err := g.StartWithOptions(t.Context(), conv.ID, "持续生成结果", "交付十二项", budget, GoalOptions{RequestID: "optional-budget"})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(8 * time.Second)
	for g.HasActiveRun(goal.ID) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	final, err := goals.Get(t.Context(), goal.ID)
	if err != nil || final.Status != wantStatus {
		t.Fatalf("expected %s, got %+v, %v", wantStatus, final, err)
	}
	if budget.MaxTokens > 0 && !strings.Contains(final.ProgressJSON, "token 预算耗尽") {
		t.Fatalf("unexpected reason: %s", final.ProgressJSON)
	}
	p := g.loadProgress(final)
	if progressInt(p, "turn") != wantTurns || progressInt(p, "inputTokens") != 25_000*wantTurns || progressInt(p, "outputTokens") != 10*wantTurns {
		t.Fatalf("unexpected goal progress: %s", final.ProgressJSON)
	}
}

func TestGoalWithoutTokenLimitStillChecksWindowAndEstimatesUsage(t *testing.T) {
	b := &goalTokenBudget{input: 2_100_000}
	m := &goalBudgetModel{ToolCallingChatModel: &goalScriptModel{}, budget: b}
	msgs := []*schema.Message{schema.UserMessage("继续")}
	_, opts, err := m.requestOptions(msgs, nil)
	if err != nil || model.GetCommonOptions(nil, opts...).MaxTokens != nil {
		t.Fatalf("unexpected synthetic output limit: %v", err)
	}
	if _, err := m.Generate(t.Context(), msgs); err != nil {
		t.Fatal(err)
	}
	if input, output := b.totals(); input <= 2_100_000 || output <= 0 {
		t.Fatalf("missing estimated usage: %d/%d", input, output)
	}
	m.limits = modelLimits{window: 2048, output: 128}
	_, opts, err = m.requestOptions(msgs, []model.Option{model.WithMaxTokens(64)})
	if limit := model.GetCommonOptions(nil, opts...).MaxTokens; err != nil || limit == nil || *limit != 64 {
		t.Fatalf("lost explicit request cap: %v, %v", limit, err)
	}
	m.limits.window = 1
	if _, err := m.Generate(t.Context(), msgs); !errors.Is(err, errContextWindow) {
		t.Fatalf("window check skipped: %v", err)
	}
}

func TestUnlimitedGoalStopsAfterRepeatedJudgeErrors(t *testing.T) {
	judge := func(context.Context, string, string, string) (bool, string, error) {
		return false, "", errors.New("judge unavailable")
	}
	g, _, bus, conv := setupGoalEngine(t, judge, "")
	ch, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()
	goal, err := g.Start(t.Context(), conv.ID, "检查目标", "验收", GoalBudget{})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case value := <-ch:
			p, ok := value.(events.StreamEvent).Payload.(GoalProgress)
			if ok && p.Status == storage.GoalBlocked {
				if p.Turn != 3 {
					t.Fatalf("turns = %d", p.Turn)
				}
				return
			}
		case <-deadline:
			_ = g.Cancel(t.Context(), goal.ID)
			t.Fatal("judge errors did not stop the goal")
		}
	}
}

func TestGoalBudgetModelRejectsOversizedInput(t *testing.T) {
	base := &goalScriptModel{}
	m := &goalBudgetModel{ToolCallingChatModel: base, budget: &goalTokenBudget{limit: 3}}
	_, err := m.Stream(context.Background(), []*schema.Message{schema.UserMessage("无法放进剩余预算")})
	if !errors.Is(err, errGoalTokenBudget) || base.turn != 0 {
		t.Fatalf("unexpected model call: count=%d error=%v", base.turn, err)
	}
}

// TestFingerprint 无进展指纹：归一化后相同内容指纹一致。
func TestFingerprint(t *testing.T) {
	a := fingerprint("Hello, World! 你好。")
	b := fingerprint("hello world 你好")
	if a != b {
		t.Fatalf("fingerprints should match: %q vs %q", a, b)
	}
	if fingerprint("abc") == fingerprint("abd") {
		t.Fatal("different content should differ")
	}
}
