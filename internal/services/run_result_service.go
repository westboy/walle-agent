package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/gitdiff"
	"walle-agent/internal/lifecycle"
	"walle-agent/internal/plan"
	"walle-agent/internal/storage"
	"walle-agent/internal/trajectory"
	"walle-agent/internal/workspace"

	"go.uber.org/zap"
)

// RunDetailDTO 是某个来源 Run 的持久业务结果。
type RunDetailDTO struct {
	RunID               string             `json:"runId"`
	ConversationID      string             `json:"conversationId"`
	Source              string             `json:"source"`
	Status              string             `json:"status"`
	PlanID              string             `json:"planId"`
	PlanVersion         int                `json:"planVersion"`
	FailurePhase        string             `json:"failurePhase"`
	FailureReason       string             `json:"failureReason"`
	FailureCode         string             `json:"failureCode"`
	CreatedAt           string             `json:"createdAt"`
	ClaimedAt           *string            `json:"claimedAt,omitempty"`
	FinishedAt          *string            `json:"finishedAt,omitempty"`
	Validations         []RunValidationDTO `json:"validations"`
	Files               []RunFileDTO       `json:"files"`
	Artifacts           []RunArtifactDTO   `json:"artifacts"`
	FullAccess          *RunFullAccessDTO  `json:"fullAccess,omitempty"`
	TaskID              string             `json:"taskId"`
	ContinuationOfRunID string             `json:"continuationOfRunId"`
	LegacyContinuable   bool               `json:"legacyContinuable"`
	StopReason          string             `json:"stopReason"`
	ModelRef            string             `json:"modelRef,omitempty"`
	ModelID             string             `json:"modelId,omitempty"`
}

// RunValidationDTO 描述一次实际验证证据。
type RunValidationDTO struct {
	ID         string  `json:"id"`
	ItemID     string  `json:"itemId"`
	Action     string  `json:"action"`
	CallID     string  `json:"callId"`
	StartedAt  *string `json:"startedAt,omitempty"`
	FinishedAt *string `json:"finishedAt,omitempty"`
	Status     string  `json:"status"`
	ExitCode   *int    `json:"exitCode,omitempty"`
	Summary    string  `json:"summary"`
}

// RunFileDTO describes a file written by the Run and its scope relative to the workspace.
type RunFileDTO struct {
	UndoState        string `json:"undoState,omitempty"`
	DiffState        string `json:"diffState,omitempty"`
	Added            int    `json:"added,omitempty"`
	Removed          int    `json:"removed,omitempty"`
	WorkspacePath    string `json:"workspacePath"`
	RelativePath     string `json:"relativePath"`
	OutsideWorkspace bool   `json:"outsideWorkspace"`
	Source           string `json:"source"`
	CreatedAt        string `json:"createdAt"`
}

// RunFullAccessDTO exposes approved scope and outcome without diagnostic credentials or parameters.
type RunFullAccessDTO struct {
	ID          string     `json:"id"`
	SessionID   string     `json:"sessionId,omitempty"`
	State       string     `json:"state"`
	Reason      string     `json:"reason"`
	Outcome     string     `json:"outcome"`
	ConfirmedAt time.Time  `json:"confirmedAt"`
	ExpiresAt   *time.Time `json:"expiresAt,omitempty"`
	RevokedAt   *time.Time `json:"revokedAt,omitempty"`
	FinishedAt  *time.Time `json:"finishedAt,omitempty"`
	Revision    int64      `json:"revision"`
	ModelRef    string     `json:"modelRef"`
	Endpoint    string     `json:"endpoint"`
	PresetID    string     `json:"presetId"`
	Tools       []string   `json:"tools"`
}

// RunArtifactDTO 描述 Run 产生的固定产物版本。
type RunArtifactDTO struct {
	ArtifactID     string `json:"artifactId"`
	Version        int    `json:"version"`
	Title          string `json:"title"`
	Type           string `json:"type"`
	ConversationID string `json:"conversationId"`
	CreatedAt      string `json:"createdAt"`
}

// RunOutputsDTO 是消息卡片需要的轻量 Run 输出，不加载验证或诊断内容。
type RunOutputsDTO struct {
	Files     []RunFileDTO     `json:"files"`
	Artifacts []RunArtifactDTO `json:"artifacts"`
}

// RunWorkItemDTO 是对话中可只读展示的单次 Run 工作项。
type RunWorkItemDTO struct {
	ID          string `json:"id"`
	Subject     string `json:"subject"`
	Description string `json:"description"`
	ActiveForm  string `json:"activeForm"`
	Status      string `json:"status"`
	NeedsReview bool   `json:"needsReview"`
	CreatedAt   string `json:"createdAt"`
	UpdatedAt   string `json:"updatedAt"`
}

// RunSubagentDTO 是父 Run 子任务列表的轻量投影，只包含展示所需的安全字段。
type RunSubagentDTO struct {
	ParentRunID         string `json:"parentRunId"`
	ChildRunID          string `json:"childRunId"`
	ChildConversationID string `json:"childConversationId"`
	Brief               string `json:"brief"`
	Status              string `json:"status"`
	Summary             string `json:"summary,omitempty"`
	FailureCode         string `json:"failureCode,omitempty"`
	ProgressBatchID     string `json:"progressBatchId,omitempty"`
	ProgressCallID      string `json:"progressCallId,omitempty"`
	BatchIndex          *int   `json:"batchIndex,omitempty"`
}

// RunResultService 提供带会话归属校验的 Run 业务结果查询。
type RunResultService struct {
	logger       *zap.Logger
	resolver     *workspace.Resolver
	runRepo      *storage.RunRepo
	resultRepo   *storage.RunResultRepo
	artifactRepo *storage.ArtifactRepo
	messageRepo  *storage.MessageRepo
	trajRepo     *storage.TrajectoryRepo
	planRepo     *storage.PlanRepo
	workItemRepo *storage.WorkItemRepo
	taskRepo     *storage.ConversationTaskRepo
	lifecycle    *lifecycle.Manager
}

// NewRunResultService 创建 Run 结果服务。
func NewRunResultService(runRepo *storage.RunRepo, resultRepo *storage.RunResultRepo, artifactRepo *storage.ArtifactRepo, messageRepo *storage.MessageRepo, trajRepo *storage.TrajectoryRepo, planRepo *storage.PlanRepo, workItemRepo *storage.WorkItemRepo, taskRepos ...*storage.ConversationTaskRepo) *RunResultService {
	var taskRepo *storage.ConversationTaskRepo
	if len(taskRepos) > 0 {
		taskRepo = taskRepos[0]
	}
	return NewRunResultServiceWithLifecycle(runRepo, resultRepo, artifactRepo, messageRepo, trajRepo, planRepo, workItemRepo, taskRepo, nil, nil, zap.NewNop())
}

// NewRunResultServiceWithLifecycle 创建带停机门控的 Run 结果服务。
func NewRunResultServiceWithLifecycle(runRepo *storage.RunRepo, resultRepo *storage.RunResultRepo, artifactRepo *storage.ArtifactRepo, messageRepo *storage.MessageRepo, trajRepo *storage.TrajectoryRepo, planRepo *storage.PlanRepo, workItemRepo *storage.WorkItemRepo, taskRepo *storage.ConversationTaskRepo, manager *lifecycle.Manager, resolver *workspace.Resolver, logger *zap.Logger) *RunResultService {
	return &RunResultService{
		logger:   logger,
		resolver: resolver,
		runRepo:  runRepo, resultRepo: resultRepo, artifactRepo: artifactRepo, messageRepo: messageRepo,
		trajRepo: trajRepo, planRepo: planRepo, workItemRepo: workItemRepo, taskRepo: taskRepo, lifecycle: manager,
	}
}

// GetRunWorkItems 按来源 Run 查询有序工作项，支持在不加载轨迹的情况下显示进度。
func (s *RunResultService) GetRunWorkItems(conversationID, runID string) ([]RunWorkItemDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	ctx := op.Context
	run, err := s.authorizeRun(ctx, conversationID, runID)
	if err != nil {
		return nil, err
	}
	items, err := s.workItemRepo.ListByConversationRun(ctx, run.ConversationID, run.ID)
	if err != nil {
		return nil, err
	}
	out := make([]RunWorkItemDTO, 0, len(items))
	for _, item := range items {
		out = append(out, toRunWorkItemDTO(item))
	}
	return out, nil
}

func toRunWorkItemDTO(item storage.WorkItem) RunWorkItemDTO {
	return RunWorkItemDTO{
		ID: item.ID, Subject: item.Subject, Description: item.Description, ActiveForm: item.ActiveForm,
		Status: item.Status, NeedsReview: item.NeedsReview, CreatedAt: item.CreatedAt.UTC().Format(time.RFC3339Nano),
		UpdatedAt: item.UpdatedAt.UTC().Format(time.RFC3339Nano),
	}
}

// GetRunOutputs 查询消息卡片所需的实际文件与固定产物版本。
func (s *RunResultService) GetRunOutputs(conversationID, runID string) (*RunOutputsDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	ctx := op.Context
	run, err := s.authorizeRun(ctx, conversationID, runID)
	if err != nil {
		return nil, err
	}
	return s.getRunOutputs(ctx, run, conversationID)
}

// ReadRunDiff 只返回该会话有效根内、指定 Run 实际记录的文本差异。
func (s *RunResultService) ReadRunDiff(conversationID, runID, path string, offset, limit int) (GitDiffDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return GitDiffDTO{}, err
	}
	defer op.Done()
	if !filepath.IsLocal(path) {
		return GitDiffDTO{}, storage.ErrNotFound
	}
	run, err := s.resolveFileRun(op.Context, conversationID, runID)
	if err != nil {
		return GitDiffDTO{}, err
	}
	patch, err := s.resultRepo.FileDiff(op.Context, run.ID, run.WorkspacePath, path)
	if err != nil {
		return GitDiffDTO{}, err
	}
	return diffDTO(gitdiff.SnapshotPage(path, patch, offset, limit)), nil
}

func (s *RunResultService) resolveFileRun(ctx context.Context, conversationID, runID string) (*storage.Run, error) {
	run, err := s.authorizeRun(ctx, conversationID, runID)
	if err != nil {
		return nil, err
	}
	return run, s.checkFileRoot(ctx, conversationID, run)
}

func (s *RunResultService) checkFileRoot(ctx context.Context, conversationID string, run *storage.Run) error {
	if s.resolver == nil {
		return storage.ErrNotFound
	}
	root, err := s.resolver.Resolve(ctx, conversationID)
	if err != nil {
		return err
	}
	if root.Path == "" {
		return workspace.ErrWorkspaceUnbound
	}
	if root.Path != run.WorkspacePath {
		return storage.ErrNotFound
	}
	if run.WorkspaceIdentity != "" {
		id, err := agent.TaskWorkspaceIdentity(root.Path)
		if err != nil || id != run.WorkspaceIdentity {
			return errors.New("工作区已变化，无法读取该轮快照")
		}
	}
	return nil
}

// FileUndoIssueDTO 表示撤销被安全检查阻止。可预期的业务冲突无需触发 Wails 绑定错误。
type FileUndoIssueDTO struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// UndoRunFiles 只撤销直接所属会话已结束的写入。成功返回空结果，业务冲突返回原因。
func (s *RunResultService) UndoRunFiles(conversationID, runID string, paths []string) (*FileUndoIssueDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	if len(paths) == 0 {
		return nil, errors.New("请选择要撤销的文件")
	}
	run, err := s.resolveFileRun(op.Context, conversationID, runID)
	if err != nil {
		return nil, err
	}
	if !canUndoRun(run, conversationID) {
		return nil, errors.New("本轮执行不允许撤销")
	}
	root, err := os.OpenRoot(run.WorkspacePath)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	err = s.resultRepo.UndoFiles(op.Context, run, paths, func(files []storage.FileUndo, commit func() error) error {
		return workspace.UndoFiles(root, files, commit)
	})
	var conflict *workspace.UndoConflict
	var code string
	switch {
	case errors.As(err, &conflict):
		code = conflict.Code
	case errors.Is(err, storage.ErrUndoBusy):
		code = "busy"
	case errors.Is(err, storage.ErrUndoUnavailable):
		code = "unavailable"
	default:
		return nil, err
	}
	s.logger.Info("snapshot.undo_blocked", zap.String("run_id", run.ID), zap.String("reason", code), zap.Int("file_count", len(paths)))
	return &FileUndoIssueDTO{Code: code, Message: err.Error()}, nil
}

func canUndoRun(run *storage.Run, conversationID string) bool {
	return run.ConversationID == conversationID && run.WorkspaceIdentity != "" && run.FinishedAt != nil
}

// GetRunDetail 查询来源 Run 的状态、验证、相关文件和固定产物版本。
func (s *RunResultService) GetRunDetail(conversationID, runID string) (*RunDetailDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	ctx := op.Context
	run, err := s.authorizeRun(ctx, conversationID, runID)
	if err != nil {
		return nil, err
	}
	validations, err := s.resultRepo.ListValidations(ctx, runID)
	if err != nil {
		return nil, err
	}
	outputs, err := s.getRunOutputs(ctx, run, conversationID)
	if err != nil {
		return nil, err
	}
	dto := &RunDetailDTO{
		RunID: run.ID, ConversationID: run.ConversationID, Source: run.Source, Status: run.Status,
		TaskID: run.ConversationTaskID, ContinuationOfRunID: run.ContinuationOfRunID, StopReason: string(run.StopReason),
		PlanID: run.PlanID, PlanVersion: run.PlanVersion, FailurePhase: run.FailurePhase,
		FailureReason: run.FailureReason, FailureCode: run.FailureCode, CreatedAt: run.CreatedAt.UTC().Format(time.RFC3339Nano),
		ModelRef:  run.ModelRef,
		ClaimedAt: formatOptionalTime(run.ClaimedAt), FinishedAt: formatOptionalTime(run.FinishedAt),
		Validations: make([]RunValidationDTO, 0, len(validations)), Files: outputs.Files, Artifacts: outputs.Artifacts,
	}
	if _, modelID, err := agent.ParseModelRef(run.ModelRef); err == nil {
		dto.ModelID = modelID
	}
	if s.taskRepo != nil && run.ConversationID == conversationID && run.ConversationTaskID == "" {
		continuable, err := s.taskRepo.CanAdoptLegacyRun(ctx, conversationID, runID)
		if err != nil {
			return nil, err
		}
		dto.LegacyContinuable = continuable
	}
	receipt, err := s.runRepo.GetFullAccess(ctx, run.ConversationID, run.ID)
	if err == nil {
		var evidence fullAccessEvidence
		if err := json.Unmarshal([]byte(receipt.SnapshotJSON), &evidence); err != nil {
			return nil, fmt.Errorf("读取完全访问回执: %w", err)
		}
		dto.FullAccess = &RunFullAccessDTO{
			ID: receipt.ID, SessionID: receipt.SessionID, State: receipt.State, Reason: receipt.Reason, Outcome: receipt.Outcome,
			ConfirmedAt: receipt.ConfirmedAt, ExpiresAt: receipt.ExpiresAt, RevokedAt: receipt.RevokedAt,
			FinishedAt: receipt.FinishedAt, Revision: receipt.Revision,
			ModelRef: evidence.ModelRef, Endpoint: evidence.Endpoint, PresetID: evidence.PresetID, Tools: evidence.Tools,
		}
	} else if !errors.Is(err, storage.ErrNotFound) {
		return nil, err
	}
	for _, validation := range validations {
		dto.Validations = append(dto.Validations, RunValidationDTO{
			ID: validation.ID, ItemID: validation.ItemID, Action: validation.Action, CallID: validation.CallID,
			StartedAt: formatOptionalTime(validation.StartedAt), FinishedAt: formatOptionalTime(validation.FinishedAt),
			Status: validation.Status, ExitCode: validation.ExitCode, Summary: validation.Summary,
		})
	}
	if run.Source == storage.RunSourcePlanImplementation && run.PlanID != "" && run.PlanVersion > 0 {
		notRun, err := s.unexecutedValidations(ctx, run, validations)
		if err != nil {
			return nil, err
		}
		dto.Validations = append(dto.Validations, notRun...)
	}
	return dto, nil
}

func (s *RunResultService) getRunOutputs(ctx context.Context, run *storage.Run, conversationID string) (*RunOutputsDTO, error) {
	files, err := s.resultRepo.ListFiles(ctx, run.ID)
	if err != nil {
		return nil, err
	}
	visibleFiles := files[:0]
	for _, file := range files {
		if storage.IsTaskInternalArtifactPath(file.RelativePath) {
			continue
		}
		visibleFiles = append(visibleFiles, file)
	}
	files = visibleFiles
	artifacts, err := s.resultRepo.ListArtifacts(ctx, run.ID)
	if err != nil {
		return nil, err
	}
	dto := &RunOutputsDTO{
		Files: make([]RunFileDTO, 0, len(files)), Artifacts: make([]RunArtifactDTO, 0, len(artifacts)),
	}
	// 兼容旧版写入记录，也可识别 Run 结束后用户自己的修改。只读检查不改历史回执。
	expected := make(map[string]string)
	if canUndoRun(run, conversationID) {
		for _, file := range files {
			if file.UndoState == "available" && file.WorkspacePath == run.WorkspacePath {
				expected[file.RelativePath] = file.AfterHash
			}
		}
	}
	dir := run.WorkspacePath
	if len(expected) > 0 && s.checkFileRoot(ctx, conversationID, run) != nil {
		dir = ""
	}
	blockers := workspace.SnapshotConflicts(dir, expected)
	for _, file := range files {
		if file.UndoState == "available" {
			if _, ok := expected[file.RelativePath]; !ok {
				file.UndoState = ""
			} else if code := blockers[file.RelativePath]; code != "" {
				file.UndoState = code
			}
		}
		dto.Files = append(dto.Files, RunFileDTO{
			UndoState: file.UndoState,
			DiffState: file.DiffState, Added: file.Added, Removed: file.Removed,
			WorkspacePath: file.WorkspacePath, RelativePath: file.RelativePath, Source: file.Source,
			OutsideWorkspace: filepath.IsAbs(file.RelativePath), CreatedAt: file.CreatedAt.UTC().Format(time.RFC3339Nano),
		})
	}
	for _, reference := range artifacts {
		artifact, err := s.artifactRepo.Get(ctx, reference.ArtifactID)
		if err != nil {
			return nil, err
		}
		if artifact.ConversationID != run.ConversationID && artifact.ConversationID != conversationID {
			return nil, storage.ErrNotFound
		}
		version, err := s.artifactRepo.Version(ctx, reference.ArtifactID, reference.Version)
		if err != nil {
			return nil, err
		}
		dto.Artifacts = append(dto.Artifacts, RunArtifactDTO{
			ArtifactID: artifact.ID, Version: version.Version, Title: artifact.Title, Type: artifact.Type,
			ConversationID: artifact.ConversationID, CreatedAt: version.CreatedAt.UTC().Format(time.RFC3339Nano),
		})
	}
	return dto, nil
}

func (s *RunResultService) unexecutedValidations(ctx context.Context, run *storage.Run, recorded []storage.RunValidation) ([]RunValidationDTO, error) {
	version, err := s.planRepo.GetVersion(ctx, run.PlanID, run.PlanVersion)
	if err != nil {
		return nil, fmt.Errorf("读取执行所用的计划版本: %w", err)
	}
	structured, err := plan.Decode([]byte(version.StructuredJSON))
	if err != nil {
		return nil, fmt.Errorf("读取该版本已确认的验证项: %w", err)
	}
	observed := make(map[string]bool, len(recorded))
	for _, validation := range recorded {
		if validation.PlanID == run.PlanID && validation.PlanVersion == run.PlanVersion {
			observed[validation.ItemID] = true
		}
	}
	var pending []RunValidationDTO
	for _, item := range structured.Validations {
		if !observed[item.ID] {
			pending = append(pending, RunValidationDTO{
				ID: "not-run:" + item.ID, ItemID: item.ID, Action: item.Name, Status: storage.ValidationNotRun,
			})
		}
	}
	return pending, nil
}

// GetRunEvents 查询来源 Run 的诊断轨迹；业务结果查询不依赖本方法。
func (s *RunResultService) GetRunEvents(conversationID, runID string) ([]RunEventDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	if _, err := s.authorizeRun(op.Context, conversationID, runID); err != nil {
		return nil, err
	}
	list, err := s.trajRepo.ListByRun(op.Context, runID)
	if err != nil {
		return nil, err
	}
	out := make([]RunEventDTO, 0, len(list))
	for _, event := range list {
		out = append(out, RunEventDTO{
			Seq: event.Seq, Type: event.Type, Payload: json.RawMessage(event.Payload),
			CreatedAt: event.CreatedAt.Format("2006-01-02 15:04:05"),
		})
	}
	return out, nil
}

// GetRunSubagents 一次返回多个父 Run 的子任务摘要；诊断事件只补充锚点和展示摘要。
func (s *RunResultService) GetRunSubagents(conversationID string, runIDs []string) ([]RunSubagentDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	if conversationID == "" {
		return nil, storage.ErrNotFound
	}
	unique := make([]string, 0, len(runIDs))
	seen := make(map[string]struct{}, len(runIDs))
	for _, runID := range runIDs {
		runID = strings.TrimSpace(runID)
		if runID == "" {
			continue
		}
		if _, exists := seen[runID]; exists {
			continue
		}
		seen[runID] = struct{}{}
		unique = append(unique, runID)
	}
	if len(unique) == 0 {
		return []RunSubagentDTO{}, nil
	}

	authorizedIDs, err := s.runRepo.ListIDsByConversation(op.Context, conversationID, unique)
	if err != nil {
		return nil, err
	}
	authorized := make(map[string]struct{}, len(authorizedIDs))
	for _, id := range authorizedIDs {
		authorized[id] = struct{}{}
	}
	missing := make([]string, 0, len(unique)-len(authorizedIDs))
	for _, id := range unique {
		if _, exists := authorized[id]; !exists {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 && s.messageRepo != nil {
		legacyIDs, err := s.messageRepo.RunReferences(op.Context, conversationID, missing)
		if err != nil {
			return nil, err
		}
		for _, id := range legacyIDs {
			authorized[id] = struct{}{}
		}
	}
	parentIDs := make([]string, 0, len(authorized))
	for id := range authorized {
		parentIDs = append(parentIDs, id)
	}
	sort.Strings(parentIDs)
	if len(parentIDs) == 0 {
		return []RunSubagentDTO{}, nil
	}

	children, err := s.runRepo.ListSubagentRuns(op.Context, parentIDs)
	if err != nil {
		return nil, err
	}
	byChild := make(map[string]*RunSubagentDTO, len(children))
	for _, child := range children {
		status := subagentStatusFromRun(child.Status)
		item := &RunSubagentDTO{
			ParentRunID: child.ParentRunID, ChildRunID: child.ID, ChildConversationID: child.ConversationID,
			Brief: "子任务", Status: status, FailureCode: child.FailureCode,
		}
		byChild[child.ID] = item
	}

	// 轨迹是展示增强：缺失、过期或读取失败都不能改变已持久化的子 Run 状态。
	if s.trajRepo != nil {
		if events, traceErr := s.trajRepo.ListSubagentEvents(op.Context, parentIDs); traceErr == nil {
			for _, event := range events {
				if event.ChildRunID == "" {
					continue
				}
				item := byChild[event.ChildRunID]
				if item == nil {
					item = &RunSubagentDTO{
						ParentRunID: event.RunID, ChildRunID: event.ChildRunID,
						ChildConversationID: event.ChildConversationID, Brief: "子任务", Status: "running",
					}
					byChild[event.ChildRunID] = item
				}
				if event.Type == "subagent_start" {
					if event.Brief != "" {
						item.Brief = trajectory.RedactSensitiveText(event.Brief)
					}
					if event.ChildConversationID != "" {
						item.ChildConversationID = event.ChildConversationID
					}
					item.ProgressBatchID = event.ProgressBatchID
					item.ProgressCallID = event.ProgressCallID
					item.BatchIndex = event.BatchIndex
					continue
				}
				if item.Status == "running" || item.Status == "unknown" {
					item.Status = subagentStatusFromEnd(event.Status)
				}
				if event.Summary != "" {
					item.Summary = trajectory.RedactSensitiveText(event.Summary)
				}
				if event.FailureCode != "" {
					item.FailureCode = event.FailureCode
				}
			}
		}
	}

	out := make([]RunSubagentDTO, 0, len(byChild))
	for _, item := range byChild {
		out = append(out, *item)
	}
	sort.Slice(out, func(i, j int) bool {
		left, right := out[i], out[j]
		if left.ParentRunID != right.ParentRunID {
			return left.ParentRunID < right.ParentRunID
		}
		if left.ProgressBatchID != right.ProgressBatchID {
			return left.ProgressBatchID < right.ProgressBatchID
		}
		if left.ProgressCallID != right.ProgressCallID {
			return left.ProgressCallID < right.ProgressCallID
		}
		if left.BatchIndex == nil && right.BatchIndex != nil {
			return false
		}
		if left.BatchIndex != nil && right.BatchIndex == nil {
			return true
		}
		if left.BatchIndex != nil && right.BatchIndex != nil && *left.BatchIndex != *right.BatchIndex {
			return *left.BatchIndex < *right.BatchIndex
		}
		return left.ChildRunID < right.ChildRunID
	})
	return out, nil
}

func subagentStatusFromRun(status string) string {
	switch status {
	case storage.RunDone:
		return "done"
	case storage.RunFailed, storage.RunCancelled, storage.RunInterrupted:
		return "failed"
	default:
		return "running"
	}
}

func subagentStatusFromEnd(status string) string {
	switch status {
	case "done":
		return "done"
	case "failed", "cancelled", "error":
		return "failed"
	case "unknown":
		return "unknown"
	default:
		// 旧结束事件可能没有 status；保持既有兼容语义。
		return "done"
	}
}

func (s *RunResultService) authorizeRun(ctx context.Context, conversationID, runID string) (*storage.Run, error) {
	if conversationID == "" || runID == "" {
		return nil, storage.ErrNotFound
	}
	run, err := s.runRepo.Get(ctx, runID)
	if errors.Is(err, storage.ErrNotFound) && s.messageRepo != nil {
		return s.legacyRun(ctx, conversationID, runID)
	}
	if err != nil {
		return nil, err
	}
	if run.ConversationID == conversationID {
		return run, nil
	}
	if run.ParentRunID != "" {
		parent, err := s.runRepo.Get(ctx, run.ParentRunID)
		if err == nil && parent.ConversationID == conversationID {
			return run, nil
		}
	}
	if s.messageRepo != nil {
		linked, err := s.messageRepo.HasRunReference(ctx, conversationID, runID)
		if err == nil && linked {
			return run, nil
		}
	}
	return nil, storage.ErrNotFound
}

func (s *RunResultService) legacyRun(ctx context.Context, conversationID, runID string) (*storage.Run, error) {
	message, err := s.messageRepo.GetAssistantByRun(ctx, conversationID, runID)
	if err != nil {
		return nil, err
	}
	status := storage.RunFailed
	switch message.Status {
	case storage.StatusDone:
		status = storage.RunDone
	case storage.StatusCancelled:
		status = storage.RunCancelled
	case storage.StatusStreaming:
		status = storage.RunRunning
	}
	return &storage.Run{
		ID: runID, ConversationID: conversationID, Source: "legacy", Status: status, CreatedAt: message.CreatedAt,
	}, nil
}

func formatOptionalTime(value *time.Time) *string {
	if value == nil {
		return nil
	}
	formatted := value.UTC().Format(time.RFC3339Nano)
	return &formatted
}
