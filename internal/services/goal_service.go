package services

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/lifecycle"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

// GoalDTO 返回给前端的目标信息。
type GoalDTO struct {
	ID             string    `json:"id"`
	ConversationID string    `json:"conversationId"`
	Objective      string    `json:"objective"`
	Criterion      string    `json:"criterion"`
	PresetID       string    `json:"presetId"`
	ModelRef       string    `json:"modelRef"`
	MaxTurns       int       `json:"maxTurns"`
	MaxTokens      int       `json:"maxTokens"`
	MaxDurationMin int       `json:"maxDurationMin"`
	Status         string    `json:"status"`
	Turn           int       `json:"turn"`
	InputTokens    int       `json:"inputTokens"`
	OutputTokens   int       `json:"outputTokens"`
	Detail         string    `json:"detail"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

// StartGoalInput 创建目标的入参。
type StartGoalInput struct {
	ConversationID string `json:"conversationId"`
	Objective      string `json:"objective"`
	Criterion      string `json:"criterion"`
	PresetID       string `json:"presetId"`
	ModelRef       string `json:"modelRef"`
	ApprovalMode   string `json:"approvalMode,omitempty"`
	MaxTurns       int    `json:"maxTurns"`
	MaxTokens      int    `json:"maxTokens"`
	MaxDurationMin int    `json:"maxDurationMin"`
}

// GoalService 目标驱动执行 API。
type GoalService struct {
	goalEngine *agent.GoalEngine
	goalRepo   *storage.GoalRepo
	lifecycle  *lifecycle.Manager
}

// NewGoalService 创建 GoalService。
func NewGoalService(goalEngine *agent.GoalEngine, goalRepo *storage.GoalRepo, managers ...*lifecycle.Manager) *GoalService {
	var manager *lifecycle.Manager
	if len(managers) > 0 {
		manager = managers[0]
	}
	return &GoalService{goalEngine: goalEngine, goalRepo: goalRepo, lifecycle: manager}
}

// Start 创建并启动目标（异步循环）。
func (s *GoalService) Start(in StartGoalInput) (*GoalDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	criterion := strings.TrimSpace(in.Criterion)
	if criterion == "" {
		return nil, errors.New("请填写用于验收的完成标准")
	}
	budget := agent.DefaultGoalBudget()
	if in.MaxTurns > 0 {
		budget.MaxTurns = in.MaxTurns
	}
	if in.MaxTokens > 0 {
		budget.MaxTokens = in.MaxTokens
	}
	if in.MaxDurationMin > int(time.Duration(1<<63-1)/time.Minute) {
		return nil, errors.New("目标时长超过支持范围")
	}
	if in.MaxDurationMin > 0 {
		budget.MaxDurationMs = int64(in.MaxDurationMin) * 60 * 1000
	}
	goal, err := s.goalEngine.StartWithOptions(op.Context, in.ConversationID, in.Objective, criterion, budget,
		agent.GoalOptions{PresetID: in.PresetID, ModelRef: in.ModelRef, ApprovalMode: tools.PermissionMode(in.ApprovalMode)})
	if err != nil {
		return nil, err
	}
	return toGoalDTO(goal), nil
}

// Confirm 在用户核验结果后将待验收目标标为达成。
func (s *GoalService) Confirm(goalID string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	return s.goalEngine.Confirm(op.Context, goalID)
}

// List 返回会话的全部目标（新到旧）。
func (s *GoalService) List(conversationID string) ([]GoalDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	goals, err := s.goalRepo.ListByConversation(op.Context, conversationID)
	if err != nil {
		return nil, err
	}
	out := make([]GoalDTO, 0, len(goals))
	for i := range goals {
		out = append(out, *toGoalDTO(&goals[i]))
	}
	return out, nil
}

// Pause 暂停目标。
func (s *GoalService) Pause(goalID string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	return s.goalEngine.Pause(op.Context, goalID)
}

// Resume 恢复目标。
func (s *GoalService) Resume(goalID string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	return s.goalEngine.Resume(op.Context, goalID)
}

// Cancel 取消目标。
func (s *GoalService) Cancel(goalID string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	return s.goalEngine.Cancel(op.Context, goalID)
}

// toGoalDTO 转换并解析进度 JSON。
func toGoalDTO(g *storage.Goal) *GoalDTO {
	budget := agent.DecodeGoalBudget(g.BudgetJSON)
	dto := &GoalDTO{
		ID:             g.ID,
		ConversationID: g.ConversationID,
		Objective:      g.Objective,
		Criterion:      g.Criterion,
		MaxTurns:       budget.MaxTurns,
		MaxTokens:      budget.MaxTokens,
		MaxDurationMin: int(budget.MaxDurationMs / 60000),
		Status:         g.Status,
		CreatedAt:      g.CreatedAt,
		UpdatedAt:      g.UpdatedAt,
	}
	var execution struct {
		ModelRef string              `json:"modelRef"`
		Preset   struct{ ID string } `json:"preset"`
	}
	if json.Unmarshal([]byte(g.ExecutionJSON), &execution) == nil {
		dto.ModelRef = execution.ModelRef
		dto.PresetID = execution.Preset.ID
	}
	var progress struct {
		Turn         int    `json:"turn"`
		InputTokens  int    `json:"inputTokens"`
		OutputTokens int    `json:"outputTokens"`
		Detail       string `json:"detail"`
	}
	json.Unmarshal([]byte(g.ProgressJSON), &progress)
	dto.Turn = progress.Turn
	dto.InputTokens = progress.InputTokens
	dto.OutputTokens = progress.OutputTokens
	dto.Detail = progress.Detail
	return dto
}
