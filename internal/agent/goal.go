package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"walle-agent/internal/events"
	"walle-agent/internal/lifecycle"
	"walle-agent/internal/provider"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/schema"
)

// JudgeFunc 完成校验函数：输入目标/完成标准/最近一轮输出，
// 返回是否达成与一句话理由。可注入假实现用于测试。
type JudgeFunc func(ctx context.Context, objective, criterion, lastOutput string) (bool, string, error)

// GoalBudget 目标执行的三重预算（任一超限即停止，防止空转烧钱）。
type GoalBudget struct {
	MaxTurns            int   `json:"maxTurns"`                      // 最大轮次，默认 10
	MaxTokens           int   `json:"maxTokens"`                     // 最大 token，默认 200000
	MaxDurationMs       int64 `json:"maxDurationMs"`                 // v1 最大时长 ms，默认 30 分钟
	MaxActiveDurationMs int64 `json:"maxActiveDurationMs,omitempty"` // v2 活动时长 ms
}

// GoalOptions 固定目标各轮使用的模型、预设和审批档位，避免执行范围变化。
type GoalOptions struct {
	ModelRef          string
	PresetID          string
	ApprovalMode      tools.PermissionMode
	RequestID         string
	ExecutionSnapshot *GoalExecutionSnapshot
}

type goalExecution struct {
	ModelRef       string          `json:"modelRef"`
	Preset         *Preset         `json:"preset"`
	EndpointID     string          `json:"endpointId"`
	PresetID       string          `json:"presetId"`
	PermissionMode string          `json:"permissionMode"`
	WorkspacePath  string          `json:"workspacePath"`
	WorkspaceMode  string          `json:"workspaceMode"`
	ToolsJSON      json.RawMessage `json:"toolsJson"`
}

// DefaultGoalBudget 返回默认预算。
func DefaultGoalBudget() GoalBudget {
	return GoalBudget{MaxTurns: 10, MaxTokens: 200000, MaxDurationMs: 30 * 60 * 1000, MaxActiveDurationMs: 30 * 60 * 1000}
}

// errGoalInPlanMode 目标模式与只读计划预设互斥。
var errGoalInPlanMode = errors.New("计划模式为只读，不能启动目标；请先切换到标准或自动模式")

// GoalProgress 是 goal_progress 事件的负载。
type GoalProgress struct {
	GoalID           string `json:"goalId"`
	Turn             int    `json:"turn"`
	Status           string `json:"status"`
	Detail           string `json:"detail"`
	InputTokens      int    `json:"inputTokens"`
	OutputTokens     int    `json:"outputTokens"`
	Revision         int64  `json:"revision"`
	StopReason       string `json:"stopReason"`
	ActiveDurationMs int64  `json:"activeDurationMs"`
}

// GoalEngine 目标驱动执行引擎（M3）。
// 循环复用 Engine.Run 逐轮推进；自身只负责校验、预算与状态机。
type GoalEngine struct {
	engine    *Engine
	goalRepo  *storage.GoalRepo
	judge     JudgeFunc
	criteria  CriterionPlanner
	collector EvidenceCollector
	clock     GoalClock
	lifecycle *lifecycle.Manager

	mu      sync.Mutex
	running map[string]context.CancelFunc
}

// NewGoalEngine 创建目标引擎。judge 为空时用模型默认实现。
func NewGoalEngine(engine *Engine, goalRepo *storage.GoalRepo, judge JudgeFunc, managers ...*lifecycle.Manager) *GoalEngine {
	var manager *lifecycle.Manager
	if len(managers) > 0 {
		manager = managers[0]
	}
	return &GoalEngine{
		engine:    engine,
		goalRepo:  goalRepo,
		judge:     judge,
		clock:     systemGoalClock{},
		lifecycle: manager,
		running:   make(map[string]context.CancelFunc),
	}
}

// SetCriterionPlanner 注入自然语言目标标准规划器；为空时使用内置只读规划。
func (g *GoalEngine) SetCriterionPlanner(planner CriterionPlanner) {
	g.criteria = planner
}

// SetEvidenceCollector 注入目标业务证据采集器；为空时保留旧 Judge 兼容路径。
func (g *GoalEngine) SetEvidenceCollector(collector EvidenceCollector) {
	g.collector = collector
}

// SetGoalClock 注入目标活动时间来源。
func (g *GoalEngine) SetGoalClock(clock GoalClock) {
	if clock != nil {
		g.clock = clock
	}
}

// HasActiveRun 返回目标循环是否仍在运行。
func (g *GoalEngine) HasActiveRun(goalID string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	_, ok := g.running[goalID]
	return ok
}

// Start 创建目标并启动循环（异步）。
func (g *GoalEngine) Start(ctx context.Context, conversationID, objective, criterion string, budget GoalBudget) (*storage.Goal, error) {
	return g.StartWithOptions(ctx, conversationID, objective, criterion, budget, GoalOptions{})
}

// StartWithOptions 在创建时保存实际执行的模型和预设，恢复时延用同一份配置。
func (g *GoalEngine) StartWithOptions(ctx context.Context, conversationID, objective, criterion string, budget GoalBudget, options GoalOptions) (*storage.Goal, error) {
	if strings.TrimSpace(objective) == "" {
		return nil, fmt.Errorf("目标不能为空")
	}
	execution, err := g.resolveExecution(ctx, conversationID, options)
	if err != nil {
		return nil, err
	}
	budgetJSON, err := json.Marshal(normalizeGoalBudget(budget))
	if err != nil {
		return nil, err
	}
	executionJSON, err := json.Marshal(execution)
	if err != nil {
		return nil, err
	}

	if options.RequestID == "" {
		goal := &storage.Goal{
			ConversationID: conversationID,
			Objective:      objective,
			Criterion:      criterion,
			BudgetJSON:     string(budgetJSON),
			ExecutionJSON:  string(executionJSON),
			Status:         storage.GoalActive,
		}
		g.mu.Lock()
		defer g.mu.Unlock()
		if err := g.ensureNoUnfinishedGoal(ctx, conversationID); err != nil {
			return nil, err
		}
		if err := g.goalRepo.Create(ctx, goal); err != nil {
			return nil, err
		}
		g.startLoop(goal, execution)
		return goal, nil
	}

	if err := g.ensureNoUnfinishedGoal(ctx, conversationID); err != nil {
		return nil, err
	}
	planned, err := g.deriveCriteria(ctx, conversationID, objective, criterion, execution)
	if err != nil {
		return nil, err
	}
	criterionTexts := make([]string, 0, len(planned.Items))
	for _, item := range planned.Items {
		criterionTexts = append(criterionTexts, item.Text)
	}
	progress := make(map[string]any)
	if planned.Reason != "" {
		progress["detail"] = planned.Reason
	}
	progressJSON, err := json.Marshal(progress)
	if err != nil {
		return nil, err
	}
	goal := &storage.Goal{
		ConversationID:    conversationID,
		Objective:         objective,
		Criterion:         strings.Join(criterionTexts, "\n"),
		BudgetJSON:        string(budgetJSON),
		ExecutionJSON:     string(executionJSON),
		Status:            storage.GoalActive,
		ProgressJSON:      string(progressJSON),
		CriterionRevision: 1,
		RequestID:         options.RequestID,
	}
	switch planned.Decision {
	case CriterionDecisionStart:
	case CriterionDecisionConfirm:
		goal.Status = storage.GoalBlocked
		goal.StopReason = "confirmation_required"
	case CriterionDecisionClarify:
		goal.Status = storage.GoalBlocked
		goal.StopReason = "objective_required"
	default:
		return nil, fmt.Errorf("unknown criterion decision %q", planned.Decision)
	}
	if goal.Status == storage.GoalActive {
		now := g.clock.Now()
		goal.ActiveStartedAt = &now
		goal.ActiveHeartbeatAt = &now
	}
	set := storage.GoalCriterionSet{
		Revision: 1, Source: planned.Source, ConfirmedByUser: planned.Source == "user", Items: planned.Items,
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.ensureNoUnfinishedGoal(ctx, conversationID); err != nil {
		return nil, err
	}
	if err := g.goalRepo.CreateV2WithCriteria(ctx, goal, set); err != nil {
		return nil, err
	}
	if goal.Status == storage.GoalActive {
		g.startLoop(goal, execution)
	}
	return goal, nil
}

func (g *GoalEngine) deriveCriteria(ctx context.Context, conversationID, objective, criterion string, execution goalExecution) (CriterionPlan, error) {
	if strings.TrimSpace(criterion) != "" {
		return normalizeCriterionPlan(CriterionPlan{
			Decision: CriterionDecisionStart, Source: "user", Reason: "用户提供完成标准",
			Items: []storage.GoalCriterionItem{{ID: "criterion-1", Text: strings.TrimSpace(criterion), Required: true, Status: "pending"}},
		})
	}
	planner := g.criteria
	if planner == nil {
		planner = CriterionPlannerFunc(func(ctx context.Context, objective string) (CriterionPlan, error) {
			return g.planCriteria(ctx, conversationID, objective, execution)
		})
	}
	planned, err := planner.Plan(ctx, strings.TrimSpace(objective))
	if err != nil {
		return CriterionPlan{}, err
	}
	return normalizeCriterionPlan(planned)
}

func (g *GoalEngine) ensureNoUnfinishedGoal(ctx context.Context, conversationID string) error {
	currentGoals, err := g.goalRepo.ListByConversation(ctx, conversationID)
	if err != nil {
		return err
	}
	for _, current := range currentGoals {
		switch current.Status {
		case storage.GoalActive, storage.GoalPaused, storage.GoalBlocked, storage.GoalAwaitingReview:
			return errors.New("该对话已有未结束的目标，请先完成或终止它")
		}
	}
	return nil
}

func (g *GoalEngine) resolveExecution(ctx context.Context, conversationID string, options GoalOptions) (goalExecution, error) {
	conv, err := g.engine.convRepo.Get(ctx, conversationID)
	if err != nil {
		return goalExecution{}, fmt.Errorf("对话不存在: %w", err)
	}
	preset, err := g.engine.ResolvePreset(ctx, options.PresetID, conv.PresetID)
	if err != nil {
		return goalExecution{}, err
	}
	if preset.ID == "plan" {
		return goalExecution{}, errGoalInPlanMode
	}
	preset, err = presetWithApprovalMode(preset, options.ApprovalMode)
	if err != nil {
		return goalExecution{}, err
	}
	if options.ModelRef == "" {
		options.ModelRef = conv.ModelID
	}
	if _, _, err := ParseModelRef(options.ModelRef); err != nil {
		return goalExecution{}, err
	}
	snapshot := GoalExecutionSnapshot{ModelRef: options.ModelRef, PresetID: preset.ID, PermissionMode: string(preset.PermissionMode)}
	if options.ExecutionSnapshot != nil {
		snapshot = *options.ExecutionSnapshot
		snapshot.ModelRef = options.ModelRef
		snapshot.PresetID = preset.ID
		snapshot.PermissionMode = string(preset.PermissionMode)
	}
	return goalExecution{
		ModelRef: options.ModelRef, Preset: preset, EndpointID: snapshot.EndpointID, PresetID: snapshot.PresetID,
		PermissionMode: snapshot.PermissionMode, WorkspacePath: snapshot.WorkspacePath, WorkspaceMode: snapshot.WorkspaceMode, ToolsJSON: snapshot.ToolsJSON,
	}, nil
}

func (g *GoalEngine) startLoop(goal *storage.Goal, execution goalExecution) {
	budget := parseBudget(goal.BudgetJSON)
	var op *lifecycle.Operation
	if g.lifecycle != nil {
		var err error
		op, err = g.lifecycle.Begin(context.Background())
		if err != nil {
			g.finish(goal, storage.GoalPaused, "应用正在停机，目标已暂停", g.loadProgress(goal))
			return
		}
	} else {
		op = &lifecycle.Operation{Context: context.Background(), FinishContext: context.Background()}
	}
	var ctx context.Context
	var cancel context.CancelFunc
	if goal.SchemaVersion == 2 {
		activeBudget := budget.MaxActiveDurationMs
		if activeBudget <= 0 {
			activeBudget = DefaultGoalBudget().MaxActiveDurationMs
		}
		remaining := activeBudget - elapsedActive(goal, g.clock.Now()).Milliseconds()
		if remaining <= 0 {
			g.finish(goal, storage.GoalFailed, "活动时长预算耗尽", g.loadProgress(goal))
			return
		}
		ctx, cancel = context.WithDeadline(op.Context, g.clock.Now().Add(time.Duration(remaining)*time.Millisecond))
	} else {
		ctx, cancel = context.WithDeadline(op.Context, goal.CreatedAt.Add(time.Duration(budget.MaxDurationMs)*time.Millisecond))
	}
	g.running[goal.ID] = cancel
	go func() {
		stopHeartbeat := g.startHeartbeat(goal)
		defer close(stopHeartbeat)
		defer func() {
			cancel()
			if ctx.Err() != nil {
				if current, err := g.goalRepo.Get(context.Background(), goal.ID); err == nil && current.Status == storage.GoalActive {
					g.finish(current, storage.GoalPaused, "应用正在停机，目标已暂停", g.loadProgress(current))
				}
			}
			g.mu.Lock()
			delete(g.running, goal.ID)
			g.mu.Unlock()
			op.Done()
		}()
		g.loop(ctx, op.FinishContext, goal, execution, budget)
	}()
}

func (g *GoalEngine) startHeartbeat(goal *storage.Goal) chan struct{} {
	stop := make(chan struct{})
	if goal.SchemaVersion != 2 {
		return stop
	}
	ticker := time.NewTicker(5 * time.Second)
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				current, err := g.goalRepo.Get(context.Background(), goal.ID)
				if err != nil || current.Status != storage.GoalActive {
					return
				}
				now := g.clock.Now()
				_ = g.goalRepo.HeartbeatV2(context.Background(), goal.ID, elapsedActive(current, now).Milliseconds(), now)
			}
		}
	}()
	return stop
}

// Pause 暂停目标并取消正在执行的模型、审批或校验操作。
func (g *GoalEngine) Pause(ctx context.Context, goalID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	goal, err := g.goalRepo.Get(ctx, goalID)
	if err != nil {
		return err
	}
	if err := g.transitionGoal(ctx, goal, storage.GoalPaused, "目标已暂停", g.loadProgress(goal), "user_paused"); err != nil {
		return fmt.Errorf("当前目标不能暂停: %w", err)
	}
	if cancel := g.running[goalID]; cancel != nil {
		cancel()
	}
	return nil
}

// Resume 恢复已暂停、受阻或需继续推进的待验收目标。
func (g *GoalEngine) Resume(ctx context.Context, goalID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.running[goalID] != nil {
		return errors.New("上一轮仍在收尾，请稍后继续")
	}
	goal, err := g.goalRepo.Get(ctx, goalID)
	if err != nil {
		return err
	}
	if goal.Status != storage.GoalPaused && goal.Status != storage.GoalBlocked && goal.Status != storage.GoalAwaitingReview {
		return fmt.Errorf("goal %s 状态为 %s，无法恢复", goalID, goal.Status)
	}
	var execution goalExecution
	if err := json.Unmarshal([]byte(goal.ExecutionJSON), &execution); err != nil {
		return err
	}
	if execution.Preset == nil {
		execution, err = g.resolveExecution(ctx, goal.ConversationID, GoalOptions{})
		if err != nil {
			return err
		}
	}
	// 重置无进展计数，给用户介入后的新一轮机会
	progress := g.loadProgress(goal)
	progress["noProgress"] = 0
	delete(progress, "detail")
	if err := g.transitionGoal(ctx, goal, storage.GoalActive, "目标已继续", progress, ""); err != nil {
		return err
	}
	g.startLoop(goal, execution)
	return nil
}

// Confirm 由用户确认实际结果，再将待验收目标标为达成。
func (g *GoalEngine) Confirm(ctx context.Context, goalID string) error {
	goal, err := g.goalRepo.Get(ctx, goalID)
	if err != nil {
		return err
	}
	return g.transitionGoal(ctx, goal, storage.GoalCompleted, "用户已确认达成", g.loadProgress(goal), "")
}

// ConfirmCriterion 只确认当前待验收目标中的一个未知标准项。
func (g *GoalEngine) ConfirmCriterion(ctx context.Context, goal *storage.Goal, itemID string) error {
	if goal.Status != storage.GoalAwaitingReview {
		return fmt.Errorf("目标状态为 %s，无法确认标准项", goal.Status)
	}
	return g.goalRepo.EvidenceRepo().ConfirmCriterion(ctx, goal.ID, goal.CriterionRevision, itemID, goal.Revision)
}

// BlockGoal 以可判定停因阻断目标，供恢复准入失败使用。
func (g *GoalEngine) BlockGoal(ctx context.Context, goal *storage.Goal, reason, detail string) error {
	return g.transitionGoal(ctx, goal, storage.GoalBlocked, detail, g.loadProgress(goal), reason)
}

// ConfirmCriteria 确认当前候选标准并保持暂停，等待用户显式继续。
func (g *GoalEngine) ConfirmCriteria(ctx context.Context, goal *storage.Goal, expectedRevision int64) error {
	if goal.SchemaVersion != 2 || goal.Revision != expectedRevision {
		return storage.ErrGoalConflict
	}
	if goal.Status != storage.GoalBlocked && goal.Status != storage.GoalPaused {
		return storage.ErrGoalConflict
	}
	if err := g.goalRepo.ConfirmCriteriaV2(ctx, goal.ID, goal.Revision, goal.CriterionRevision); err != nil {
		return err
	}
	goal.Status = storage.GoalPaused
	goal.StopReason = ""
	goal.Revision++
	return nil
}

// UpdateCriteria 发布新的用户标准修订并暂停目标。
func (g *GoalEngine) UpdateCriteria(ctx context.Context, goal *storage.Goal, expectedRevision int64, items []storage.GoalCriterionItem) error {
	if goal.SchemaVersion != 2 || goal.Revision != expectedRevision {
		return storage.ErrGoalConflict
	}
	items, err := normalizeStorageCriteria(items)
	if err != nil {
		return err
	}
	for i := range items {
		items[i].Status = "pending"
	}
	revision := goal.CriterionRevision + 1
	criterion := joinCriterionText(items)
	progress := g.loadProgress(goal)
	progress["detail"] = "完成标准已更新，等待继续"
	payload, err := json.Marshal(progress)
	if err != nil {
		return err
	}
	set := storage.GoalCriterionSet{GoalID: goal.ID, Revision: revision, Source: "user", ConfirmedByUser: true, Items: items}
	if err := g.goalRepo.UpdateCriteriaV2(ctx, goal.ID, goal.Revision, revision, goal.Objective, criterion, storage.GoalPaused, "criteria_updated", string(payload), set); err != nil {
		return err
	}
	goal.Criterion = criterion
	goal.CriterionRevision = revision
	goal.Status = storage.GoalPaused
	goal.StopReason = "criteria_updated"
	goal.ProgressJSON = string(payload)
	goal.Revision++
	return nil
}

// UpdateObjective 保存澄清后的目标，并复制当前标准到新的待确认修订。
func (g *GoalEngine) UpdateObjective(ctx context.Context, goal *storage.Goal, expectedRevision int64, objective string) error {
	if goal.SchemaVersion != 2 || goal.Revision != expectedRevision || strings.TrimSpace(objective) == "" {
		return storage.ErrGoalConflict
	}
	current, err := g.goalRepo.EvidenceRepo().GetCriterionSet(ctx, goal.ID, goal.CriterionRevision)
	if err != nil {
		return err
	}
	revision := goal.CriterionRevision + 1
	items := append([]storage.GoalCriterionItem(nil), current.Items...)
	for i := range items {
		items[i].Status = "pending"
	}
	criterion := joinCriterionText(items)
	progress := g.loadProgress(goal)
	progress["detail"] = "目标已澄清，等待确认完成标准"
	payload, err := json.Marshal(progress)
	if err != nil {
		return err
	}
	set := storage.GoalCriterionSet{GoalID: goal.ID, Revision: revision, Source: "mixed", ConfirmedByUser: false, Items: items}
	if err := g.goalRepo.UpdateCriteriaV2(ctx, goal.ID, goal.Revision, revision, strings.TrimSpace(objective), criterion, storage.GoalPaused, "objective_updated", string(payload), set); err != nil {
		return err
	}
	goal.Objective = strings.TrimSpace(objective)
	goal.Criterion = criterion
	goal.CriterionRevision = revision
	goal.Status = storage.GoalPaused
	goal.StopReason = "objective_updated"
	goal.ProgressJSON = string(payload)
	goal.Revision++
	return nil
}

// UpdateBudget 发布新的执行预算修订并暂停目标。
func (g *GoalEngine) UpdateBudget(ctx context.Context, goal *storage.Goal, expectedRevision int64, budget GoalBudget) error {
	if goal.SchemaVersion != 2 || goal.Revision != expectedRevision {
		return storage.ErrGoalConflict
	}
	budget = normalizeGoalBudget(budget)
	if budget.MaxTurns <= 0 || budget.MaxTokens <= 0 || budget.MaxDurationMs <= 0 {
		return storage.ErrGoalConflict
	}
	payload, err := json.Marshal(budget)
	if err != nil {
		return err
	}
	if err := g.goalRepo.UpdateBudgetV2(ctx, goal.ID, goal.Revision, goal.ExecutionRevision+1, string(payload), "budget_updated"); err != nil {
		return err
	}
	goal.BudgetJSON = string(payload)
	goal.ExecutionRevision++
	goal.Status = storage.GoalPaused
	goal.StopReason = "budget_updated"
	goal.Revision++
	return nil
}

func normalizeStorageCriteria(items []storage.GoalCriterionItem) ([]storage.GoalCriterionItem, error) {
	if len(items) == 0 || len(items) > 20 {
		return nil, fmt.Errorf("目标完成标准数量无效")
	}
	seen := make(map[string]struct{}, len(items))
	for i := range items {
		item := &items[i]
		item.ID = strings.TrimSpace(item.ID)
		item.Text = strings.TrimSpace(item.Text)
		if item.ID == "" || item.Text == "" || len(item.Text) > 1000 {
			return nil, fmt.Errorf("目标完成标准无效")
		}
		if _, ok := seen[item.ID]; ok {
			return nil, fmt.Errorf("重复目标标准 ID %q", item.ID)
		}
		seen[item.ID] = struct{}{}
		if item.Status == "" {
			item.Status = "pending"
		}
		if item.Status != "pending" && item.Status != "satisfied" && item.Status != "unknown" {
			return nil, fmt.Errorf("目标标准状态无效")
		}
	}
	return items, nil
}

func joinCriterionText(items []storage.GoalCriterionItem) string {
	texts := make([]string, 0, len(items))
	for _, item := range items {
		texts = append(texts, item.Text)
	}
	return strings.Join(texts, "\n")
}

// Cancel 终止目标当前工作，并阻止后续迭代。
func (g *GoalEngine) Cancel(ctx context.Context, goalID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	goal, err := g.goalRepo.Get(ctx, goalID)
	if err != nil {
		return err
	}
	switch goal.Status {
	case storage.GoalActive, storage.GoalPaused, storage.GoalBlocked, storage.GoalAwaitingReview:
	default:
		return fmt.Errorf("目标状态为 %s，无法终止", goal.Status)
	}
	if err := g.transitionGoal(ctx, goal, storage.GoalCancelled, "已被用户终止", g.loadProgress(goal), "user_cancelled"); err != nil {
		return err
	}
	if cancel := g.running[goalID]; cancel != nil {
		cancel()
	}
	return nil
}

// loop 在统一截止时间和剩余用量内推进目标，建议达成后等待用户验收。
func (g *GoalEngine) loop(ctx, finishCtx context.Context, goal *storage.Goal, execution goalExecution, budget GoalBudget) {
	progress := g.loadProgress(goal)
	tokens := &goalTokenBudget{
		limit:  budget.MaxTokens,
		input:  progressInt(progress, "inputTokens"),
		output: progressInt(progress, "outputTokens"),
	}
	lastFingerprint := ""
	collectUsage := func() {
		progress["inputTokens"], progress["outputTokens"] = tokens.totals()
	}
	checkCancellation := func() bool {
		if ctx.Err() == nil {
			return false
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			g.finish(goal, storage.GoalFailed, "时长预算耗尽", progress)
		}
		return true
	}

	for {
		if checkCancellation() {
			return
		}
		turn := progressInt(progress, "turn")
		if turn >= budget.MaxTurns {
			g.finish(goal, storage.GoalFailed, "轮次预算耗尽", progress)
			return
		}
		if progressInt(progress, "inputTokens")+progressInt(progress, "outputTokens") >= budget.MaxTokens {
			g.finish(goal, storage.GoalFailed, "token 预算耗尽", progress)
			return
		}
		input := g.buildTurnInput(goal, progress)
		_, assistant, done, err := g.engine.RunWithPresetAndOptions(ctx, goal.ConversationID, input, execution.ModelRef, execution.Preset,
			RunOptions{PinModel: true, Source: storage.RunSourceGoal, GoalID: goal.ID, tokenBudget: tokens})
		if err != nil {
			if !checkCancellation() {
				g.finish(goal, storage.GoalFailed, err.Error(), progress)
			}
			return
		}

		result := <-done
		progress["turn"] = turn + 1
		collectUsage()
		if err := g.saveProgress(goal.ID, progress); err != nil {
			g.finish(goal, storage.GoalFailed, "保存目标进度失败", progress)
			return
		}
		if checkCancellation() {
			return
		}

		if result.Status == storage.StatusCancelled {
			g.finish(goal, storage.GoalPaused, "本轮执行已停止", progress)
			return
		}
		if result.Status == storage.StatusError {
			detail := "模型执行失败"
			if result.Err != nil {
				detail = result.Err.Error()
			}
			status := storage.GoalFailed
			if g.engine.workTasks != nil {
				switch result.StopReason {
				case storage.RunStopIterationLimit, storage.RunStopTemporaryFailure:
					status = storage.GoalPaused
				case storage.RunStopUnknownEffect, storage.RunStopScopeChanged:
					status = storage.GoalBlocked
				}
			}
			g.finish(goal, status, detail, progress)
			return
		}
		g.emitProgress(goal, progress, "running", fmt.Sprintf("第 %d 轮完成", turn+1))

		judgeCtx, observation := g.engine.beginUsageObservation(ctx, finishCtx, assistant.RunID, execution.ModelRef, "")
		judgeCtx = provider.WithUsagePurpose(judgeCtx, "goal_judge", execution.ModelRef)
		var achieved bool
		var evidenceRevision int64
		if goal.SchemaVersion == 2 && g.collector != nil {
			achieved, _, evidenceRevision, err = g.judgeEvidence(judgeCtx, execution.ModelRef, goal, result.Text, assistant.RunID, tokens)
		} else {
			achieved, _, err = g.judgeRound(judgeCtx, execution.ModelRef, goal, result.Text, tokens)
		}
		collectUsage()
		if saveErr := g.saveProgress(goal.ID, progress); saveErr != nil {
			g.finish(goal, storage.GoalFailed, "保存验收用量失败", progress)
			return
		}
		if checkCancellation() {
			return
		}
		if errors.Is(err, errGoalTokenBudget) {
			g.finish(goal, storage.GoalFailed, err.Error(), progress)
			return
		}
		if errors.Is(err, provider.ErrUsagePersistence) || observation != nil && observation.failed.Load() {
			g.finish(goal, storage.GoalPaused, provider.ErrUsagePersistence.Error(), progress)
			return
		}
		if err != nil {
			// 校验失败不终止目标，记录后继续下一轮
			progress["detail"] = "模型未能提供验收建议"
		}
		if achieved {
			g.finish(goal, storage.GoalAwaitingReview, "模型已建议验收，请核验实际结果后确认。", progress)
			return
		}

		if goal.SchemaVersion == 2 && g.collector != nil {
			if err == nil {
				noteEvidenceProgress(progress, EvidenceSnapshot{Revision: evidenceRevision})
			}
		} else {
			fingerprint := fingerprint(result.Text)
			if fingerprint != "" && fingerprint == lastFingerprint {
				progress["noProgress"] = progressInt(progress, "noProgress") + 1
			} else {
				progress["noProgress"] = 0
			}
			lastFingerprint = fingerprint
		}
		if progressInt(progress, "noProgress") >= 3 {
			g.finish(goal, storage.GoalBlocked, "连续多轮无实质进展，已暂停等待介入", progress)
			return
		}
	}
}

// buildTurnInput 构造本轮输入：首轮给目标；后续给目标 + 状态 + 上轮差距。
func (g *GoalEngine) buildTurnInput(goal *storage.Goal, progress map[string]any) string {
	if progressInt(progress, "turn") == 0 {
		if goal.Criterion != "" {
			return fmt.Sprintf("【目标】%s\n【完成标准】%s\n\n请开始执行。", goal.Objective, goal.Criterion)
		}
		return fmt.Sprintf("【目标】%s\n\n请开始执行。", goal.Objective)
	}
	return fmt.Sprintf("【目标】%s\n【完成标准】%s\n【当前进度】已完成 %d 轮，尚未达成目标。\n\n请基于已有工作继续推进：说明差距，给出下一步行动并执行。",
		goal.Objective, criterionOr(goal.Criterion), progressInt(progress, "turn"))
}

func (g *GoalEngine) finish(goal *storage.Goal, status, detail string, progress map[string]any) {
	err := g.transitionGoal(context.Background(), goal, status, detail, progress, goalStopReason(status))
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		log.Printf("[goal] %s state update failed", goal.ID)
	}
}

func (g *GoalEngine) transitionGoal(ctx context.Context, goal *storage.Goal, to, detail string, progress map[string]any, stopReason string) error {
	if goal.SchemaVersion == 2 && !GoalTransitionAllowed(goal.Status, to) {
		return storage.ErrGoalConflict
	}
	progress["detail"] = detail
	payload, err := json.Marshal(progress)
	if err != nil {
		return err
	}
	if goal.SchemaVersion == 2 {
		now := g.clock.Now()
		if to == storage.GoalActive {
			if goal.ActiveStartedAt == nil {
				goal.ActiveStartedAt = &now
				goal.ActiveHeartbeatAt = &now
			}
		} else {
			if goal.ActiveStartedAt != nil {
				goal.ActiveDurationMs = elapsedActive(goal, now).Milliseconds()
				goal.ActiveStartedAt = nil
			}
			goal.ActiveHeartbeatAt = &now
		}
		err = g.goalRepo.TransitionV2(ctx, goal.ID, goal.Status, to, goal.Revision, stopReason, string(payload),
			goal.ActiveDurationMs, goal.ActiveStartedAt, goal.ActiveHeartbeatAt)
	} else {
		err = g.goalRepo.Transition(ctx, goal.ID, goal.Status, to, string(payload))
	}
	if err != nil {
		return err
	}
	goal.Status = to
	goal.StopReason = stopReason
	goal.Revision++
	goal.ProgressJSON = string(payload)
	g.emitProgress(goal, progress, to, detail)
	return nil
}

func goalStopReason(status string) string {
	switch status {
	case storage.GoalFailed:
		return "execution_failed"
	case storage.GoalBlocked:
		return "no_progress"
	case storage.GoalPaused:
		return "execution_stopped"
	case storage.GoalCancelled:
		return "user_cancelled"
	case storage.GoalAwaitingReview:
		return "evidence_review_required"
	default:
		return ""
	}
}

func (g *GoalEngine) emitProgress(goal *storage.Goal, progress map[string]any, status, detail string) {
	activeDurationMs := goal.ActiveDurationMs
	if goal.SchemaVersion == 2 {
		activeDurationMs = elapsedActive(goal, g.clock.Now()).Milliseconds()
	}
	g.engine.bus.Publish("chat:event", events.StreamEvent{
		ConversationID: goal.ConversationID,
		MessageID:      "",
		RunID:          "",
		Type:           events.EventGoalProgress,
		Seq:            0,
		Payload: GoalProgress{
			GoalID:           goal.ID,
			Turn:             progressInt(progress, "turn"),
			Status:           status,
			Detail:           detail,
			InputTokens:      progressInt(progress, "inputTokens"),
			OutputTokens:     progressInt(progress, "outputTokens"),
			Revision:         goal.Revision,
			StopReason:       goal.StopReason,
			ActiveDurationMs: activeDurationMs,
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

func (g *GoalEngine) saveProgress(goalID string, progress map[string]any) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	ctx := context.Background()
	current, err := g.goalRepo.Get(ctx, goalID)
	if err != nil {
		return err
	}
	switch current.Status {
	case storage.GoalActive, storage.GoalPaused, storage.GoalCancelled:
	default:
		return nil
	}
	if current.Status != storage.GoalActive {
		progress["detail"] = g.loadProgress(current)["detail"]
	}
	b, err := json.Marshal(progress)
	if err != nil {
		return err
	}
	return g.goalRepo.UpdateProgress(ctx, goalID, string(b))
}

func (g *GoalEngine) judgeEvidence(ctx context.Context, modelRef string, goal *storage.Goal, lastOutput, runID string, tokens *goalTokenBudget) (bool, string, int64, error) {
	repo := g.goalRepo.EvidenceRepo()
	criteria, err := repo.ListCriteria(ctx, goal.ID, goal.CriterionRevision)
	if err != nil {
		return false, "", 0, err
	}
	snapshot, err := g.collector.Collect(ctx, goal.ID, goal.CriterionRevision, runID)
	if err != nil {
		return false, "", 0, err
	}
	judge := &EvidenceJudge{collector: g.collector, model: &engineCriterionJudgeModel{engine: g.engine, modelRef: modelRef, tokens: tokens}}
	result, err := judge.Judge(ctx, JudgeInput{Objective: goal.Objective, Criteria: criteria, Evidence: snapshot, LastOutput: lastOutput})
	if err != nil {
		return false, "", 0, err
	}
	if result.Reason == "" {
		result.Reason = "逐项验收完成"
	}
	if err := repo.SaveJudgment(ctx, storage.GoalJudgment{
		GoalID: goal.ID, CriterionRevision: goal.CriterionRevision, RunID: runID, Decision: result.Decision, Reason: result.Reason,
	}); err != nil {
		return false, "", 0, err
	}
	for _, item := range result.Items {
		if err := repo.UpdateCriterionStatus(ctx, goal.ID, goal.CriterionRevision, item.ID, item.Status); err != nil {
			return false, "", 0, err
		}
	}
	return result.Decision == "awaiting_review", result.Reason, snapshot.Revision, nil
}

func (g *GoalEngine) judgeRound(ctx context.Context, modelRef string, goal *storage.Goal, lastOutput string, tokens *goalTokenBudget) (bool, string, error) {
	if g.judge != nil {
		return g.judge(ctx, goal.Objective, goal.Criterion, lastOutput)
	}
	if strings.TrimSpace(lastOutput) == "" {
		return false, "", nil
	}
	providerID, modelID, err := ParseModelRef(modelRef)
	if err != nil {
		return false, "", err
	}
	cm, err := g.engine.chatModel(ctx, providerID, modelID)
	if err != nil {
		return false, "", err
	}
	prompt := fmt.Sprintf(`目标：%s
完成标准：%s
最近一轮 Agent 输出：
%s

根据已知信息判断是否建议交给用户验收。输出一行，以 YES 或 NO 开头并附上一句理由。`,
		goal.Objective, criterionOr(goal.Criterion), truncateStr(lastOutput, 4000))
	budgetModel := goalBudgetModel{ToolCallingChatModel: cm, budget: tokens, contextWindow: g.engine.modelContextWindow(providerID, modelID)}
	resp, err := budgetModel.Generate(ctx, []*schema.Message{schema.UserMessage(prompt)})
	if err != nil || resp == nil {
		return false, "", err
	}
	answer := strings.TrimSpace(resp.Content)
	word, _, _ := strings.Cut(answer, " ")
	word = strings.TrimRight(word, ":：,.，。")
	return strings.EqualFold(word, "YES"), answer, nil
}

// DecodeGoalBudget 解析落库预算，并为旧记录补齐缺省值。
func DecodeGoalBudget(s string) GoalBudget { return parseBudget(s) }

func parseBudget(s string) GoalBudget {
	var b GoalBudget
	if err := json.Unmarshal([]byte(s), &b); err != nil {
		return DefaultGoalBudget()
	}
	return normalizeGoalBudget(b)
}

func normalizeGoalBudget(b GoalBudget) GoalBudget {
	defaults := DefaultGoalBudget()
	if b.MaxTurns <= 0 {
		b.MaxTurns = defaults.MaxTurns
	}
	if b.MaxTokens <= 0 {
		b.MaxTokens = defaults.MaxTokens
	}
	if b.MaxDurationMs <= 0 || b.MaxDurationMs > int64(time.Duration(1<<63-1)/time.Millisecond) {
		b.MaxDurationMs = defaults.MaxDurationMs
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
