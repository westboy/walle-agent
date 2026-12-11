package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"walle-agent/internal/lifecycle"
	"walle-agent/internal/plan"
	"walle-agent/internal/storage"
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
	WorkspacePath    string `json:"workspacePath"`
	RelativePath     string `json:"relativePath"`
	OutsideWorkspace bool   `json:"outsideWorkspace"`
	Source           string `json:"source"`
	CreatedAt        string `json:"createdAt"`
}

// RunFullAccessDTO exposes approved scope and outcome without diagnostic credentials or parameters.
type RunFullAccessDTO struct {
	ID          string     `json:"id"`
	State       string     `json:"state"`
	Reason      string     `json:"reason"`
	Outcome     string     `json:"outcome"`
	ConfirmedAt time.Time  `json:"confirmedAt"`
	ExpiresAt   time.Time  `json:"expiresAt"`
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

// RunResultService 提供带会话归属校验的 Run 业务结果查询。
type RunResultService struct {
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
	return NewRunResultServiceWithLifecycle(runRepo, resultRepo, artifactRepo, messageRepo, trajRepo, planRepo, workItemRepo, taskRepo, nil)
}

// NewRunResultServiceWithLifecycle 创建带停机门控的 Run 结果服务。
func NewRunResultServiceWithLifecycle(runRepo *storage.RunRepo, resultRepo *storage.RunResultRepo, artifactRepo *storage.ArtifactRepo, messageRepo *storage.MessageRepo, trajRepo *storage.TrajectoryRepo, planRepo *storage.PlanRepo, workItemRepo *storage.WorkItemRepo, taskRepo *storage.ConversationTaskRepo, manager *lifecycle.Manager) *RunResultService {
	return &RunResultService{
		runRepo: runRepo, resultRepo: resultRepo, artifactRepo: artifactRepo, messageRepo: messageRepo,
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
		FailureReason: run.FailureReason, FailureCode: run.FailureCode, CreatedAt: run.CreatedAt.Format("2006-01-02 15:04:05"),
		ClaimedAt: formatOptionalTime(run.ClaimedAt), FinishedAt: formatOptionalTime(run.FinishedAt),
		Validations: make([]RunValidationDTO, 0, len(validations)), Files: outputs.Files, Artifacts: outputs.Artifacts,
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
			ID: receipt.ID, State: receipt.State, Reason: receipt.Reason, Outcome: receipt.Outcome,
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
	artifacts, err := s.resultRepo.ListArtifacts(ctx, run.ID)
	if err != nil {
		return nil, err
	}
	dto := &RunOutputsDTO{
		Files: make([]RunFileDTO, 0, len(files)), Artifacts: make([]RunArtifactDTO, 0, len(artifacts)),
	}
	for _, file := range files {
		dto.Files = append(dto.Files, RunFileDTO{
			WorkspacePath: file.WorkspacePath, RelativePath: file.RelativePath, Source: file.Source,
			OutsideWorkspace: filepath.IsAbs(file.RelativePath), CreatedAt: file.CreatedAt.Format("2006-01-02 15:04:05"),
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
			ConversationID: artifact.ConversationID, CreatedAt: version.CreatedAt.Format("2006-01-02 15:04:05"),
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
	formatted := value.Format("2006-01-02 15:04:05")
	return &formatted
}
