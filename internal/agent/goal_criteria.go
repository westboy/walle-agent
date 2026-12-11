package agent

import (
	"context"
	"encoding/json"
	"fmt"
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

func validCriterionPlanStatus(status string) bool {
	return status == "pending" || status == "satisfied" || status == "unknown"
}

func normalizeCriterionPlan(plan CriterionPlan) (CriterionPlan, error) {
	if plan.Decision != CriterionDecisionStart && plan.Decision != CriterionDecisionConfirm && plan.Decision != CriterionDecisionClarify {
		return CriterionPlan{}, fmt.Errorf("未知目标标准决策 %q", plan.Decision)
	}
	if plan.Source == "" {
		plan.Source = "agent"
	}
	if plan.Source != "user" && plan.Source != "agent" && plan.Source != "mixed" {
		return CriterionPlan{}, fmt.Errorf("未知目标标准来源 %q", plan.Source)
	}
	if len(plan.Items) > 20 {
		return CriterionPlan{}, fmt.Errorf("目标完成标准过多")
	}
	seen := make(map[string]struct{}, len(plan.Items))
	for index := range plan.Items {
		item := &plan.Items[index]
		item.Text = strings.TrimSpace(item.Text)
		if item.Text == "" || len(item.Text) > 1000 {
			return CriterionPlan{}, fmt.Errorf("目标完成标准文本无效")
		}
		if item.ID == "" {
			item.ID = fmt.Sprintf("criterion-%d", index+1)
		}
		if _, ok := seen[item.ID]; ok {
			return CriterionPlan{}, fmt.Errorf("重复目标标准 ID %q", item.ID)
		}
		seen[item.ID] = struct{}{}
		if item.Status == "" {
			item.Status = "pending"
		}
		if !validCriterionPlanStatus(item.Status) {
			return CriterionPlan{}, fmt.Errorf("无效目标标准状态 %q", item.Status)
		}
	}
	if plan.Decision == CriterionDecisionStart && len(plan.Items) == 0 {
		return CriterionPlan{}, fmt.Errorf("直接启动目标至少需要一项完成标准")
	}
	plan.Reason = strings.TrimSpace(plan.Reason)
	return plan, nil
}

const criterionOutputInstruction = `
## 目标完成标准输出
只输出一个 JSON 对象，不要输出 Markdown 代码围栏或额外文字。字段必须为：
{
  "items": [{"id": "criterion-1", "text": "可客观验收的完成标准", "required": true}],
  "source": "agent",
  "decision": "start | confirm | clarify",
  "reason": "决策理由"
}
明确且低风险目标使用 start；需要用户确认风险或验收口径时使用 confirm；目标本身模糊时使用 clarify。
`

type criterionPlanPayload struct {
	Items []struct {
		ID       string `json:"id"`
		Text     string `json:"text"`
		Required *bool  `json:"required"`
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
	if decision != CriterionDecisionStart && decision != CriterionDecisionConfirm && decision != CriterionDecisionClarify {
		return CriterionPlan{}, fmt.Errorf("未知目标标准决策 %q", payload.Decision)
	}
	if payload.Source != "user" && payload.Source != "agent" && payload.Source != "mixed" {
		return CriterionPlan{}, fmt.Errorf("未知目标标准来源 %q", payload.Source)
	}
	if len(payload.Items) > 20 {
		return CriterionPlan{}, fmt.Errorf("目标完成标准过多")
	}
	items := make([]storage.GoalCriterionItem, 0, len(payload.Items))
	seen := make(map[string]struct{}, len(payload.Items))
	for index, item := range payload.Items {
		text := strings.TrimSpace(item.Text)
		if text == "" || len(text) > 1000 {
			return CriterionPlan{}, fmt.Errorf("目标完成标准文本无效")
		}
		id := strings.TrimSpace(item.ID)
		if id == "" {
			id = fmt.Sprintf("criterion-%d", index+1)
		}
		if _, ok := seen[id]; ok {
			return CriterionPlan{}, fmt.Errorf("重复目标标准 ID %q", id)
		}
		seen[id] = struct{}{}
		required := true
		if item.Required != nil {
			required = *item.Required
		}
		items = append(items, storage.GoalCriterionItem{ID: id, Text: text, Required: required, Status: "pending"})
	}
	if decision == CriterionDecisionStart && len(items) == 0 {
		return CriterionPlan{}, fmt.Errorf("直接启动目标至少需要一项完成标准")
	}
	return CriterionPlan{Items: items, Source: payload.Source, Decision: decision, Reason: strings.TrimSpace(payload.Reason)}, nil
}

func (g *GoalEngine) planCriteria(ctx context.Context, conversationID, objective string, execution goalExecution) (CriterionPlan, error) {
	conversation, err := g.engine.convRepo.Get(ctx, conversationID)
	if err != nil {
		return CriterionPlan{}, err
	}
	preset := *execution.Preset
	preset.ID = "goal-criteria"
	preset.MaxIterations = 1
	preset.PermissionMode = tools.PermStrict
	preset.Tools = plan.ReadOnlyWhitelist(preset.Tools)
	if !strings.Contains(preset.SystemPrompt, criterionOutputInstruction) {
		preset.SystemPrompt += criterionOutputInstruction
	}
	options := RunOptions{PinModel: true, Source: storage.RunSourcePlanGeneration}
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
		return CriterionPlan{}, result.Err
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
