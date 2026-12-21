package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"slices"
	"strings"

	"walle-agent/internal/provider"
	"walle-agent/internal/storage"

	"github.com/cloudwego/eino/schema"
)

// EvidenceSnapshot 是某一标准修订可引用的事实证据集合。
type EvidenceSnapshot struct {
	Evidence []storage.GoalEvidence
	Revision int64
}

// JudgeInput 是逐项验收模型的完整输入。
type JudgeInput struct {
	Objective  string
	Criteria   []storage.GoalCriterionItem
	Evidence   EvidenceSnapshot
	LastOutput string
}

// JudgedCriterion 是模型对单个标准项的验收建议。
type JudgedCriterion = storage.GoalJudgedItem

// JudgeResult 是逐项验收建议及总体决策。
type JudgeResult struct {
	Decision string            `json:"decision"`
	Items    []JudgedCriterion `json:"items"`
	Reason   string            `json:"reason"`
}

// GoalJudge 对目标标准进行证据化验收。
type GoalJudge interface {
	Judge(ctx context.Context, input JudgeInput) (JudgeResult, error)
}

// EvidenceCollector 从业务记录收集证据，不读取诊断轨迹。
type EvidenceCollector interface {
	Collect(ctx context.Context, goalID string, criterionRevision int64, runID string) (EvidenceSnapshot, error)
}

type criterionJudgeModel interface {
	Judge(ctx context.Context, input JudgeInput) (JudgeResult, error)
}

// EvidenceJudge 校验模型引用，只允许当前快照中的真实证据满足标准。
type EvidenceJudge struct {
	collector EvidenceCollector
	model     criterionJudgeModel
}

// Judge 执行逐项验收并拒绝自述完成。
func (j *EvidenceJudge) Judge(ctx context.Context, input JudgeInput) (JudgeResult, error) {
	result, err := j.model.Judge(ctx, input)
	if err != nil {
		return JudgeResult{}, err
	}
	if result.Decision != "continue" && result.Decision != "awaiting_review" {
		return JudgeResult{}, fmt.Errorf("无效目标验收决策 %q", result.Decision)
	}
	criteria := make(map[string]storage.GoalCriterionItem, len(input.Criteria))
	for _, criterion := range input.Criteria {
		criteria[criterion.ID] = criterion
	}
	if len(criteria) == 0 {
		return JudgeResult{}, fmt.Errorf("目标验收至少需要一项完成标准")
	}
	var criterionRevision int64
	if len(input.Criteria) > 0 {
		criterionRevision = input.Criteria[0].CriterionRevision
	}
	evidence := make(map[string]storage.GoalEvidence, len(input.Evidence.Evidence))
	for _, item := range input.Evidence.Evidence {
		evidence[item.ID] = item
	}
	judged := make(map[string]JudgedCriterion, len(result.Items))
	for _, item := range result.Items {
		if _, ok := criteria[item.ID]; !ok {
			return JudgeResult{}, fmt.Errorf("验收结果包含未知标准 %q", item.ID)
		}
		if item.Status != "pending" && item.Status != "satisfied" && item.Status != "unknown" {
			return JudgeResult{}, fmt.Errorf("验收结果包含无效状态 %q", item.Status)
		}
		if _, duplicate := judged[item.ID]; duplicate {
			return JudgeResult{}, fmt.Errorf("重复验收项 %q", item.ID)
		}
		item = verifyCriterion(item, criteria[item.ID], criterionRevision, evidence)
		judged[item.ID] = item
	}
	items := make([]JudgedCriterion, 0, len(input.Criteria))
	allRequiredReady := true
	for _, criterion := range input.Criteria {
		item, ok := judged[criterion.ID]
		if !ok {
			item = JudgedCriterion{ID: criterion.ID, Status: "unknown", Reason: "模型未返回该项验收结果"}
		}
		if criterion.Required && !readyForReview(criterion, item, ok) {
			allRequiredReady = false
		}
		items = append(items, item)
	}
	result.Items = items
	if !allRequiredReady {
		result.Decision = "continue"
	} else {
		// 逐项结果已满足验收准入时，以领域规则收敛总体决策，避免模型返回矛盾的 continue 导致空跑。
		result.Decision = "awaiting_review"
	}
	result.Reason = strings.TrimSpace(result.Reason)
	return result, nil
}

// 只有明确指定人工验收的标准可在缺少自动证据时提交用户核验。
func readyForReview(c storage.GoalCriterionItem, item JudgedCriterion, reported bool) bool {
	return reported && (item.Status == "satisfied" || c.Verification == "manual" && item.Status == "unknown")
}

func verifyCriterion(item JudgedCriterion, c storage.GoalCriterionItem, revision int64, evidence map[string]storage.GoalEvidence) JudgedCriterion {
	valid := criterionReferences(item, c, revision, evidence)
	item.EvidenceRefs = valid
	item.Reason = truncateStr(strings.TrimSpace(item.Reason), 1000)
	if c.Verification == "manual" && item.Status != "pending" {
		item.Status = "unknown"
	} else if item.Status == "satisfied" && len(valid) == 0 {
		item.Status = "unknown"
		item.Reason = "缺少可核实的完成证据"
	}
	return item
}

func criterionReferences(item JudgedCriterion, c storage.GoalCriterionItem, revision int64, evidence map[string]storage.GoalEvidence) []string {
	valid := make([]string, 0, len(item.EvidenceRefs))
	for _, id := range item.EvidenceRefs {
		proof, ok := evidence[id]
		if ok && matchesEvidence(proof, c, revision) && (item.Status != "satisfied" || supportsCompletion(proof)) {
			valid = append(valid, id)
		}
	}
	return valid
}

// 失败记录可用于解释差距，但不能作为通过证据。旧证据可能只有引用 ID。
func supportsCompletion(proof storage.GoalEvidence) bool {
	_, state, hasState := strings.Cut(proof.RefID, ":")
	if !hasState {
		return true
	}
	switch proof.Kind {
	case "run_verification":
		return state == storage.ValidationPassed
	case "work_item":
		return state == storage.WorkItemCompleted
	default:
		return true
	}
}

func matchesEvidence(proof storage.GoalEvidence, c storage.GoalCriterionItem, revision int64) bool {
	if revision != 0 && proof.CriterionRevision != 0 && proof.CriterionRevision != revision {
		return false
	}
	if proof.CriterionID != "" && proof.CriterionID != c.ID {
		return false
	}
	if c.Verification == "artifact" {
		return proof.Kind == "artifact" || proof.Kind == "file"
	}
	return true
}

type criterionJudgeModelFunc func(context.Context, JudgeInput) (JudgeResult, error)

func (f criterionJudgeModelFunc) Judge(ctx context.Context, input JudgeInput) (JudgeResult, error) {
	return f(ctx, input)
}

type engineCriterionJudgeModel struct {
	engine   *Engine
	modelRef string
	tokens   *goalTokenBudget
}

func (m *engineCriterionJudgeModel) Judge(ctx context.Context, input JudgeInput) (JudgeResult, error) {
	providerID, modelID, err := ParseModelRef(m.modelRef)
	if err != nil {
		return JudgeResult{}, err
	}
	chatModel, err := m.engine.chatModel(ctx, providerID, modelID)
	if err != nil {
		return JudgeResult{}, err
	}
	limits := m.engine.modelLimits(providerID, modelID)
	prompt, err := judgePrompt(input, limits.threshold(0))
	if err != nil {
		return JudgeResult{}, err
	}
	budgetModel := goalBudgetModel{ToolCallingChatModel: chatModel, budget: m.tokens, limits: limits}
	response, err := budgetModel.Generate(ctx, []*schema.Message{schema.UserMessage(prompt)})
	if err != nil {
		return JudgeResult{}, err
	}
	if response == nil {
		return JudgeResult{}, fmt.Errorf("目标验收模型未返回结果")
	}
	var result JudgeResult
	if err := json.Unmarshal([]byte(strings.TrimSpace(response.Content)), &result); err != nil {
		return JudgeResult{}, fmt.Errorf("解析目标验收结果失败: %w", err)
	}
	return result, nil
}

// 验收请求保留完整目标和标准，证据按新到旧整条纳入，避免截断 JSON 引用。
func judgePrompt(input JudgeInput, limit int) (string, error) {
	const instruction = `你是目标验收 Judge。只能引用输入 evidence 中真实存在的 id；模型自述、诊断轨迹和未验证文本都不能作为证据。
逐项返回 pending、satisfied 或 unknown。只有存在可验证证据的标准才能 satisfied。所有自动可核验的必需标准满足，且剩余必需项仅待人工判断时返回 awaiting_review。Verification 为 manual 的项目在工作交付后返回 unknown，注明需要用户判断的内容，绝不代为确认。尚有工作未做返回 pending 并继续。每项给出下一步所需的具体理由。
只输出 JSON：{"decision":"continue|awaiting_review","items":[{"id":"criterion-1","status":"pending|satisfied|unknown","evidenceRefs":["evidence-id"],"reason":"理由"}],"reason":"总体理由"}
输入：
`
	request := struct {
		Objective  string                      `json:"objective"`
		Criteria   []storage.GoalCriterionItem `json:"criteria"`
		Evidence   []json.RawMessage           `json:"evidence"`
		LastOutput string                      `json:"lastOutput"`
	}{input.Objective, input.Criteria, []json.RawMessage{}, truncateStr(input.LastOutput, min(6000, limit/4))}
	base, err := json.Marshal(request)
	if err != nil {
		return "", err
	}
	remaining := limit - provider.EstimateTextTokens(instruction+string(base))
	evidence := slices.Clone(input.Evidence.Evidence)
	slices.SortStableFunc(evidence, func(a, b storage.GoalEvidence) int { return b.CreatedAt.Compare(a.CreatedAt) })
	for _, item := range evidence {
		data, err := json.Marshal(item)
		if err != nil {
			return "", fmt.Errorf("编码验收证据: %w", err)
		}
		size := provider.EstimateTextTokens(string(data)) + 1
		if size > remaining {
			continue
		}
		request.Evidence = append(request.Evidence, data)
		remaining -= size
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return "", fmt.Errorf("编码验收输入: %w", err)
	}
	return instruction + string(payload), nil
}

type storageEvidenceCollector struct {
	db       *storage.DB
	goals    *storage.GoalRepo
	runs     *storage.RunRepo
	results  *storage.RunResultRepo
	items    *storage.WorkItemRepo
	evidence *storage.GoalEvidenceRepo
}

// NewStorageEvidenceCollector 创建基于真实业务记录的证据采集器。
func NewStorageEvidenceCollector(db *storage.DB) *storageEvidenceCollector {
	goals := storage.NewGoalRepo(db)
	return &storageEvidenceCollector{
		db: db, goals: goals, runs: storage.NewRunRepo(db), results: storage.NewRunResultRepo(db),
		items: storage.NewWorkItemRepo(db), evidence: goals.EvidenceRepo(),
	}
}

// Collect 收集指定 Goal Run 的验证、文件、产物和工作项证据。
func (c *storageEvidenceCollector) Collect(ctx context.Context, goalID string, criterionRevision int64, runID string) (EvidenceSnapshot, error) {
	if goalID == "" || criterionRevision <= 0 || runID == "" {
		return EvidenceSnapshot{}, fmt.Errorf("goal ID, criterion revision and run ID are required")
	}
	goal, err := c.goals.Get(ctx, goalID)
	if err != nil {
		return EvidenceSnapshot{}, err
	}
	if goal.CriterionRevision != criterionRevision {
		return EvidenceSnapshot{}, storage.ErrGoalConflict
	}
	run, err := c.runs.Get(ctx, runID)
	if err != nil {
		return EvidenceSnapshot{}, err
	}
	if run.GoalID != goalID || run.ConversationID != goal.ConversationID || run.Source != storage.RunSourceGoal {
		return EvidenceSnapshot{}, storage.ErrNotFound
	}
	criteria, err := c.evidence.ListCriteria(ctx, goalID, criterionRevision)
	if err != nil {
		return EvidenceSnapshot{}, err
	}
	criterionIDs := make(map[string]struct{}, len(criteria))
	for _, criterion := range criteria {
		criterionIDs[criterion.ID] = struct{}{}
	}
	appendEvidence := func(evidence storage.GoalEvidence) error {
		evidence.GoalID = goalID
		evidence.CriterionRevision = criterionRevision
		evidence.RunID = runID
		return c.evidence.AppendEvidence(ctx, evidence)
	}
	validations, err := c.results.ListValidations(ctx, runID)
	if err != nil {
		return EvidenceSnapshot{}, err
	}
	for _, validation := range validations {
		criterionID := ""
		if _, ok := criterionIDs[validation.ItemID]; ok {
			criterionID = validation.ItemID
		}
		var revision int64
		if validation.FinishedAt != nil {
			revision = validation.FinishedAt.UnixMilli()
		}
		summary := validation.Status
		if validation.Summary != "" {
			summary += ": " + validation.Summary
		}
		if err := appendEvidence(storage.GoalEvidence{
			CriterionID: criterionID, Kind: "run_verification", RefID: validation.ID + ":" + validation.Status,
			Revision: revision, Summary: summary,
		}); err != nil {
			return EvidenceSnapshot{}, err
		}
	}
	files, err := c.results.ListFiles(ctx, runID)
	if err != nil {
		return EvidenceSnapshot{}, err
	}
	for _, file := range files {
		if err := appendEvidence(storage.GoalEvidence{Kind: "file", RefID: file.ID, Summary: file.RelativePath}); err != nil {
			return EvidenceSnapshot{}, err
		}
	}
	artifacts, err := c.results.ListArtifacts(ctx, runID)
	if err != nil {
		return EvidenceSnapshot{}, err
	}
	for _, artifact := range artifacts {
		if err := appendEvidence(storage.GoalEvidence{Kind: "artifact", RefID: artifact.ID, Revision: int64(artifact.Version), Summary: artifact.ArtifactID}); err != nil {
			return EvidenceSnapshot{}, err
		}
	}
	workItems, err := c.items.ListByConversationRun(ctx, goal.ConversationID, runID)
	if err != nil {
		return EvidenceSnapshot{}, err
	}
	for _, item := range workItems {
		if err := appendEvidence(storage.GoalEvidence{Kind: "work_item", RefID: item.ID + ":" + string(item.Status), Summary: item.Subject}); err != nil {
			return EvidenceSnapshot{}, err
		}
	}
	all, err := c.evidence.ListEvidence(ctx, goalID, criterionRevision)
	if err != nil {
		return EvidenceSnapshot{}, err
	}
	return EvidenceSnapshot{Evidence: all, Revision: evidenceSnapshotRevision(all)}, nil
}

func evidenceSnapshotRevision(evidence []storage.GoalEvidence) int64 {
	hash := fnv.New64a()
	for _, item := range evidence {
		fmt.Fprintf(hash, "%s\x00%d\x00%s\n", item.ID, item.Revision, item.Summary)
	}
	return int64(hash.Sum64())
}
