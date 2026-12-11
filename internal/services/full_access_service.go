package services

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/lifecycle"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/google/uuid"
)

const fullAccessPreparationTTL = 2 * time.Minute

var (
	errFullAccessUnavailable = errors.New("当前应用实例不支持完全访问")
	errFullAccessPreparation = errors.New("完全访问确认已失效，请重新发送并确认")
)

// FullAccessInput is the exact ordinary chat request to be confirmed.
type FullAccessInput struct {
	ConversationID   string `json:"conversationId"`
	Content          string `json:"content"`
	ModelRef         string `json:"modelRef"`
	PresetID         string `json:"presetId"`
	ReasoningEffort  string `json:"reasoningEffort"`
	TaskID           string `json:"taskId,omitempty"`
	LegacyRunID      string `json:"legacyRunId,omitempty"`
	RequestID        string `json:"requestId,omitempty"`
	ExpectedRevision int64  `json:"expectedRevision,omitempty"`
}

// FullAccessPreviewDTO is the credential-free confirmation snapshot for one request.
type FullAccessPreviewDTO struct {
	ID                string    `json:"id"`
	ConversationID    string    `json:"conversationId"`
	ConversationTitle string    `json:"conversationTitle"`
	TaskTitle         string    `json:"taskTitle,omitempty"`
	ProjectID         string    `json:"projectId"`
	ProjectName       string    `json:"projectName"`
	Workspace         string    `json:"workspace"`
	ModelRef          string    `json:"modelRef"`
	Endpoint          string    `json:"endpoint"`
	PresetID          string    `json:"presetId"`
	Tools             []string  `json:"tools"`
	ExpiresAt         time.Time `json:"expiresAt"`
}

// FullAccessRunDTO locates an active grant without exposing a confirmation reference.
type FullAccessRunDTO struct {
	RunID          string    `json:"runId"`
	ConversationID string    `json:"conversationId"`
	ProjectID      string    `json:"projectId"`
	ExpiresAt      time.Time `json:"expiresAt"`
}

type fullAccessEvidence struct {
	ModelRef        string                       `json:"modelRef"`
	Endpoint        string                       `json:"endpoint"`
	ModelRevision   string                       `json:"modelRevision"`
	PresetID        string                       `json:"presetId"`
	Tools           []string                     `json:"tools"`
	ScopeDigest     string                       `json:"scopeDigest"`
	MessageDigest   string                       `json:"messageDigest"`
	TaskDigest      string                       `json:"taskDigest,omitempty"`
	ReasoningEffort string                       `json:"reasoningEffort,omitempty"`
	ToolIdentities  map[string]tools.ToolCeiling `json:"toolIdentities"`
}

type fullAccessPreparation struct {
	preview      FullAccessPreviewDTO
	content      string
	scope        *agent.FullAccessScope
	continuation *agent.RunTaskContinuation
}

type fullAccessRun struct {
	item         FullAccessRunDTO
	state        string
	reason       string
	receiptError bool
	grant        *tools.FullAccessGrant
	cancel       context.CancelCauseFunc
}

type fullAccessState struct {
	mu         sync.Mutex
	projects   *storage.ProjectRepo
	runs       *storage.RunRepo
	bus        *eventbus.Bus
	confirm    func(context.Context, FullAccessPreviewDTO, string) bool
	pending    *fullAccessPreparation
	pendingTTL *time.Timer
	confirming bool
	active     map[string]*fullAccessRun
}

// ConfigureFullAccessStorage wires repository ownership without enabling native confirmation.
func ConfigureFullAccessStorage(chat *ChatService, projects *ProjectService, projectRepo *storage.ProjectRepo, runRepo *storage.RunRepo, bus *eventbus.Bus) {
	chat.fullAccess = &fullAccessState{projects: projectRepo, runs: runRepo, bus: bus, active: make(map[string]*fullAccessRun)}
	projects.fullAccess = chat.fullAccess
}

// EnableDesktopFullAccess enables the sole trusted confirmation callback on the native window.
func EnableDesktopFullAccess(chat *ChatService, confirm func(context.Context, FullAccessPreviewDTO, string) bool) {
	if chat == nil || chat.fullAccess == nil {
		return
	}
	chat.fullAccess.mu.Lock()
	defer chat.fullAccess.mu.Unlock()
	chat.fullAccess.confirm = confirm
}

// StopDesktopFullAccess prevents new confirmations and revokes live grants on desktop shutdown.
func StopDesktopFullAccess(chat *ChatService) error {
	if chat == nil || chat.fullAccess == nil {
		return nil
	}
	state := chat.fullAccess
	state.mu.Lock()
	defer state.mu.Unlock()
	state.confirm = nil
	return state.stopMatching(nil, func(FullAccessRunDTO) bool { return true }, "shutdown")
}

// FullAccessAvailable reports whether the native desktop route has been enabled.
func (s *ChatService) FullAccessAvailable() bool {
	state := s.fullAccess
	if state == nil {
		return false
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.confirm != nil
}

// PrepareFullAccess freezes the message and its verified execution context for confirmation.
func (s *ChatService) PrepareFullAccess(input FullAccessInput) (*FullAccessPreviewDTO, error) {
	if !s.FullAccessAvailable() {
		return nil, errFullAccessUnavailable
	}
	if strings.TrimSpace(input.Content) == "" {
		return nil, errEmptyContent
	}
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	if err := s.requireNoActivePlan(op.Context, input.ConversationID); err != nil {
		return nil, err
	}
	if s.engine.IsBusy(input.ConversationID) {
		return nil, errors.New("当前对话已有运行中的任务")
	}
	var continuation *agent.RunTaskContinuation
	var taskTitle string
	if input.TaskID != "" || input.LegacyRunID != "" || input.RequestID != "" || input.ExpectedRevision != 0 {
		continuation, err = taskContinuation(input.TaskID, input.LegacyRunID, input.RequestID, input.ExpectedRevision)
		if err != nil {
			return nil, err
		}
		taskTitle, err = s.fullAccessTaskTitle(op.Context, input.ConversationID, continuation)
		if err != nil {
			return nil, err
		}
	}
	scope, err := s.engine.InspectFullAccess(op.Context, input.ConversationID, input.ModelRef, input.PresetID, input.ReasoningEffort)
	if err != nil {
		return nil, err
	}
	project, err := s.fullAccess.openProject(op.Context, scope.ProjectID)
	if err != nil {
		return nil, err
	}
	conv, err := s.convRepo.Get(op.Context, input.ConversationID)
	if err != nil {
		return nil, err
	}
	preview := FullAccessPreviewDTO{
		ID: uuid.NewString(), ConversationID: scope.ConversationID, ConversationTitle: conv.Title, ProjectID: scope.ProjectID, TaskTitle: taskTitle,
		Workspace: scope.Workspace, ModelRef: scope.ModelRef, Endpoint: scope.Endpoint, PresetID: scope.PresetID,
		Tools: append([]string(nil), scope.ToolNames...), ExpiresAt: time.Now().UTC().Add(fullAccessPreparationTTL),
	}
	if project != nil {
		preview.ProjectName = project.Name
	}
	state := s.fullAccess
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.confirm == nil || op.Context.Err() != nil {
		return nil, errFullAccessUnavailable
	}
	pending := &fullAccessPreparation{preview: preview, content: input.Content, scope: scope, continuation: continuation}
	state.clearPendingLocked()
	state.pending = pending
	state.pendingTTL = time.AfterFunc(time.Until(preview.ExpiresAt), func() {
		state.mu.Lock()
		defer state.mu.Unlock()
		if state.pending == pending {
			state.clearPendingLocked()
		}
	})
	return &preview, nil
}

// ConfirmFullAccess presents the frozen native confirmation and admits its sole Run on approval.
func (s *ChatService) ConfirmFullAccess(preparationID string) (*SendResult, error) {
	if !s.FullAccessAvailable() {
		return nil, errFullAccessUnavailable
	}
	if _, err := uuid.Parse(preparationID); err != nil {
		return nil, errFullAccessPreparation
	}
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	state := s.fullAccess
	digest := fullAccessDigest(preparationID)
	state.mu.Lock()
	confirm, pending := state.confirm, state.pending
	if confirm == nil {
		state.mu.Unlock()
		return nil, errFullAccessUnavailable
	}
	if pending == nil || pending.preview.ID != preparationID {
		state.mu.Unlock()
		receipt, err := state.runs.GetFullAccessRunByPreparation(op.Context, digest)
		if errors.Is(err, storage.ErrNotFound) {
			return nil, errFullAccessPreparation
		}
		if err != nil {
			return nil, err
		}
		return &SendResult{RunID: receipt.RunID, UserMessageID: receipt.UserMessageID, AssistantMessageID: receipt.AssistantMessageID}, nil
	}
	if state.confirming || !time.Now().Before(pending.preview.ExpiresAt) {
		state.mu.Unlock()
		return nil, errFullAccessPreparation
	}
	state.confirming = true
	state.mu.Unlock()

	var accepted bool
	precheckErr := s.validateFullAccess(op.Context, pending, true)
	if precheckErr == nil {
		accepted = confirm(op.Context, pending.preview, pending.content)
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	state.confirming = false
	if state.pending != pending || state.confirm == nil {
		return nil, errFullAccessPreparation
	}
	state.clearPendingLocked()
	if precheckErr != nil {
		return nil, precheckErr
	}
	if !accepted {
		return nil, nil
	}
	if !time.Now().Before(pending.preview.ExpiresAt) || op.Context.Err() != nil {
		return nil, errFullAccessPreparation
	}
	return s.startConfirmedFullAccess(op.Context, pending, digest)
}

func (s *ChatService) validateFullAccess(ctx context.Context, prepared *fullAccessPreparation, checkDisplayedNames bool) error {
	if err := s.requireNoActivePlan(ctx, prepared.preview.ConversationID); err != nil {
		return err
	}
	project, err := s.fullAccess.openProject(ctx, prepared.scope.ProjectID)
	if err != nil {
		return err
	}
	if checkDisplayedNames {
		conv, err := s.convRepo.Get(ctx, prepared.scope.ConversationID)
		if err != nil || conv.Title != prepared.preview.ConversationTitle || (project != nil && project.Name != prepared.preview.ProjectName) {
			return errFullAccessPreparation
		}
		if prepared.continuation != nil {
			title, err := s.fullAccessTaskTitle(ctx, prepared.scope.ConversationID, prepared.continuation)
			if err != nil || title != prepared.preview.TaskTitle {
				return errFullAccessPreparation
			}
		}
	}
	return s.engine.ValidateFullAccess(ctx, prepared.scope)
}

func (s *ChatService) startConfirmedFullAccess(confirmCtx context.Context, pending *fullAccessPreparation, digest string) (*SendResult, error) {
	if err := s.validateFullAccess(confirmCtx, pending, true); err != nil {
		return nil, err
	}
	scope := pending.scope
	var taskDigest string
	if pending.continuation != nil {
		taskJSON, err := json.Marshal(pending.continuation)
		if err != nil {
			return nil, err
		}
		taskDigest = fullAccessDigest(string(taskJSON))
	}
	evidence, err := json.Marshal(fullAccessEvidence{
		ModelRef: scope.ModelRef, Endpoint: scope.Endpoint, ModelRevision: scope.ModelRevision, PresetID: scope.PresetID,
		Tools: scope.ToolNames, ScopeDigest: scope.EvidenceDigest(), MessageDigest: fullAccessDigest(pending.content),
		ReasoningEffort: scope.ReasoningEffort, ToolIdentities: scope.ToolIdentities(), TaskDigest: taskDigest,
	})
	if err != nil {
		return nil, err
	}
	expires := time.Now().UTC().Add(tools.MaxFullAccessDuration)
	auth := storage.FullAccessAuthorization{ID: uuid.NewString(), PreparationDigest: digest, SnapshotJSON: string(evidence), ExpiresAt: expires}
	deadlineCtx, cancelDeadline := context.WithDeadlineCause(context.Background(), expires, agent.ErrFullAccessExpired)
	runCtx, cancelCause := context.WithCancelCause(deadlineCtx)
	cancel := func(cause error) {
		cancelCause(cause)
		cancelDeadline()
	}
	operation, err := beginServiceOperation(s.lifecycle, runCtx)
	if err != nil {
		cancel(nil)
		return nil, err
	}
	state := s.fullAccess
	run := &fullAccessRun{item: FullAccessRunDTO{ConversationID: scope.ConversationID, ProjectID: scope.ProjectID, ExpiresAt: expires}, state: "active", cancel: cancel}
	onScopeChanged := func() {
		state.mu.Lock()
		defer state.mu.Unlock()
		_ = state.stopRunLocked(run, "revoked", "scope_changed")
	}
	validate := func(ctx context.Context) error { return s.validateFullAccess(ctx, pending, false) }
	user, assistant, done, grant, err := s.engine.RunFullAccess(operation.Context, pending.content, scope, auth, validate, onScopeChanged, pending.continuation)
	if err != nil {
		cancel(nil)
		operation.Done()
		return nil, err
	}
	if grant == nil || done == nil {
		cancel(nil)
		operation.Done()
		return &SendResult{RunID: assistant.RunID, UserMessageID: user.ID, AssistantMessageID: assistant.ID}, nil
	}
	run.grant, run.item.RunID = grant, assistant.RunID
	state.active[assistant.RunID] = run
	state.publish(run, "active", "pending")
	go state.watch(run, operation, done, validate)
	return &SendResult{RunID: assistant.RunID, UserMessageID: user.ID, AssistantMessageID: assistant.ID}, nil
}

func (s *ChatService) fullAccessTaskTitle(ctx context.Context, conversationID string, continuation *agent.RunTaskContinuation) (string, error) {
	if s.taskRepo == nil {
		return "", errTaskUnavailable
	}
	if continuation.LegacyRunID != "" {
		ok, err := s.taskRepo.CanAdoptLegacyRun(ctx, conversationID, continuation.LegacyRunID)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", errFullAccessPreparation
		}
		return fmt.Sprintf("历史执行 %s", continuation.LegacyRunID), nil
	}
	task, err := s.taskRepo.Get(ctx, conversationID, continuation.TaskID)
	if err != nil {
		return "", err
	}
	if task.Revision != continuation.ExpectedRevision || task.State != storage.ConversationTaskReady ||
		(task.Source != storage.ConversationTaskSourceChat && task.Source != storage.ConversationTaskSourceLegacy) {
		return "", errFullAccessPreparation
	}
	return task.Title, nil
}

func (s *fullAccessState) openProject(ctx context.Context, id string) (*storage.Project, error) {
	if id == "" {
		return nil, nil
	}
	project, err := s.projects.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if project.Closed {
		return nil, errors.New("项目已关闭，无法使用完全访问")
	}
	return project, nil
}

// RevokeFullAccess removes this Run's authority before asking it to stop.
func (s *ChatService) RevokeFullAccess(runID string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	if s.fullAccess == nil {
		return errFullAccessUnavailable
	}
	return s.fullAccess.stop(runID, "revoked", "user_revoked")
}

// ListActiveFullAccess lists currently authorized Runs for a conversation or all active conversations.
func (s *ChatService) ListActiveFullAccess(conversationID string) []FullAccessRunDTO {
	out := make([]FullAccessRunDTO, 0)
	if s.fullAccess == nil {
		return out
	}
	state := s.fullAccess
	state.mu.Lock()
	defer state.mu.Unlock()
	for _, run := range state.active {
		if run.state == "active" && time.Now().Before(run.item.ExpiresAt) && (conversationID == "" || run.item.ConversationID == conversationID) {
			out = append(out, run.item)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ExpiresAt.Before(out[j].ExpiresAt) })
	return out
}

func (s *fullAccessState) stop(id, state, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopRunLocked(s.active[id], state, reason)
}

func (s *fullAccessState) stopRunLocked(run *fullAccessRun, state, reason string) error {
	if run == nil || run.state != "active" {
		return nil
	}
	run.grant.Revoke()
	run.state, run.reason = state, reason
	switch {
	case state == "expired":
		run.cancel(agent.ErrFullAccessExpired)
	case reason == "cancelled" || reason == "shutdown":
		run.cancel(nil)
	default:
		run.cancel(agent.ErrFullAccessRevoked)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	err := s.runs.RevokeFullAccess(ctx, run.item.RunID, state, reason)
	run.receiptError = err != nil
	s.publish(run, state, "needs_review")
	if err != nil {
		return fmt.Errorf("完全访问已撤回，保存回执失败: %w", err)
	}
	return nil
}

func (s *fullAccessState) stopMatching(after func() error, matches func(FullAccessRunDTO) bool, reason string) error {
	if s.pending != nil && matches(FullAccessRunDTO{ConversationID: s.pending.scope.ConversationID, ProjectID: s.pending.scope.ProjectID}) {
		s.clearPendingLocked()
	}
	var err error
	for _, run := range s.active {
		if matches(run.item) {
			err = errors.Join(err, s.stopRunLocked(run, "revoked", reason))
		}
	}
	if after != nil {
		err = errors.Join(err, after())
	}
	return err
}

func (s *fullAccessState) clearPendingLocked() {
	s.pending = nil
	if s.pendingTTL != nil {
		s.pendingTTL.Stop()
		s.pendingTTL = nil
	}
}

func (s *fullAccessState) watch(run *fullAccessRun, operation *lifecycle.Operation, done <-chan agent.RunResult, validate func(context.Context) error) {
	defer operation.Done()
	ctx := operation.Context
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case result := <-done:
			s.finish(run, result)
			return
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				_ = s.stop(run.item.RunID, "expired", "deadline")
			}
			s.finish(run, <-done)
			return
		case <-tick.C:
			if ctx.Err() == nil && validate(ctx) != nil && ctx.Err() == nil {
				_ = s.stop(run.item.RunID, "revoked", "scope_changed")
			}
		}
	}
}

func (s *fullAccessState) finish(run *fullAccessRun, result agent.RunResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if run.state == "active" && !time.Now().Before(run.item.ExpiresAt) && result.Status == storage.StatusCancelled {
		_ = s.stopRunLocked(run, "expired", "deadline")
	}
	run.cancel(nil)
	delete(s.active, run.item.RunID)
	if run.reason == "" {
		run.reason = "run_finished"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	receipt, err := s.runs.GetFullAccess(ctx, run.item.ConversationID, run.item.RunID)
	outcome := "needs_review"
	if err == nil && receipt.FinishedAt != nil {
		outcome = receipt.Outcome
	} else {
		run.receiptError = true
	}
	s.publish(run, "ended", outcome)
}

func (s *fullAccessState) publish(run *fullAccessRun, state, outcome string) {
	if s.bus != nil {
		s.bus.Publish("chat:event", events.StreamEvent{
			ConversationID: run.item.ConversationID, RunID: run.item.RunID, Type: events.EventFullAccessChanged,
			Timestamp: time.Now().UnixMilli(), Payload: events.FullAccessChangedPayload{
				ConversationID: run.item.ConversationID, ProjectID: run.item.ProjectID, RunID: run.item.RunID, State: state,
				Reason: run.reason, Outcome: outcome, ReceiptError: run.receiptError,
			},
		})
	}
}

func fullAccessDigest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}
