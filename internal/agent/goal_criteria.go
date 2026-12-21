package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"walle-agent/internal/plan"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

// CriterionDecision 表示创建目标前的标准推导决策。
type CriterionDecision string

const (
	CriterionDecisionStart   CriterionDecision = "start"
	CriterionDecisionConfirm CriterionDecision = "confirm"
	CriterionDecisionClarify CriterionDecision = "clarify"
)

// CriterionPlan 是只读规划产生的完成标准候选。
type CriterionPlan struct {
	Items    []storage.GoalCriterionItem
	Source   string
	Decision CriterionDecision
	Reason   string
}

// CriterionPlanner 根据自然语言目标推导可验收标准。
type CriterionPlanner interface {
	Plan(ctx context.Context, objective string) (CriterionPlan, error)
}

// CriterionPlannerFunc 允许测试或装配层注入轻量规划器。
type CriterionPlannerFunc func(ctx context.Context, objective string) (CriterionPlan, error)

// Plan 实现 CriterionPlanner。
func (f CriterionPlannerFunc) Plan(ctx context.Context, objective string) (CriterionPlan, error) {
	return f(ctx, objective)
}

func canStartGoal(plan CriterionPlan) bool {
	return plan.Decision == CriterionDecisionStart && len(plan.Items) > 0
}

func hasRequiredCriterion(items []storage.GoalCriterionItem) bool {
	for _, item := range items {
		if item.Required {
			return true
		}
	}
	return false
}

func validVerification(mode string) bool {
	switch mode {
	case "", "auto", "artifact", "semantic", "manual":
		return true
	}
	return false
}

func validCriterionPlanStatus(status string) bool {
	return status == "pending" || status == "satisfied" || status == "unknown"
}

func normalizeCriterionPlan(plan CriterionPlan) (CriterionPlan, error) {
	switch plan.Decision {
	case CriterionDecisionStart, CriterionDecisionConfirm, CriterionDecisionClarify:
	default:
		return CriterionPlan{}, fmt.Errorf("未知目标标准决策 %q", plan.Decision)
	}
	if plan.Source == "" {
		plan.Source = "agent"
	}
	switch plan.Source {
	case "user", "agent", "mixed":
	default:
		return CriterionPlan{}, fmt.Errorf("未知目标标准来源 %q", plan.Source)
	}
	items, err := normalizeItems(plan.Items, true)
	if err != nil {
		return CriterionPlan{}, err
	}
	plan.Items = items
	if plan.Decision == CriterionDecisionStart && !hasRequiredCriterion(plan.Items) {
		return CriterionPlan{}, fmt.Errorf("直接启动目标至少需要一项必需标准")
	}
	plan.Reason = strings.TrimSpace(plan.Reason)
	return plan, nil
}

// 推导与编辑共用内容及验收方式校验，编辑已有标准时保留稳定标识。
func normalizeItems(items []storage.GoalCriterionItem, assignID bool) ([]storage.GoalCriterionItem, error) {
	if len(items) > 20 {
		return nil, fmt.Errorf("目标完成标准过多")
	}
	items = slices.Clone(items)
	seen := make(map[string]bool, len(items))
	for i := range items {
		item := &items[i]
		item.ID = strings.TrimSpace(item.ID)
		if item.ID == "" && assignID {
			item.ID = fmt.Sprintf("criterion-%d", i+1)
		}
		if err := normalizeItem(item); err != nil {
			return nil, err
		}
		if seen[item.ID] {
			return nil, fmt.Errorf("重复目标标准 ID %q", item.ID)
		}
		seen[item.ID] = true
	}
	return items, nil
}

func normalizeItem(item *storage.GoalCriterionItem) error {
	item.Text = strings.TrimSpace(item.Text)
	if item.ID == "" || item.Text == "" || len(item.Text) > 1000 {
		return fmt.Errorf("目标完成标准无效")
	}
	if item.Status == "" {
		item.Status = "pending"
	}
	if !validVerification(item.Verification) {
		return fmt.Errorf("无效验收方式 %q", item.Verification)
	}
	if !validCriterionPlanStatus(item.Status) {
		return fmt.Errorf("无效目标标准状态 %q", item.Status)
	}
	return nil
}

const criterionOutputInstruction = `
## 目标完成标准输出
只输出一个 JSON 对象，不要输出 Markdown 代码围栏或额外文字。字段必须为：
{
  "items": [{"id": "criterion-1", "text": "可客观验收的完成标准", "required": true, "verification":"auto"}],
  "source": "agent",
  "decision": "start | confirm | clarify",
  "reason": "决策理由"
}
verification 可选 auto（自动验证）、artifact（文件或产物）、semantic（基于证据评估内容）、manual（只能由人确认的主观标准）。将交付与人工满意度拆为不同项，纯主观标准使用 manual。至少给出一项必需标准。
纯问答、解释、总结、写作等以最终回答为交付的目标，必需标准使用 manual，由用户核验回答；只有存在可持久化交付物或验证结果时才使用 auto、artifact 或 semantic。未指定 verification 时默认 manual。
明确且低风险目标使用 start；需要用户确认风险或验收口径时使用 confirm；目标本身模糊时使用 clarify。
`

type criterionPlanPayload struct {
	Items []struct {
		ID           string `json:"id"`
		Text         string `json:"text"`
		Required     *bool  `json:"required"`
		Verification string `json:"verification"`
	} `json:"items"`
	Source   string `json:"source"`
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
}

func parseCriterionPlan(raw string) (CriterionPlan, error) {
	var payload criterionPlanPayload
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &payload); err != nil {
		return CriterionPlan{}, fmt.Errorf("解析目标完成标准失败: %w", err)
	}
	decision := CriterionDecision(payload.Decision)
	if payload.Source == "" {
		return CriterionPlan{}, fmt.Errorf("缺少目标标准来源")
	}
	items := make([]storage.GoalCriterionItem, 0, len(payload.Items))
	for _, item := range payload.Items {
		required := item.Required == nil || *item.Required
		verification := item.Verification
		if verification == "" {
			verification = "manual"
		}
		items = append(items, storage.GoalCriterionItem{ID: item.ID, Text: item.Text, Required: required, Verification: verification})
	}
	return normalizeCriterionPlan(CriterionPlan{Items: items, Source: payload.Source, Decision: decision, Reason: payload.Reason})
}

func (g *GoalEngine) planCriteria(ctx context.Context, conversationID, objective string, execution goalExecution) (CriterionPlan, error) {
	conversation, err := g.engine.convRepo.Get(ctx, conversationID)
	if err != nil {
		return CriterionPlan{}, err
	}
	preset := *execution.Preset
	preset.ID = "goal-criteria"
	preset.PermissionMode = tools.PermStrict
	preset.Tools = plan.ReadOnlyWhitelist(preset.Tools)
	if !strings.Contains(preset.SystemPrompt, criterionOutputInstruction) {
		preset.SystemPrompt += criterionOutputInstruction
	}
	options := RunOptions{PinModel: true, Source: storage.RunSourceGoalCriteria}
	if conversation.WorkspaceMode == storage.WorkspaceBound && strings.TrimSpace(conversation.WorkspacePath) != "" {
		options.PlanMode = true
	} else {
		preset.Tools = nil
	}
	prompt := "请为以下目标推导可客观验收的完成标准，并决定是直接启动、需要确认还是需要澄清：\n" + objective
	_, _, done, err := g.engine.RunWithPresetAndOptions(ctx, conversationID, prompt, execution.ModelRef, &preset, options)
	if err != nil {
		return CriterionPlan{}, err
	}
	result := <-done
	if result.Err != nil {
		return CriterionPlan{}, result.PublicError()
	}
	if result.Status != storage.StatusDone {
		return CriterionPlan{}, fmt.Errorf("目标标准规划未完成: %s", result.Status)
	}
	planned, err := parseCriterionPlan(result.Text)
	if err != nil {
		return CriterionPlan{}, err
	}
	planned.Source = "agent"
	return planned, nil
}
