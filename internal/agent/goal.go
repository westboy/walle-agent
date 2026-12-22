package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"walle-agent/internal/events"
	"walle-agent/internal/lifecycle"
	"walle-agent/internal/provider"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/schema"
	"go.uber.org/zap"
)

// JudgeFunc 完成校验函数：输入目标/完成标准/最近一轮输出，
// 返回是否达成与一句话理由。可注入假实现用于测试。
type JudgeFunc func(ctx context.Context, objective, criterion, lastOutput string) (bool, string, error)

// GoalBudget 各项独立生效，零值表示不设该项上限。
type GoalBudget struct {
	MaxTurns            int   `json:"maxTurns"`
	MaxTokens           int   `json:"maxTokens"`
	MaxDurationMs       int64 `json:"maxDurationMs"`                 // v1 从创建起的时长 ms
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

// DefaultGoalBudget 默认只统计用量。
func DefaultGoalBudget() GoalBudget {
	return GoalBudget{}
}

// errGoalEntryDisabled 当前能力预设不允许发起目标。
var errGoalEntryDisabled = errors.New("当前能力预设不允许设定目标")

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
	var releaseConfig func()
	if options.RequestID == "" {
		locked, lockErr := g.engine.LockConversationConfig(ctx, conversationID)
		if lockErr != nil {
			return nil, lockErr
		}
		releaseConfig = locked
		defer releaseConfig()
	}
	execution, err := g.resolveExecution(ctx, conversationID, options)
	if err != nil {
		return nil, err
	}
	if err := budget.validate(); err != nil {
		return nil, err
	}
	budgetJSON, err := json.Marshal(budget)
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
	releaseConfig, err = g.engine.LockConversationConfig(ctx, conversationID)
	if err != nil {
		return nil, err
	}
	defer releaseConfig()
	currentExecution, err := g.resolveExecution(ctx, conversationID, options)
	if err != nil {
		return nil, err
	}
	if currentExecution.PresetID != execution.PresetID || currentExecution.ModelRef != execution.ModelRef ||
		currentExecution.PermissionMode != execution.PermissionMode || !bytes.Equal(currentExecution.ToolsJSON, execution.ToolsJSON) ||
		currentExecution.EndpointID != execution.EndpointID {
		return nil, fmt.Errorf("目标创建期间能力预设已变化，请重试")
	}
	execution = currentExecution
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
	if !preset.AllowsEntry(PresetEntryGoal) {
		return goalExecution{}, errGoalEntryDisabled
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
	var budget GoalBudget
	if json.Unmarshal([]byte(goal.BudgetJSON), &budget) != nil || budget.validate() != nil {
		g.finish(goal, storage.GoalPaused, "目标预算无效，请检查后继续", g.loadProgress(goal))
		return
	}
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
	switch {
	case goal.SchemaVersion == 2 && budget.MaxActiveDurationMs > 0:
		remaining := budget.MaxActiveDurationMs - elapsedActive(goal, g.clock.Now()).Milliseconds()
		if remaining <= 0 {
			g.finish(goal, storage.GoalFailed, "活动时长预算耗尽", g.loadProgress(goal))
			op.Done()
			return
		}
		ctx, cancel = context.WithTimeout(op.Context, time.Duration(remaining)*time.Millisecond)
	case goal.SchemaVersion != 2 && budget.MaxDurationMs > 0:
		ctx, cancel = context.WithDeadline(op.Context, goal.CreatedAt.Add(time.Duration(budget.MaxDurationMs)*time.Millisecond))
	default:
		ctx, cancel = context.WithCancel(op.Context)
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
	if err := g.transitionGoal(ctx, goal, storage.GoalPaused, "目标已暂停", g.loadProgress(goal), "user_stop"); err != nil {
		return fmt.Errorf("当前目标不能暂停: %w", err)
	}
	if cancel := g.running[goalID]; cancel != nil {
		cancel()
	}
	return nil
}

func (g *GoalEngine) goalAtRevision(ctx context.Context, id string, revision []int64) (*storage.Goal, error) {
	goal, err := g.goalRepo.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if len(revision) > 0 && goal.Revision != revision[0] {
		return nil, storage.ErrGoalConflict
	}
	return goal, nil
}

func (g *GoalEngine) resumeExecution(ctx context.Context, goal *storage.Goal) (goalExecution, error) {
	var execution goalExecution
	if err := json.Unmarshal([]byte(goal.ExecutionJSON), &execution); err != nil {
		return execution, err
	}
	if execution.Preset == nil {
		return g.resolveExecution(ctx, goal.ConversationID, GoalOptions{})
	}
	return execution, nil
}

// Resume 恢复已暂停、受阻或需继续推进的待验收目标。
func (g *GoalEngine) Resume(ctx context.Context, goalID string, expectedRevision ...int64) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.running[goalID] != nil {
		return errors.New("上一轮仍在收尾，请稍后继续")
	}
	goal, err := g.goalAtRevision(ctx, goalID, expectedRevision)
	if err != nil {
		return err
	}
	if err := CheckGoalResume(goal); err != nil {
		return err
	}
	execution, err := g.resumeExecution(ctx, goal)
	if err != nil {
		return err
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
func (g *GoalEngine) Confirm(ctx context.Context, goalID string, expectedRevision ...int64) error {
	goal, err := g.goalAtRevision(ctx, goalID, expectedRevision)
	if err != nil {
		return err
	}
	items, err := g.goalRepo.EvidenceRepo().ListCriteria(ctx, goal.ID, goal.CriterionRevision)
	if err != nil {
		return err
	}
	if !slices.Contains(GoalActions(goal, items), "confirm") {
		return storage.ErrGoalConflict
	}
	return g.transitionGoal(ctx, goal, storage.GoalCompleted, "用户已确认达成", g.loadProgress(goal), "")
}

// ConfirmCriterion 只确认当前待验收目标中的一个未知标准项。
func (g *GoalEngine) ConfirmCriterion(ctx context.Context, goal *storage.Goal, itemID string) error {
	if goal.Status != storage.GoalAwaitingReview {
		return fmt.Errorf("目标状态为 %s，无法确认标准项", goal.Status)
	}
	items, err := g.goalRepo.EvidenceRepo().ListCriteria(ctx, goal.ID, goal.CriterionRevision)
	if err != nil {
		return err
	}
	if !slices.Contains(GoalCriterionActions(goal, items, itemID), "confirm") {
		return storage.ErrGoalConflict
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
	if !allowsCriteriaConfirmation(goal) {
		return storage.ErrGoalConflict
	}
	items, err := g.goalRepo.EvidenceRepo().ListCriteria(ctx, goal.ID, goal.CriterionRevision)
	if err != nil {
		return err
	}
	if !hasRequiredCriterion(items) {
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

// 保存修改与取消旧执行共用恢复锁，避免取消刚由新修订启动的 Run。
func (g *GoalEngine) pauseForEdit(goal *storage.Goal, commit func(int64) error) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	elapsed := elapsedActive(goal, g.clock.Now()).Milliseconds()
	if err := commit(elapsed); err != nil {
		return err
	}
	if cancel := g.running[goal.ID]; cancel != nil {
		cancel()
	}
	goal.ActiveDurationMs = elapsed
	goal.ActiveStartedAt = nil
	goal.ActiveHeartbeatAt = nil
	goal.Status = storage.GoalPaused
	goal.Revision++
	return nil
}

func (g *GoalEngine) publishCriteria(ctx context.Context, goal *storage.Goal, items []storage.GoalCriterionItem, objective, reason, detail string) error {
	for i := range items {
		items[i].Status = "pending"
	}
	criterion := joinCriterionText(items)
	progress := g.loadProgress(goal)
	progress["detail"] = detail
	payload, err := json.Marshal(progress)
	if err != nil {
		return err
	}
	set := storage.GoalCriterionSet{GoalID: goal.ID, Revision: goal.CriterionRevision + 1, Source: "user", ConfirmedByUser: true, Items: items}
	if reason == "objective_updated" {
		set.Source = "mixed"
		set.ConfirmedByUser = false
	}
	err = g.pauseForEdit(goal, func(ms int64) error {
		return g.goalRepo.UpdateCriteriaV2(ctx, goal.ID, goal.Revision, set.Revision, objective, criterion, storage.GoalPaused, reason, string(payload), ms, set)
	})
	if err != nil {
		return err
	}
	goal.Objective, goal.Criterion, goal.CriterionRevision = objective, criterion, set.Revision
	goal.StopReason, goal.ProgressJSON = reason, string(payload)
	return nil
}

// UpdateCriteria 发布新的用户标准修订并暂停目标。
func (g *GoalEngine) UpdateCriteria(ctx context.Context, goal *storage.Goal, expectedRevision int64, items []storage.GoalCriterionItem) error {
	if !editableGoal(goal, expectedRevision) || goal.StopReason == "objective_required" {
		return storage.ErrGoalConflict
	}
	items, err := normalizeStorageCriteria(items)
	if err != nil {
		return err
	}
	return g.publishCriteria(ctx, goal, items, goal.Objective, "criteria_updated", "完成标准已更新，等待继续")
}

// UpdateObjective 保存澄清后的目标，并复制当前标准到新的待确认修订。
func (g *GoalEngine) UpdateObjective(ctx context.Context, goal *storage.Goal, expectedRevision int64, objective string) error {
	if !editableGoal(goal, expectedRevision) || strings.TrimSpace(objective) == "" || strings.TrimSpace(objective) == strings.TrimSpace(goal.Objective) {
		return storage.ErrGoalConflict
	}
	current, err := g.goalRepo.EvidenceRepo().GetCriterionSet(ctx, goal.ID, goal.CriterionRevision)
	if err != nil {
		return err
	}
	return g.publishCriteria(ctx, goal, current.Items, strings.TrimSpace(objective), "objective_updated", "目标已澄清，等待确认完成标准")
}

// UpdateBudget 发布新的执行预算修订并暂停目标。
func (g *GoalEngine) UpdateBudget(ctx context.Context, goal *storage.Goal, expectedRevision int64, budget GoalBudget) error {
	if !editableGoal(goal, expectedRevision) || goal.Status != storage.GoalActive && CheckGoalResume(goal) != nil {
		return storage.ErrGoalConflict
	}
	if err := budget.validate(); err != nil {
		return err
	}
	payload, err := json.Marshal(budget)
	if err != nil {
		return err
	}
	if err := g.pauseForEdit(goal, func(ms int64) error {
		return g.goalRepo.UpdateBudgetV2(ctx, goal.ID, goal.Revision, goal.ExecutionRevision+1, string(payload), "budget_updated", ms)
	}); err != nil {
		return err
	}
	goal.BudgetJSON = string(payload)
	goal.ExecutionRevision++
	goal.StopReason = "budget_updated"
	return nil
}

func normalizeStorageCriteria(items []storage.GoalCriterionItem) ([]storage.GoalCriterionItem, error) {
	if !hasRequiredCriterion(items) {
		return nil, fmt.Errorf("请至少保留一项必需标准")
	}
	return normalizeItems(items, false)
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

// goalLoop 归一次启动或恢复后的循环独占。每次等待执行和验收结束后再推进下一轮。
type goalLoop struct {
	*GoalEngine
	goal            *storage.Goal
	execution       goalExecution
	budget          GoalBudget
	progress        map[string]any
	tokens          *goalTokenBudget
	lastFingerprint string
}

func (g *GoalEngine) loop(ctx, finishCtx context.Context, goal *storage.Goal, execution goalExecution, budget GoalBudget) {
	progress := g.loadProgress(goal)
	loop := goalLoop{GoalEngine: g, goal: goal, execution: execution, budget: budget, progress: progress,
		tokens: &goalTokenBudget{limit: budget.MaxTokens, input: progressInt(progress, "inputTokens"), output: progressInt(progress, "outputTokens")}}
	for loop.startNext(ctx) {
		runID, text, ok := loop.execute(ctx)
		if !ok || !loop.review(ctx, finishCtx, runID, text) {
			return
		}
	}
}

func (l *goalLoop) stopped(ctx context.Context) bool {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		l.finish(l.goal, storage.GoalFailed, "时长预算耗尽", l.progress)
	}
	return ctx.Err() != nil
}

func (l *goalLoop) startNext(ctx context.Context) bool {
	if l.stopped(ctx) {
		return false
	}
	if l.budget.MaxTurns > 0 && progressInt(l.progress, "turn") >= l.budget.MaxTurns {
		l.finish(l.goal, storage.GoalFailed, "轮次预算耗尽", l.progress)
		return false
	}
	if l.budget.MaxTokens > 0 && progressInt(l.progress, "inputTokens")+progressInt(l.progress, "outputTokens") >= l.budget.MaxTokens {
		l.finish(l.goal, storage.GoalFailed, "token 预算耗尽", l.progress)
		return false
	}
	return true
}

func (l *goalLoop) persistUsage(ctx context.Context, detail string) bool {
	l.progress["inputTokens"], l.progress["outputTokens"] = l.tokens.totals()
	if err := l.saveProgress(l.goal.ID, l.progress); err != nil {
		l.finish(l.goal, storage.GoalFailed, detail, l.progress)
		return false
	}
	return !l.stopped(ctx)
}

func (l *goalLoop) execute(ctx context.Context) (string, string, bool) {
	input, err := l.buildTurnInput(ctx, l.goal, l.progress)
	if err != nil {
		if !l.stopped(ctx) {
			l.finish(l.goal, storage.GoalPaused, err.Error(), l.progress)
		}
		return "", "", false
	}
	_, assistant, done, err := l.engine.RunWithPresetAndOptions(ctx, l.goal.ConversationID, input, l.execution.ModelRef, l.execution.Preset,
		RunOptions{PinModel: true, Source: storage.RunSourceGoal, GoalID: l.goal.ID, EndpointID: l.execution.EndpointID, tokenBudget: l.tokens})
	if err != nil {
		if !l.stopped(ctx) {
			l.finish(l.goal, storage.GoalFailed, err.Error(), l.progress)
		}
		return "", "", false
	}
	result := <-done
	turn := progressInt(l.progress, "turn") + 1
	l.progress["turn"] = turn
	if !l.persistUsage(ctx, "保存目标进度失败") || !l.canReview(result) {
		return "", "", false
	}
	l.emitProgress(l.goal, l.progress, "running", fmt.Sprintf("第 %d 轮完成，正在验收", turn))
	return assistant.RunID, result.Text, true
}

// 容量错误属于请求本身。暂停等待用户处理，不能因此启动另一个工作轮。
func (l *goalLoop) pauseForContext(err error) bool {
	var issue *provider.ClassifiedError
	if !errors.As(provider.ClassifyError(err), &issue) || (issue.Code != provider.ErrorContextWindow && issue.Code != provider.ErrorContextSummary) {
		return false
	}
	if err := l.transitionGoal(context.Background(), l.goal, storage.GoalPaused, issue.Message, l.progress, string(issue.Code)); err != nil && !errors.Is(err, storage.ErrGoalConflict) {
		l.engine.logger.Warn("goal.pause_failed", zap.String("goal_id", l.goal.ID), zap.String("error_type", fmt.Sprintf("%T", err)))
	}
	return true
}

func (l *goalLoop) canReview(result RunResult) bool {
	if l.pauseForContext(result.Err) {
		return false
	}
	status, detail := goalStopAfterExecution(result, l.engine.workTasks != nil)
	if status == "" {
		return true
	}
	l.finish(l.goal, status, detail, l.progress)
	return false
}

func goalStopAfterExecution(result RunResult, managed bool) (string, string) {
	if result.Status == storage.StatusCancelled {
		return storage.GoalPaused, "本轮执行已停止"
	}
	if result.Status != storage.StatusError {
		return "", ""
	}
	detail := "模型执行失败"
	if result.Err != nil {
		detail = result.PublicError().Error()
	}
	status := storage.GoalFailed
	if managed {
		switch result.StopReason {
		case storage.RunStopIterationLimit, storage.RunStopNoProgress, storage.RunStopTemporaryFailure:
			status = storage.GoalPaused
		case storage.RunStopUnknownEffect, storage.RunStopScopeChanged:
			status = storage.GoalBlocked
		}
	}
	return status, detail
}

func (l *goalLoop) review(ctx, finishCtx context.Context, runID, text string) bool {
	ref := l.execution.ModelRef
	judgeCtx, obs := l.engine.beginUsageObservation(ctx, finishCtx, runID, ref, l.execution.EndpointID, l.engine.logger.With(zap.String("run_id", runID)))
	judgeCtx = provider.WithUsagePurpose(judgeCtx, "goal_judge", ref)
	var achieved bool
	var revision int64
	var err error
	if l.goal.SchemaVersion == 2 && l.collector != nil {
		achieved, _, revision, err = l.judgeEvidence(judgeCtx, ref, l.goal, text, runID, l.tokens)
	} else {
		achieved, _, err = l.judgeRound(judgeCtx, ref, l.goal, text, l.tokens)
	}
	if !l.persistUsage(ctx, "保存验收用量失败") || !l.reviewPending(achieved, err, obs) {
		return false
	}
	l.noteProgress(text, revision, err)
	if progressInt(l.progress, "noProgress") >= 3 {
		l.finish(l.goal, storage.GoalBlocked, "连续多轮无实质进展，已暂停等待介入", l.progress)
		return false
	}
	l.emitProgress(l.goal, l.progress, "running", fmt.Sprintf("准备第 %d 轮", progressInt(l.progress, "turn")+1))
	return true
}

func (l *goalLoop) reviewPending(achieved bool, err error, obs *runUsageObservation) bool {
	switch {
	case errors.Is(err, errGoalTokenBudget):
		l.finish(l.goal, storage.GoalFailed, err.Error(), l.progress)
	case errors.Is(err, provider.ErrUsagePersistence) || obs != nil && obs.failed():
		l.finish(l.goal, storage.GoalPaused, provider.ErrUsagePersistence.Error(), l.progress)
	case l.pauseForContext(err):
	case achieved:
		l.finish(l.goal, storage.GoalAwaitingReview, "模型已建议验收，请核验实际结果后确认。", l.progress)
	default:
		return true
	}
	return false
}

func (l *goalLoop) noteProgress(text string, revision int64, err error) {
	if err != nil {
		l.progress["detail"] = "模型未能提供验收建议"
		l.progress["noProgress"] = progressInt(l.progress, "noProgress") + 1
		return
	}
	if l.goal.SchemaVersion == 2 && l.collector != nil {
		noteEvidenceProgress(l.progress, EvidenceSnapshot{Revision: revision})
		return
	}
	current := fingerprint(text)
	if current == "" || current == l.lastFingerprint {
		l.progress["noProgress"] = progressInt(l.progress, "noProgress") + 1
	} else {
		l.progress["noProgress"] = 0
	}
	l.lastFingerprint = current
}

// buildTurnInput 构造本轮输入：首轮给目标；后续给目标 + 状态 + 上轮差距。
func (g *GoalEngine) buildTurnInput(ctx context.Context, goal *storage.Goal, progress map[string]any) (string, error) {
	turn := progressInt(progress, "turn")
	base := fmt.Sprintf("【目标】%s\n【完成标准】%s", goal.Objective, criterionOr(goal.Criterion))
	if turn == 0 {
		return base + "\n\n请开始执行。", nil
	}
	base += fmt.Sprintf("\n【当前进度】已完成 %d 轮。", turn)
	if goal.SchemaVersion == 2 {
		feedback, err := g.reviewFeedback(ctx, goal)
		if err != nil {
			return "", err
		}
		base += feedback
	}
	return base + "\n结合已提交结果，优先推进未完成项，不重复已确认操作。", nil
}

func (g *GoalEngine) reviewFeedback(ctx context.Context, goal *storage.Goal) (string, error) {
	repo := g.goalRepo.EvidenceRepo()
	j, err := repo.LatestJudgment(ctx, goal.ID, goal.CriterionRevision)
	if err != nil {
		return "", fmt.Errorf("读取上轮验收记录: %w", err)
	}
	if j == nil {
		return "", nil
	}
	criteria, err := repo.ListCriteria(ctx, goal.ID, goal.CriterionRevision)
	if err != nil {
		return "", err
	}
	byID := make(map[string]storage.GoalCriterionItem, len(criteria))
	for _, c := range criteria {
		byID[c.ID] = c
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n【上一轮验收反馈，仅作进度参考】%s", truncateStr(j.Reason, 800))
	for _, item := range j.Items {
		c, ok := byID[item.ID]
		if !ok {
			continue
		}
		fmt.Fprintf(&b, "\n- %s [%s] %s（证据引用 %s）", c.Text, c.Status, item.Reason, strings.Join(item.EvidenceRefs, ","))
	}
	return b.String(), nil
}

func (g *GoalEngine) finish(goal *storage.Goal, status, detail string, progress map[string]any) {
	err := g.transitionGoal(context.Background(), goal, status, detail, progress, goalStopReason(status))
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		g.engine.logger.Error("goal.update_failed", zap.String("goal_id", goal.ID), zap.String("error_type", fmt.Sprintf("%T", err)))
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
		GoalID: goal.ID, CriterionRevision: goal.CriterionRevision, RunID: runID, Decision: result.Decision, Reason: result.Reason, Items: result.Items,
	}); err != nil {
		return false, "", 0, err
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
	budgetModel := goalBudgetModel{ToolCallingChatModel: cm, budget: tokens, limits: g.engine.modelLimits(providerID, modelID)}
	resp, err := budgetModel.Generate(ctx, []*schema.Message{schema.UserMessage(prompt)})
	if err != nil || resp == nil {
		return false, "", err
	}
	answer := strings.TrimSpace(resp.Content)
	word, _, _ := strings.Cut(answer, " ")
	word = strings.TrimRight(word, ":：,.，。")
	return strings.EqualFold(word, "YES"), answer, nil
}

// DecodeGoalBudget 投影已保存的配置，保留旧目标的显式上限。
func DecodeGoalBudget(s string) GoalBudget {
	var b GoalBudget
	if err := json.Unmarshal([]byte(s), &b); err != nil {
		return DefaultGoalBudget()
	}
	return b
}

func (b GoalBudget) validate() error {
	if b.MaxTurns < 0 || b.MaxTokens < 0 || b.MaxDurationMs < 0 || b.MaxActiveDurationMs < 0 {
		return errors.New("目标预算不能为负数")
	}
	if max(b.MaxDurationMs, b.MaxActiveDurationMs) > int64(time.Duration(1<<63-1)/time.Millisecond) {
		return errors.New("目标时长超过支持范围")
	}
	return nil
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
