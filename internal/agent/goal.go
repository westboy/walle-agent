package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"walle-agent/internal/events"
	"walle-agent/internal/provider"
	"walle-agent/internal/storage"

	"github.com/cloudwego/eino/schema"
)

// JudgeFunc 完成校验函数：输入目标/完成标准/最近一轮输出，
// 返回是否达成与一句话理由。可注入假实现用于测试。
type JudgeFunc func(ctx context.Context, objective, criterion, lastOutput string) (bool, string, error)

// GoalBudget 目标执行的三重预算（任一超限即停止，防止空转烧钱）。
type GoalBudget struct {
	MaxTurns      int   `json:"maxTurns"`      // 最大轮次，默认 10
	MaxTokens     int   `json:"maxTokens"`     // 最大 token，默认 200000
	MaxDurationMs int64 `json:"maxDurationMs"` // 最大时长 ms，默认 30 分钟
}

// DefaultGoalBudget 返回默认预算。
func DefaultGoalBudget() GoalBudget {
	return GoalBudget{MaxTurns: 10, MaxTokens: 200000, MaxDurationMs: 30 * 60 * 1000}
}

// errGoalInPlanMode 目标模式与只读计划预设互斥。
var errGoalInPlanMode = errors.New("计划模式为只读，不能启动目标；请先切换到标准或自动模式")

// GoalProgress 是 goal_progress 事件的负载。
type GoalProgress struct {
	GoalID       string `json:"goalId"`
	Turn         int    `json:"turn"`
	Status       string `json:"status"`
	Detail       string `json:"detail"`
	InputTokens  int    `json:"inputTokens"`
	OutputTokens int    `json:"outputTokens"`
}

// GoalEngine 目标驱动执行引擎（M3）。
// 循环复用 Engine.Run 逐轮推进；自身只负责校验、预算与状态机。
type GoalEngine struct {
	engine   *Engine
	goalRepo *storage.GoalRepo
	msgRepo  *storage.MessageRepo
	judge    JudgeFunc

	mu      sync.Mutex
	running map[string]string // goalID → 当前 runID（取消用）
}

// NewGoalEngine 创建目标引擎。judge 为空时用模型默认实现。
func NewGoalEngine(engine *Engine, goalRepo *storage.GoalRepo, msgRepo *storage.MessageRepo, judge JudgeFunc) *GoalEngine {
	if judge == nil {
		judge = ModelJudge(engine.registry)
	}
	return &GoalEngine{
		engine:   engine,
		goalRepo: goalRepo,
		msgRepo:  msgRepo,
		judge:    judge,
		running:  make(map[string]string),
	}
}

// Start 创建目标并启动循环（异步）。
func (g *GoalEngine) Start(ctx context.Context, conversationID, objective, criterion string, budget GoalBudget) (*storage.Goal, error) {
	if strings.TrimSpace(objective) == "" {
		return nil, fmt.Errorf("目标不能为空")
	}
	conv, err := g.engine.convRepo.Get(ctx, conversationID)
	if err != nil {
		return nil, fmt.Errorf("会话不存在: %w", err)
	}
	if g.engine.Preset(conv.PresetID).ID == "plan" {
		return nil, errGoalInPlanMode
	}
	if budget.MaxTurns <= 0 {
		budget = DefaultGoalBudget()
	}
	budgetJSON, _ := json.Marshal(budget)

	goal := &storage.Goal{
		ConversationID: conversationID,
		Objective:      objective,
		Criterion:      criterion,
		BudgetJSON:     string(budgetJSON),
		Status:         storage.GoalActive,
		ProgressJSON:   `{"turn":0,"inputTokens":0,"outputTokens":0,"noProgress":0}`,
	}
	if err := g.goalRepo.Create(ctx, goal); err != nil {
		return nil, err
	}

	go g.loop(goal)
	return goal, nil
}

// Pause 暂停目标（下一轮开始前生效）。
func (g *GoalEngine) Pause(ctx context.Context, goalID string) error {
	return g.goalRepo.UpdateStatus(ctx, goalID, storage.GoalPaused)
}

// Resume 恢复已暂停/blocked 的目标。
func (g *GoalEngine) Resume(ctx context.Context, goalID string) error {
	goal, err := g.goalRepo.Get(ctx, goalID)
	if err != nil {
		return err
	}
	if goal.Status != storage.GoalPaused && goal.Status != storage.GoalBlocked {
		return fmt.Errorf("goal %s 状态为 %s，无法恢复", goalID, goal.Status)
	}
	if err := g.goalRepo.UpdateStatus(ctx, goalID, storage.GoalActive); err != nil {
		return err
	}
	// 重置无进展计数，给用户介入后的新一轮机会
	progress := g.loadProgress(goal)
	progress["noProgress"] = 0
	g.saveProgress(goal.ID, progress)
	go g.loop(goal)
	return nil
}

// Cancel 取消目标：终止当前 Run 并标记状态。
func (g *GoalEngine) Cancel(ctx context.Context, goalID string) error {
	g.mu.Lock()
	runID := g.running[goalID]
	g.mu.Unlock()
	if runID != "" {
		g.engine.Cancel(runID)
	}
	return g.goalRepo.UpdateStatus(ctx, goalID, storage.GoalCancelled)
}

// loop 是目标主循环：逐轮推进 → judge 校验 → 预算/无进展检查。
func (g *GoalEngine) loop(goal *storage.Goal) {
	ctx := context.Background()
	budget := parseBudget(goal.BudgetJSON)
	progress := g.loadProgress(goal)
	start := time.Now()
	lastFingerprint := ""

	for {
		// 1. 状态检查（暂停/取消在轮间生效）
		current, err := g.goalRepo.Get(ctx, goal.ID)
		if err != nil {
			return
		}
		if current.Status != storage.GoalActive {
			return // paused / cancelled / blocked：退出循环
		}
		goal = current

		// 2. 预算检查
		turn := progressInt(progress, "turn")
		if turn >= budget.MaxTurns {
			g.finish(goal, storage.GoalFailed, "轮次预算耗尽", progress)
			return
		}
		if progressInt(progress, "inputTokens")+progressInt(progress, "outputTokens") >= budget.MaxTokens {
			g.finish(goal, storage.GoalFailed, "token 预算耗尽", progress)
			return
		}
		if time.Since(start).Milliseconds() >= budget.MaxDurationMs {
			g.finish(goal, storage.GoalFailed, "时长预算耗尽", progress)
			return
		}

		// 3. 构造本轮输入并执行
		input := g.buildTurnInput(goal, progress, lastFingerprint)
		conv, err := g.engine.convRepo.Get(ctx, goal.ConversationID)
		if err != nil {
			g.finish(goal, storage.GoalFailed, "会话不存在", progress)
			return
		}
		if g.engine.Preset(conv.PresetID).ID == "plan" {
			g.finish(goal, storage.GoalBlocked, "计划模式为只读，目标已暂停；请切换到标准或自动模式后继续", progress)
			return
		}
		_, assistantMsg, done, err := g.engine.Run(ctx, goal.ConversationID, input, conv.ModelID, "")
		if err != nil {
			g.finish(goal, storage.GoalFailed, err.Error(), progress)
			return
		}

		g.mu.Lock()
		g.running[goal.ID] = assistantMsg.RunID
		g.mu.Unlock()

		result := <-done

		g.mu.Lock()
		delete(g.running, goal.ID)
		g.mu.Unlock()

		// 4. 累计用量
		progress["turn"] = turn + 1
		progress["inputTokens"] = progressInt(progress, "inputTokens") + result.InputTokens
		progress["outputTokens"] = progressInt(progress, "outputTokens") + result.OutputTokens
		g.emitProgress(goal, progress, "running", fmt.Sprintf("第 %d 轮完成", turn+1))

		if result.Status == storage.StatusCancelled {
			g.finish(goal, storage.GoalCancelled, "已被用户取消", progress)
			return
		}
		if result.Status == storage.StatusError {
			g.finish(goal, storage.GoalFailed, result.Err.Error(), progress)
			return
		}

		// 5. judge 校验
		lastOutput := g.lastAssistantText(ctx, goal.ConversationID)
		achieved, reason, err := g.judge(ctx, goal.Objective, goal.Criterion, lastOutput)
		if err != nil {
			// 校验失败不终止目标，记录后继续下一轮
			progress["lastJudgeError"] = err.Error()
		}
		if achieved {
			g.finish(goal, storage.GoalCompleted, reason, progress)
			return
		}

		// 6. 无进展检测（输出指纹连续相同）
		fingerprint := fingerprint(lastOutput)
		if fingerprint != "" && fingerprint == lastFingerprint {
			progress["noProgress"] = progressInt(progress, "noProgress") + 1
		} else {
			progress["noProgress"] = 0
		}
		lastFingerprint = fingerprint
		if progressInt(progress, "noProgress") >= 3 {
			g.finish(goal, storage.GoalBlocked, "连续多轮无实质进展，已暂停等待介入", progress)
			return
		}
		g.saveProgress(goal.ID, progress)
	}
}

// buildTurnInput 构造本轮输入：首轮给目标；后续给目标 + 状态 + 上轮差距。
func (g *GoalEngine) buildTurnInput(goal *storage.Goal, progress map[string]any, lastFingerprint string) string {
	if progressInt(progress, "turn") == 0 {
		if goal.Criterion != "" {
			return fmt.Sprintf("【目标】%s\n【完成标准】%s\n\n请开始执行。", goal.Objective, goal.Criterion)
		}
		return fmt.Sprintf("【目标】%s\n\n请开始执行。", goal.Objective)
	}
	return fmt.Sprintf("【目标】%s\n【完成标准】%s\n【当前进度】已完成 %d 轮，尚未达成目标。\n\n请基于已有工作继续推进：说明差距，给出下一步行动并执行。",
		goal.Objective, criterionOr(goal.Criterion), progressInt(progress, "turn"))
}

func (g *GoalEngine) lastAssistantText(ctx context.Context, conversationID string) string {
	history, err := g.msgRepo.ListByConversation(ctx, conversationID)
	if err != nil {
		return ""
	}
	for i := len(history) - 1; i >= 0; i-- {
		m := history[i]
		if m.Message.Role != storage.RoleAssistant {
			continue
		}
		var sb strings.Builder
		for _, p := range m.Parts {
			if p.Type == storage.PartText {
				sb.WriteString(p.Content)
			}
		}
		if sb.Len() > 0 {
			return sb.String()
		}
	}
	return ""
}

// finish 终态落库 + 通知事件。detail 持久化到 progress_json 供前端展示。
// finish 终态落库 + 通知事件。progress 传循环内的实时进度（含最后一轮），
// detail 持久化到 progress_json 供前端展示。
func (g *GoalEngine) finish(goal *storage.Goal, status, detail string, progress map[string]any) {
	ctx := context.Background()
	if progress == nil {
		progress = g.loadProgress(goal)
	}
	progress["detail"] = detail
	g.saveProgress(goal.ID, progress)
	g.goalRepo.UpdateStatus(ctx, goal.ID, status)
	g.emitProgress(goal, progress, status, detail)
}

func (g *GoalEngine) emitProgress(goal *storage.Goal, progress map[string]any, status, detail string) {
	g.engine.bus.Publish("chat:event", events.StreamEvent{
		ConversationID: goal.ConversationID,
		MessageID:      "",
		RunID:          "",
		Type:           events.EventGoalProgress,
		Seq:            0,
		Payload: GoalProgress{
			GoalID:       goal.ID,
			Turn:         progressInt(progress, "turn"),
			Status:       status,
			Detail:       detail,
			InputTokens:  progressInt(progress, "inputTokens"),
			OutputTokens: progressInt(progress, "outputTokens"),
		},
		Timestamp: time.Now().UnixMilli(),
	})
}

func (g *GoalEngine) loadProgress(goal *storage.Goal) map[string]any {
	var m map[string]any
	json.Unmarshal([]byte(goal.ProgressJSON), &m)
	if m == nil {
		m = map[string]any{}
	}
	return m
}

func (g *GoalEngine) saveProgress(goalID string, progress map[string]any) {
	b, _ := json.Marshal(progress)
	g.goalRepo.UpdateProgress(context.Background(), goalID, string(b))
}

// ModelJudge 基于模型的默认完成校验实现。
// 使用注册表中第一个可用模型（与主会话模型解耦；更优做法是允许指定
// 更便宜的 judge 模型，留待 M5 用量体系细化）。
func ModelJudge(reg *provider.Registry) JudgeFunc {
	return func(ctx context.Context, objective, criterion, lastOutput string) (bool, string, error) {
		// 空输出直接判未达成：防止模型在无依据时幻觉 YES（真机测试发现的缺陷）
		if strings.TrimSpace(lastOutput) == "" {
			return false, "NO 尚无 Agent 输出", nil
		}
		cm, err := reg.FirstChatModel(ctx)
		if err != nil {
			return false, "", err
		}
		prompt := fmt.Sprintf(`目标：%s
完成标准：%s
最近一轮 Agent 输出：
%s

请判断目标是否已达成。只回答一行：YES 或 NO，然后一句话理由。`,
			objective, criterionOr(criterion), truncateStr(lastOutput, 4000))
		resp, err := cm.Generate(ctx, []*schema.Message{schema.UserMessage(prompt)})
		if err != nil {
			return false, "", err
		}
		answer := strings.TrimSpace(resp.Content)
		achieved := strings.HasPrefix(strings.ToUpper(answer), "YES")
		return achieved, answer, nil
	}
}

// parseBudget 解析预算 JSON；无效时回退默认值。
func parseBudget(s string) GoalBudget {
	var b GoalBudget
	if err := json.Unmarshal([]byte(s), &b); err != nil || b.MaxTurns <= 0 {
		return DefaultGoalBudget()
	}
	return b
}

func progressInt(m map[string]any, key string) int {
	switch v := m[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	default:
		return 0
	}
}

func criterionOr(s string) string {
	if strings.TrimSpace(s) == "" {
		return "（未指定，按目标合理推断）"
	}
	return s
}

// fingerprint 输出指纹：归一化后取前 200 字符，用于无进展检测。
func fingerprint(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	for _, r := range s {
		switch r {
		case ' ', '\t', '\n', '\r', '.', ',', '，', '。', '!', '！', '?', '？':
			continue
		}
		b.WriteRune(r)
	}
	runes := []rune(b.String())
	if len(runes) > 200 {
		runes = runes[:200]
	}
	return string(runes)
}

func truncateStr(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n]) + "…"
}
