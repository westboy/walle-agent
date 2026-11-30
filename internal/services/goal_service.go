package services

import (
	"context"
	"encoding/json"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/storage"
)

// GoalDTO 返回给前端的目标信息。
type GoalDTO struct {
	ID             string    `json:"id"`
	ConversationID string    `json:"conversationId"`
	Objective      string    `json:"objective"`
	Criterion      string    `json:"criterion"`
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
	MaxTurns       int    `json:"maxTurns"`
	MaxTokens      int    `json:"maxTokens"`
	MaxDurationMin int    `json:"maxDurationMin"`
}

// GoalService 目标驱动执行 API。
type GoalService struct {
	goalEngine *agent.GoalEngine
	goalRepo   *storage.GoalRepo
}

// NewGoalService 创建 GoalService。
func NewGoalService(goalEngine *agent.GoalEngine, goalRepo *storage.GoalRepo) *GoalService {
	return &GoalService{goalEngine: goalEngine, goalRepo: goalRepo}
}

// Start 创建并启动目标（异步循环）。
func (s *GoalService) Start(in StartGoalInput) (*GoalDTO, error) {
	budget := agent.DefaultGoalBudget()
	if in.MaxTurns > 0 {
		budget.MaxTurns = in.MaxTurns
	}
	if in.MaxTokens > 0 {
		budget.MaxTokens = in.MaxTokens
	}
	if in.MaxDurationMin > 0 {
		budget.MaxDurationMs = int64(in.MaxDurationMin) * 60 * 1000
	}
	goal, err := s.goalEngine.Start(context.Background(), in.ConversationID, in.Objective, in.Criterion, budget)
	if err != nil {
		return nil, err
	}
	return toGoalDTO(goal), nil
}

// List 返回会话的全部目标（新到旧）。
func (s *GoalService) List(conversationID string) ([]GoalDTO, error) {
	goals, err := s.goalRepo.ListByConversation(context.Background(), conversationID)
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
	return s.goalEngine.Pause(context.Background(), goalID)
}

// Resume 恢复目标。
func (s *GoalService) Resume(goalID string) error {
	return s.goalEngine.Resume(context.Background(), goalID)
}

// Cancel 取消目标。
func (s *GoalService) Cancel(goalID string) error {
	return s.goalEngine.Cancel(context.Background(), goalID)
}

// toGoalDTO 转换并解析进度 JSON。
func toGoalDTO(g *storage.Goal) *GoalDTO {
	dto := &GoalDTO{
		ID:             g.ID,
		ConversationID: g.ConversationID,
		Objective:      g.Objective,
		Criterion:      g.Criterion,
		Status:         g.Status,
		CreatedAt:      g.CreatedAt,
		UpdatedAt:      g.UpdatedAt,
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
