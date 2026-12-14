package services

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/lifecycle"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

// GoalDTO 返回给前端的目标信息。
type GoalDTO struct {
	AllowedActions           []string           `json:"allowedActions"`
	ID                       string             `json:"id"`
	ConversationID           string             `json:"conversationId"`
	Objective                string             `json:"objective"`
	Criterion                string             `json:"criterion"`
	Criteria                 []GoalCriterionDTO `json:"criteria"`
	CriterionRevision        int64              `json:"criterionRevision"`
	CriterionSource          string             `json:"criterionSource"`
	CriterionConfirmedByUser bool               `json:"criterionConfirmedByUser"`
	ExecutionRevision        int64              `json:"executionRevision"`
	SchemaVersion            int                `json:"schemaVersion"`
	StopReason               string             `json:"stopReason"`
	Revision                 int64              `json:"revision"`
	ActiveDurationMs         int64              `json:"activeDurationMs"`
	MaxActiveDurationMin     int                `json:"maxActiveDurationMin,omitempty"`
	JudgeDecision            string             `json:"judgeDecision"`
	JudgeReason              string             `json:"judgeReason"`
	PresetID                 string             `json:"presetId"`
	ModelRef                 string             `json:"modelRef"`
	MaxTurns                 int                `json:"maxTurns"`
	MaxTokens                int                `json:"maxTokens"`
	MaxDurationMin           int                `json:"maxDurationMin"`
	Status                   string             `json:"status"`
	Turn                     int                `json:"turn"`
	InputTokens              int                `json:"inputTokens"`
	OutputTokens             int                `json:"outputTokens"`
	Detail                   string             `json:"detail"`
	CreatedAt                time.Time          `json:"createdAt"`
	UpdatedAt                time.Time          `json:"updatedAt"`
}

// GoalCriterionDTO 返回单个标准项及其证据。
type GoalCriterionDTO struct {
	Verification string            `json:"verification"`
	Reason       string            `json:"reason"`
	ID           string            `json:"id"`
	Text         string            `json:"text"`
	Required     bool              `json:"required"`
	Status       string            `json:"status"`
	Evidence     []GoalEvidenceDTO `json:"evidence"`
}

// GoalEvidenceDTO 返回可追溯的业务证据引用。
type GoalEvidenceDTO struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	RefID    string `json:"refId"`
	RunID    string `json:"runId"`
	Revision int64  `json:"revision"`
	Summary  string `json:"summary"`
}

// StartGoalInput 创建目标的入参。
type StartGoalInput struct {
	ConversationID       string `json:"conversationId"`
	RequestID            string `json:"requestId"`
	Objective            string `json:"objective"`
	Criterion            string `json:"criterion"`
	PresetID             string `json:"presetId"`
	ModelRef             string `json:"modelRef"`
	ApprovalMode         string `json:"approvalMode,omitempty"`
	MaxTurns             int    `json:"maxTurns"`
	MaxTokens            int    `json:"maxTokens"`
	MaxDurationMin       int    `json:"maxDurationMin"`
	MaxActiveDurationMin int    `json:"maxActiveDurationMin,omitempty"`
}

// ErrGoalConflict 表示目标修订已被其他请求更新。
var ErrGoalConflict = storage.ErrGoalConflict

// GoalBudgetInput 是目标执行预算的可编辑投影。
type GoalBudgetInput struct {
	MaxTurns             int `json:"maxTurns"`
	MaxTokens            int `json:"maxTokens"`
	MaxDurationMin       int `json:"maxDurationMin"`
	MaxActiveDurationMin int `json:"maxActiveDurationMin,omitempty"`
}

// GoalService 目标驱动执行 API。
type GoalService struct {
	goalEngine *agent.GoalEngine
	goalRepo   *storage.GoalRepo
	lifecycle  *lifecycle.Manager
	admission  *goalAdmissionDeps
}

// NewGoalService 创建 GoalService。
func NewGoalService(goalEngine *agent.GoalEngine, goalRepo *storage.GoalRepo, managers ...*lifecycle.Manager) *GoalService {
	var manager *lifecycle.Manager
	if len(managers) > 0 {
		manager = managers[0]
	}
	return &GoalService{goalEngine: goalEngine, goalRepo: goalRepo, lifecycle: manager}
}

// Start 创建并启动目标（异步循环）；同一会话的 requestID 重复提交返回同一目标。
func (s *GoalService) Start(in StartGoalInput) (*GoalDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	conversationID := strings.TrimSpace(in.ConversationID)
	requestID := strings.TrimSpace(in.RequestID)
	if conversationID == "" || requestID == "" {
		return nil, errors.New("对话 ID 和请求 ID 不能为空")
	}
	if existing, err := s.goalRepo.GetByRequest(op.Context, conversationID, requestID); err == nil {
		return s.loadGoalDTO(op.Context, existing)
	} else if !errors.Is(err, storage.ErrNotFound) {
		return nil, err
	}
	criterion := strings.TrimSpace(in.Criterion)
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
	if in.MaxActiveDurationMin < 0 || in.MaxActiveDurationMin > int(time.Duration(1<<63-1)/time.Minute) {
		return nil, errors.New("目标活动时长超过支持范围")
	}
	activeMinutes := in.MaxActiveDurationMin
	if activeMinutes == 0 {
		activeMinutes = 30
	}
	budget.MaxActiveDurationMs = int64(activeMinutes) * 60 * 1000
	options := agent.GoalOptions{PresetID: in.PresetID, ModelRef: in.ModelRef, ApprovalMode: tools.PermissionMode(in.ApprovalMode), RequestID: requestID}
	var snapshot *agent.GoalExecutionSnapshot
	if s.admission != nil {
		snapshot, err = s.snapshotForStart(op.Context, conversationID, options)
		if err != nil {
			return nil, err
		}
		options.ExecutionSnapshot = snapshot
	}
	goal, err := s.goalEngine.StartWithOptions(op.Context, conversationID, in.Objective, criterion, budget, options)
	if err != nil {
		if existing, lookupErr := s.goalRepo.GetByRequest(op.Context, conversationID, requestID); lookupErr == nil {
			return s.loadGoalDTO(op.Context, existing)
		}
		return nil, err
	}
	return s.loadGoalDTO(op.Context, goal)
}

// Confirm 在用户核验结果后将待验收目标标为达成。
func (s *GoalService) Confirm(conversationID, goalID string, expectedRevision int64) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	goal, err := s.authorizeGoal(op.Context, conversationID, goalID)
	if err != nil {
		return err
	}
	if goal.Revision != expectedRevision {
		return ErrGoalConflict
	}
	return s.goalEngine.Confirm(op.Context, goalID, expectedRevision)
}

// ConfirmCriterion 在修订匹配时确认一个未知标准项并持久化用户证据。
func (s *GoalService) ConfirmCriterion(conversationID, goalID, itemID string, expectedRevision int64) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	goal, err := s.authorizeGoal(op.Context, conversationID, goalID)
	if err != nil {
		return err
	}
	if goal.Revision != expectedRevision {
		return ErrGoalConflict
	}
	return s.goalEngine.ConfirmCriterion(op.Context, goal, itemID)
}

// ConfirmCriteria 确认当前候选标准并保持暂停。
func (s *GoalService) ConfirmCriteria(conversationID, goalID string, expectedRevision int64) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	goal, err := s.authorizeGoal(op.Context, conversationID, goalID)
	if err != nil {
		return err
	}
	if goal.Revision != expectedRevision {
		return ErrGoalConflict
	}
	return s.goalEngine.ConfirmCriteria(op.Context, goal, expectedRevision)
}

// UpdateObjective 保存澄清后的目标并产生新的待确认标准修订。
func (s *GoalService) UpdateObjective(conversationID, goalID string, expectedRevision int64, objective string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	goal, err := s.authorizeGoal(op.Context, conversationID, goalID)
	if err != nil {
		return err
	}
	if goal.Revision != expectedRevision {
		return ErrGoalConflict
	}
	return s.goalEngine.UpdateObjective(op.Context, goal, expectedRevision, objective)
}

// UpdateCriteria 发布新的用户标准修订并暂停目标。
func (s *GoalService) UpdateCriteria(conversationID, goalID string, expectedRevision int64, items []GoalCriterionDTO) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	goal, err := s.authorizeGoal(op.Context, conversationID, goalID)
	if err != nil {
		return err
	}
	if goal.Revision != expectedRevision {
		return ErrGoalConflict
	}
	criteria := make([]storage.GoalCriterionItem, 0, len(items))
	for _, item := range items {
		criteria = append(criteria, storage.GoalCriterionItem{ID: item.ID, Text: item.Text, Required: item.Required, Status: item.Status, Verification: item.Verification})
	}
	return s.goalEngine.UpdateCriteria(op.Context, goal, expectedRevision, criteria)
}

// UpdateBudget 发布新的执行预算修订并暂停目标。
func (s *GoalService) UpdateBudget(conversationID, goalID string, expectedRevision int64, input GoalBudgetInput) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	goal, err := s.authorizeGoal(op.Context, conversationID, goalID)
	if err != nil {
		return err
	}
	if goal.Revision != expectedRevision {
		return ErrGoalConflict
	}
	if input.MaxTurns <= 0 || input.MaxTokens <= 0 || input.MaxActiveDurationMin <= 0 || input.MaxActiveDurationMin > int(time.Duration(1<<63-1)/time.Minute) {
		return ErrGoalConflict
	}
	budget := agent.DecodeGoalBudget(goal.BudgetJSON)
	budget.MaxTurns = input.MaxTurns
	budget.MaxTokens = input.MaxTokens
	budget.MaxActiveDurationMs = int64(input.MaxActiveDurationMin) * 60000
	return s.goalEngine.UpdateBudget(op.Context, goal, expectedRevision, budget)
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
		dto, err := s.loadGoalDTO(op.Context, &goals[i])
		if err != nil {
			return nil, err
		}
		out = append(out, *dto)
	}
	return out, nil
}

// Pause 暂停目标。
func (s *GoalService) Pause(conversationID, goalID string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	if _, err := s.authorizeGoal(op.Context, conversationID, goalID); err != nil {
		return err
	}
	return s.goalEngine.Pause(op.Context, goalID)
}

// Resume 恢复目标。
func (s *GoalService) Resume(conversationID, goalID string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	goal, err := s.authorizeGoal(op.Context, conversationID, goalID)
	if err != nil {
		return err
	}
	if err := agent.CheckGoalResume(goal); err != nil {
		return err
	}
	if goal.SchemaVersion == 2 && s.admission != nil {
		if _, err := s.resumeAdmission(op.Context, goal); err != nil {
			reason := "permission_changed"
			var admissionErr *GoalAdmissionError
			if errors.As(err, &admissionErr) {
				reason = admissionErr.Reason
			}
			_ = s.goalEngine.BlockGoal(op.Context, goal, reason, err.Error())
			return err
		}
	}
	return s.goalEngine.Resume(op.Context, goalID, goal.Revision)
}

// Cancel 取消目标。
func (s *GoalService) Cancel(conversationID, goalID string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	if _, err := s.authorizeGoal(op.Context, conversationID, goalID); err != nil {
		return err
	}
	return s.goalEngine.Cancel(op.Context, goalID)
}

// authorizeGoal 在所有目标操作入口校验会话与目标归属。
func (s *GoalService) authorizeGoal(ctx context.Context, conversationID, goalID string) (*storage.Goal, error) {
	if conversationID == "" || goalID == "" {
		return nil, storage.ErrNotFound
	}
	return s.goalRepo.GetOwned(ctx, conversationID, goalID)
}

func (s *GoalService) loadGoalDTO(ctx context.Context, goal *storage.Goal) (*GoalDTO, error) {
	dto := toGoalDTO(goal)
	if goal.SchemaVersion < 2 {
		return dto, nil
	}
	repo := s.goalRepo.EvidenceRepo()
	set, err := repo.GetCriterionSet(ctx, goal.ID, goal.CriterionRevision)
	if errors.Is(err, storage.ErrNotFound) {
		return dto, nil
	}
	if err != nil {
		return nil, err
	}
	evidence, err := repo.ListEvidence(ctx, goal.ID, goal.CriterionRevision)
	if err != nil {
		return nil, err
	}
	judgment, err := repo.LatestJudgment(ctx, goal.ID, goal.CriterionRevision)
	if err != nil {
		return nil, err
	}
	if judgment != nil {
		dto.JudgeDecision = judgment.Decision
		dto.JudgeReason = judgment.Reason
	}
	dto.AllowedActions = agent.GoalActions(goal, set.Items)
	dto.CriterionSource = set.Source
	dto.CriterionConfirmedByUser = set.ConfirmedByUser
	dto.Criteria = projectGoalCriteria(set.Items, evidence, judgment)
	return dto, nil
}

// toGoalDTO 转换并解析进度 JSON。
func projectGoalCriteria(items []storage.GoalCriterionItem, evidence []storage.GoalEvidence, judgment *storage.GoalJudgment) []GoalCriterionDTO {
	byID := make(map[string]storage.GoalJudgedItem)
	if judgment != nil {
		for _, j := range judgment.Items {
			byID[j.ID] = j
		}
	}
	out := make([]GoalCriterionDTO, 0, len(items))
	for _, item := range items {
		j := byID[item.ID]
		out = append(out, GoalCriterionDTO{ID: item.ID, Text: item.Text, Required: item.Required, Status: item.Status, Verification: item.Verification, Reason: j.Reason, Evidence: criterionEvidence(item.ID, j.EvidenceRefs, evidence)})
	}
	return out
}

func criterionEvidence(id string, refs []string, all []storage.GoalEvidence) []GoalEvidenceDTO {
	out := make([]GoalEvidenceDTO, 0)
	for _, proof := range all {
		linked := proof.CriterionID == id
		if !linked && !(proof.CriterionID == "" && slices.Contains(refs, proof.ID)) {
			continue
		}
		if len(refs) > 0 && proof.Kind != "user_confirmation" && !slices.Contains(refs, proof.ID) {
			continue
		}
		out = append(out, GoalEvidenceDTO{ID: proof.ID, Kind: proof.Kind, RefID: proof.RefID, RunID: proof.RunID, Revision: proof.Revision, Summary: proof.Summary})
	}
	return out
}

func toGoalDTO(g *storage.Goal) *GoalDTO {
	budget := agent.DecodeGoalBudget(g.BudgetJSON)
	dto := &GoalDTO{
		AllowedActions:           agent.GoalActions(g, nil),
		ID:                       g.ID,
		ConversationID:           g.ConversationID,
		Objective:                g.Objective,
		Criterion:                g.Criterion,
		Criteria:                 make([]GoalCriterionDTO, 0),
		CriterionRevision:        g.CriterionRevision,
		CriterionSource:          "agent",
		CriterionConfirmedByUser: false,
		ExecutionRevision:        g.ExecutionRevision,
		SchemaVersion:            g.SchemaVersion,
		StopReason:               g.StopReason,
		Revision:                 g.Revision,
		ActiveDurationMs:         g.ActiveDurationMs,
		MaxActiveDurationMin:     int(budget.MaxActiveDurationMs / 60000),
		MaxTurns:                 budget.MaxTurns,
		MaxTokens:                budget.MaxTokens,
		MaxDurationMin:           int(budget.MaxDurationMs / 60000),
		Status:                   g.Status,
		CreatedAt:                g.CreatedAt,
		UpdatedAt:                g.UpdatedAt,
	}
	if strings.TrimSpace(g.Criterion) != "" {
		dto.CriterionSource = "user"
		dto.CriterionConfirmedByUser = true
		dto.Criteria = append(dto.Criteria, GoalCriterionDTO{
			ID: "legacy-criterion", Text: g.Criterion, Required: true, Status: "pending", Evidence: make([]GoalEvidenceDTO, 0),
		})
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
