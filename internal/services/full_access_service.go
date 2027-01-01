package services

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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
const fullAccessScopeVersion = 2

var (
	errFullAccessUnavailable = errors.New("当前应用实例不支持完全访问")
	errFullAccessPreparation = errors.New("完全访问确认已失效，请重新发送并确认")
	errFullAccessSession     = errors.New("完全访问会话授权已失效，请重新确认")
)

// FullAccessInput is the exact ordinary chat request to be confirmed.
type FullAccessInput struct {
	ConversationID   string   `json:"conversationId"`
	Content          string   `json:"content"`
	ModelRef         string   `json:"modelRef"`
	PresetID         string   `json:"presetId"`
	ReasoningEffort  string   `json:"reasoningEffort"`
	AttachmentIDs    []string `json:"attachmentIds,omitempty"`
	TaskID           string   `json:"taskId,omitempty"`
	LegacyRunID      string   `json:"legacyRunId,omitempty"`
	RequestID        string   `json:"requestId,omitempty"`
	ExpectedRevision int64    `json:"expectedRevision,omitempty"`
	Action           string   `json:"action,omitempty"`
}

// FullAccessSessionInput 描述显式使用当前会话完全访问授权的一次发送。
type FullAccessSessionInput struct {
	ConversationID   string   `json:"conversationId"`
	SessionID        string   `json:"sessionId"`
	RequestID        string   `json:"requestId"`
	Content          string   `json:"content"`
	ModelRef         string   `json:"modelRef"`
	PresetID         string   `json:"presetId"`
	ReasoningEffort  string   `json:"reasoningEffort"`
	AttachmentIDs    []string `json:"attachmentIds,omitempty"`
	TaskID           string   `json:"taskId,omitempty"`
	LegacyRunID      string   `json:"legacyRunId,omitempty"`
	Action           string   `json:"action,omitempty"`
	ExpectedRevision int64    `json:"expectedRevision,omitempty"`
}

// FullAccessPreviewDTO is the credential-free confirmation snapshot for one request.
type FullAccessPreviewDTO struct {
	ID                string                   `json:"id"`
	ConversationID    string                   `json:"conversationId"`
	ConversationTitle string                   `json:"conversationTitle"`
	TaskTitle         string                   `json:"taskTitle,omitempty"`
	ProjectID         string                   `json:"projectId"`
	ProjectName       string                   `json:"projectName"`
	Workspace         string                   `json:"workspace"`
	ModelRef          string                   `json:"modelRef"`
	Endpoint          string                   `json:"endpoint"`
	PresetID          string                   `json:"presetId"`
	Tools             []string                 `json:"tools"`
	Attachments       []storage.AttachmentInfo `json:"attachments,omitempty"`
	ExpiresAt         time.Time                `json:"expiresAt"`
	SessionReuse      bool                     `json:"sessionReuse"`
}

// FullAccessRunDTO locates an active grant without exposing a confirmation reference.
type FullAccessRunDTO struct {
	RunID          string     `json:"runId"`
	ConversationID string     `json:"conversationId"`
	ProjectID      string     `json:"projectId"`
	SessionID      string     `json:"sessionId,omitempty"`
	ExpiresAt      *time.Time `json:"expiresAt,omitempty"`
}

// FullAccessAvailabilityDTO 是供界面展示的安全能力状态，不包含底层系统错误或宿主路径。
type FullAccessAvailabilityDTO struct {
	Available  bool      `json:"available"`
	ReasonCode string    `json:"reasonCode,omitempty"`
	Message    string    `json:"message,omitempty"`
	Retryable  bool      `json:"retryable"`
	CheckedAt  time.Time `json:"checkedAt"`
}

// FullAccessSessionDTO 是当前进程内可撤回的会话授权视图。
type FullAccessSessionDTO struct {
	ID             string     `json:"id"`
	ConversationID string     `json:"conversationId"`
	ProjectID      string     `json:"projectId,omitempty"`
	FirstRunID     string     `json:"firstRunId"`
	State          string     `json:"state"`
	Reason         string     `json:"reason,omitempty"`
	ConfirmedAt    time.Time  `json:"confirmedAt"`
	FinishedAt     *time.Time `json:"finishedAt,omitempty"`
	Revision       int64      `json:"revision"`
	ActiveRunID    string     `json:"activeRunId,omitempty"`
}

type fullAccessEvidence struct {
	ModelRef        string                          `json:"modelRef"`
	Endpoint        string                          `json:"endpoint"`
	ModelRevision   string                          `json:"modelRevision"`
	PresetID        string                          `json:"presetId"`
	Tools           []string                        `json:"tools"`
	HostTools       []string                        `json:"hostTools"`
	ScopeVersion    int                             `json:"scopeVersion"`
	HookDigest      string                          `json:"hookDigest,omitempty"`
	ScopeDigest     string                          `json:"scopeDigest"`
	MessageDigest   string                          `json:"messageDigest"`
	AttachmentIDs   []string                        `json:"attachmentIds,omitempty"`
	AttachmentRefs  []storage.RunAttachmentRefInput `json:"attachmentRefs,omitempty"`
	TaskDigest      string                          `json:"taskDigest,omitempty"`
	ReasoningEffort string                          `json:"reasoningEffort,omitempty"`
	ToolIdentities  map[string]tools.ToolCeiling    `json:"toolIdentities"`
}

type fullAccessPreparation struct {
	preview        FullAccessPreviewDTO
	content        string
	attachmentIDs  []string
	attachmentRefs []storage.RunAttachmentRefInput
	scope          *agent.FullAccessScope
	continuation   *agent.RunTaskContinuation
}

type fullAccessRun struct {
	item         FullAccessRunDTO
	state        string
	reason       string
	receiptError bool
	grant        *tools.FullAccessGrant
	cancel       context.CancelCauseFunc
}

type fullAccessRequestReplay struct {
	digest string
	result SendResult
}

type fullAccessSession struct {
	id, conversationID, projectID, scopeDigest string
	firstRunID                                 string
	revision                                   int64
	scope                                      *agent.FullAccessScope
	requests                                   map[string]fullAccessRequestReplay
}

type fullAccessState struct {
	mu                     sync.Mutex
	gate                   sync.RWMutex
	conversationGates      map[string]*sync.Mutex
	chat                   *ChatService
	projects               *storage.ProjectRepo
	runs                   *storage.RunRepo
	bus                    *eventbus.Bus
	confirm                func(context.Context, FullAccessPreviewDTO, string) bool
	shellProbe             func() (reasonCode, message string, retryable bool, err error)
	validateScope          func(context.Context, *agent.FullAccessScope) error
	stopping               bool
	pending                *fullAccessPreparation
	pendingTTL             *time.Timer
	confirming             bool
	active                 map[string]*fullAccessRun
	sessions               map[string]*fullAccessSession
	sessionsByConversation map[string]string
	sessionReuse           bool
}

// ConfigureFullAccessStorage wires repository ownership without enabling native confirmation.
func ConfigureFullAccessStorage(chat *ChatService, projects *ProjectService, projectRepo *storage.ProjectRepo, runRepo *storage.RunRepo, bus *eventbus.Bus) {
	state := &fullAccessState{
		chat: chat, projects: projectRepo, runs: runRepo, bus: bus,
		active: make(map[string]*fullAccessRun), sessions: make(map[string]*fullAccessSession),
		sessionsByConversation: make(map[string]string), conversationGates: make(map[string]*sync.Mutex),
	}
	if chat != nil && chat.engine != nil {
		state.validateScope = chat.engine.ValidateFullAccess
	}
	chat.fullAccess = state
	projects.fullAccess = state
}

// lockConversation 让同一会话的 Run 启动与撤回保持原子，同时允许不同会话并行准备。
// 先取会话锁再取全局读锁，避免同会话排队者延长停机等待；全局读锁只覆盖实际准入临界区。
func (s *fullAccessState) lockConversation(conversationID string) func() {
	s.mu.Lock()
	if s.conversationGates == nil {
		s.conversationGates = make(map[string]*sync.Mutex)
	}
	gate := s.conversationGates[conversationID]
	if gate == nil {
		gate = &sync.Mutex{}
		s.conversationGates[conversationID] = gate
	}
	s.mu.Unlock()
	gate.Lock()
	s.gate.RLock()
	return func() {
		s.gate.RUnlock()
		gate.Unlock()
	}
}

// ConfigureFullAccessShellProbe 装配平台安全探测；确认路由启用后不可替换，避免运行时绕过边界。
func ConfigureFullAccessShellProbe(chat *ChatService, probe func() (reasonCode, message string, retryable bool, err error)) error {
	if chat == nil || chat.fullAccess == nil || probe == nil {
		return errFullAccessUnavailable
	}
	state := chat.fullAccess
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.confirm != nil || state.shellProbe != nil || state.stopping {
		return errors.New("完全访问安全探测已装配，不能替换")
	}
	state.shellProbe = probe
	return nil
}

// EnableDesktopFullAccess enables the sole trusted confirmation callback on the native window.
func EnableDesktopFullAccess(chat *ChatService, confirm func(context.Context, FullAccessPreviewDTO, string) bool) error {
	if chat == nil || chat.fullAccess == nil || confirm == nil {
		return errFullAccessUnavailable
	}
	state := chat.fullAccess
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.stopping {
		return errFullAccessUnavailable
	}
	if state.shellProbe == nil {
		return errors.New("完全访问安全探测尚未装配")
	}
	if state.confirm != nil {
		return errors.New("完全访问确认入口已绑定，不能重复装配")
	}
	state.confirm = confirm
	return nil
}

// EnableDesktopFullAccessSessions 在桌面原生确认与前端闭环就绪后启用会话复用。
// 普通聊天入口不会仅凭会话 ID 自动提权。
func EnableDesktopFullAccessSessions(chat *ChatService) error {
	if chat == nil || chat.fullAccess == nil {
		return errFullAccessUnavailable
	}
	state := chat.fullAccess
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.stopping {
		return errFullAccessUnavailable
	}
	if state.sessionReuse {
		return nil
	}
	state.sessionReuse = true
	return nil
}

// StopDesktopFullAccess prevents new confirmations and revokes live grants on desktop shutdown.
func StopDesktopFullAccess(chat *ChatService) error {
	if chat == nil || chat.fullAccess == nil {
		return nil
	}
	state := chat.fullAccess
	state.gate.Lock()
	defer state.gate.Unlock()
	state.mu.Lock()
	defer state.mu.Unlock()
	state.stopping = true
	state.confirm = nil
	return state.stopMatchingLocked(nil, func(FullAccessRunDTO) bool { return true }, "shutdown")
}

// FullAccessAvailable 判断原生确认路由与受管 Shell 边界当前是否同时可用。
func (s *ChatService) FullAccessAvailable() bool {
	return s.GetFullAccessAvailability().Available
}

// GetFullAccessAvailability 返回可公开的安全能力状态；底层错误仅由装配层记录到本机日志。
func (s *ChatService) GetFullAccessAvailability() FullAccessAvailabilityDTO {
	checkedAt := time.Now().UTC()
	unavailable := func(reasonCode, message string, retryable bool) FullAccessAvailabilityDTO {
		return FullAccessAvailabilityDTO{ReasonCode: reasonCode, Message: message, Retryable: retryable, CheckedAt: checkedAt}
	}
	if s == nil || s.fullAccess == nil {
		return unavailable("not_configured", "完全访问尚未装配", false)
	}
	state := s.fullAccess
	state.mu.Lock()
	if state.stopping {
		state.mu.Unlock()
		return unavailable("shutting_down", "应用正在关闭", false)
	}
	probe := state.shellProbe
	state.mu.Unlock()
	if probe == nil {
		return unavailable("shell_probe_unbound", "完全访问安全探测尚未装配", false)
	}

	reasonCode, message, retryable, err := probe()
	if reasonCode != "" || err != nil {
		if reasonCode == "" {
			reasonCode, message, retryable = "shell_probe_failed", "完全访问暂不可用，请稍后重试", true
		}
		return unavailable(reasonCode, message, retryable)
	}

	state.mu.Lock()
	defer state.mu.Unlock()
	if state.stopping {
		return unavailable("shutting_down", "应用正在关闭", false)
	}
	if state.confirm == nil {
		return unavailable("desktop_route_unbound", "当前应用实例未启用完全访问", false)
	}
	return FullAccessAvailabilityDTO{Available: true, CheckedAt: checkedAt}
}

// RecheckFullAccessSessions 在配置或工具注册变化后立即复核活跃会话授权。
func (s *ChatService) RecheckFullAccessSessions() {
	if s.fullAccess != nil {
		s.fullAccess.recheckSessions()
	}
}

// PrepareFullAccess freezes the message and its verified execution context for confirmation.
func (s *ChatService) PrepareFullAccess(input FullAccessInput) (*FullAccessPreviewDTO, error) {
	if !s.FullAccessAvailable() {
		return nil, errFullAccessUnavailable
	}
	if strings.TrimSpace(input.Content) == "" && len(input.AttachmentIDs) == 0 {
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
		continuation, err = taskContinuation(input.TaskID, input.LegacyRunID, input.RequestID, input.Action, input.ExpectedRevision, input.AttachmentIDs)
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
	providerID, modelID, err := agent.ParseModelRef(scope.ModelRef)
	if err != nil {
		return nil, err
	}
	attachmentPlan, err := s.engine.InspectAttachments(op.Context, input.ConversationID, providerID, modelID, input.Content, input.AttachmentIDs)
	if err != nil {
		return nil, err
	}
	state := s.fullAccess
	state.mu.Lock()
	defer state.mu.Unlock()
	preview := FullAccessPreviewDTO{
		ID: uuid.NewString(), ConversationID: scope.ConversationID, ConversationTitle: conv.Title, ProjectID: scope.ProjectID, TaskTitle: taskTitle,
		Workspace: scope.Workspace, ModelRef: scope.ModelRef, Endpoint: scope.Endpoint, PresetID: scope.PresetID,
		Tools: append([]string(nil), scope.ToolNames...), Attachments: append([]storage.AttachmentInfo(nil), attachmentPlan.Attachments...),
		ExpiresAt: time.Now().UTC().Add(fullAccessPreparationTTL), SessionReuse: state.sessionReuse,
	}
	if project != nil {
		preview.ProjectName = project.Name
	}
	if state.confirm == nil || op.Context.Err() != nil {
		return nil, errFullAccessUnavailable
	}
	pending := &fullAccessPreparation{
		preview: preview, content: input.Content, attachmentIDs: append([]string(nil), input.AttachmentIDs...),
		attachmentRefs: append([]storage.RunAttachmentRefInput(nil), attachmentPlan.Refs...),
		scope:          scope, continuation: continuation,
	}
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
		confirmationContent := pending.content
		if strings.TrimSpace(confirmationContent) == "" && len(pending.attachmentIDs) > 0 {
			confirmationContent = "（仅附件）"
		}
		accepted = confirm(op.Context, pending.preview, confirmationContent)
	}
	state.mu.Lock()
	state.confirming = false
	if state.pending != pending || state.confirm == nil {
		state.mu.Unlock()
		return nil, errFullAccessPreparation
	}
	state.clearPendingLocked()
	if precheckErr != nil {
		state.mu.Unlock()
		return nil, precheckErr
	}
	if !accepted {
		state.mu.Unlock()
		return nil, nil
	}
	if !time.Now().Before(pending.preview.ExpiresAt) || op.Context.Err() != nil {
		state.mu.Unlock()
		return nil, errFullAccessPreparation
	}
	sessionReuse := state.sessionReuse
	state.mu.Unlock()
	if sessionReuse {
		return s.startConfirmedSessionLocked(op.Context, pending, digest)
	}
	return s.startConfirmedLegacyLocked(op.Context, pending, digest)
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

func (s *ChatService) fullAccessEvidence(scope *agent.FullAccessScope, content string, attachmentIDs []string, attachmentRefs []storage.RunAttachmentRefInput, continuation *agent.RunTaskContinuation) (string, string, error) {
	var taskDigest string
	if continuation != nil {
		taskJSON, err := json.Marshal(continuation)
		if err != nil {
			return "", "", err
		}
		taskDigest = fullAccessDigest(string(taskJSON))
	}
	evidence, err := json.Marshal(fullAccessEvidence{
		ModelRef: scope.ModelRef, Endpoint: scope.Endpoint, ModelRevision: scope.ModelRevision, PresetID: scope.PresetID,
		Tools: scope.ToolNames, HostTools: scope.HostToolNames(), ScopeVersion: fullAccessScopeVersion, HookDigest: scope.HookDigest(),
		ScopeDigest: scope.EvidenceDigest(), MessageDigest: fullAccessDigest(content),
		AttachmentIDs:   append([]string(nil), attachmentIDs...),
		AttachmentRefs:  append([]storage.RunAttachmentRefInput(nil), attachmentRefs...),
		ReasoningEffort: scope.ReasoningEffort, ToolIdentities: scope.ToolIdentities(), TaskDigest: taskDigest,
	})
	return string(evidence), taskDigest, err
}

func (s *ChatService) startConfirmedLegacyLocked(ctx context.Context, pending *fullAccessPreparation, digest string) (*SendResult, error) {
	state := s.fullAccess
	state.mu.Lock()
	confirming := state.confirm != nil
	state.mu.Unlock()
	if !confirming {
		return nil, errFullAccessUnavailable
	}
	if err := s.validateFullAccess(ctx, pending, true); err != nil {
		return nil, err
	}
	evidence, _, err := s.fullAccessEvidence(pending.scope, pending.content, pending.attachmentIDs, pending.attachmentRefs, pending.continuation)
	if err != nil {
		return nil, err
	}
	expires := time.Now().UTC().Add(tools.MaxFullAccessDuration)
	auth := storage.FullAccessAuthorization{ID: uuid.NewString(), PreparationDigest: digest, SnapshotJSON: evidence, ExpiresAt: &expires}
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
	if s.desktopRunner == nil {
		cancel(nil)
		operation.Done()
		return nil, errFullAccessUnavailable
	}
	run := &fullAccessRun{item: FullAccessRunDTO{ConversationID: pending.scope.ConversationID, ProjectID: pending.scope.ProjectID, ExpiresAt: &expires}, state: "active", cancel: cancel}
	onScopeChanged := func() {
		state.mu.Lock()
		defer state.mu.Unlock()
		_ = state.stopRunLocked(run, "revoked", "scope_changed")
	}
	validate := func(validateCtx context.Context) error { return s.validateFullAccess(validateCtx, pending, false) }
	finalizeAttachments := func(refs []storage.RunAttachmentRefInput) (string, error) {
		if !slices.Equal(pending.attachmentRefs, refs) {
			return "", errFullAccessPreparation
		}
		evidence, _, err := s.fullAccessEvidence(pending.scope, pending.content, pending.attachmentIDs, refs, pending.continuation)
		return evidence, err
	}
	user, assistant, done, grant, _, err := s.desktopRunner.RunFullAccess(operation.Context, pending.content, pending.attachmentIDs, pending.scope, auth, finalizeAttachments, validate, onScopeChanged, pending.continuation)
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
	state.mu.Lock()
	state.active[assistant.RunID] = run
	state.mu.Unlock()
	state.publish(run, "active", "pending")
	go state.watch(run, operation, done)
	return &SendResult{RunID: assistant.RunID, UserMessageID: user.ID, AssistantMessageID: assistant.ID}, nil
}

func (s *ChatService) startConfirmedSessionLocked(ctx context.Context, pending *fullAccessPreparation, digest string) (*SendResult, error) {
	if err := s.validateFullAccess(ctx, pending, true); err != nil {
		return nil, err
	}
	evidence, _, err := s.fullAccessEvidence(pending.scope, pending.content, pending.attachmentIDs, pending.attachmentRefs, pending.continuation)
	if err != nil {
		return nil, err
	}
	state := s.fullAccess
	releaseConversation := state.lockConversation(pending.scope.ConversationID)
	defer releaseConversation()
	state.mu.Lock()
	if state.confirm == nil {
		state.mu.Unlock()
		return nil, errFullAccessUnavailable
	}
	state.mu.Unlock()
	sessionID := uuid.NewString()
	scopeDigest := pending.scope.EvidenceDigest()
	session := &fullAccessSession{id: sessionID, conversationID: pending.scope.ConversationID, projectID: pending.scope.ProjectID,
		scopeDigest: scopeDigest, revision: 1, scope: pending.scope, requests: make(map[string]fullAccessRequestReplay)}
	state.mu.Lock()
	if existing := state.sessionsByConversation[session.conversationID]; existing != "" {
		state.mu.Unlock()
		return nil, errFullAccessSession
	}
	state.sessions[sessionID] = session
	state.sessionsByConversation[session.conversationID] = sessionID
	state.mu.Unlock()
	auth := storage.FullAccessAuthorization{ID: uuid.NewString(), PreparationDigest: digest, SnapshotJSON: evidence,
		SessionID: sessionID, ScopeDigest: scopeDigest, CreateSession: true}
	validate := func(validateCtx context.Context) error {
		return s.validateFullAccessSessionContextMode(validateCtx, sessionID, scopeDigest, 1, false)
	}
	finalizeAttachments := func(refs []storage.RunAttachmentRefInput) (string, error) {
		if !slices.Equal(pending.attachmentRefs, refs) {
			return "", errFullAccessPreparation
		}
		evidence, _, err := s.fullAccessEvidence(pending.scope, pending.content, pending.attachmentIDs, refs, pending.continuation)
		return evidence, err
	}
	_, assistant, result, err := s.startFullAccessSessionRun(pending.content, pending.attachmentIDs, pending.scope, auth, finalizeAttachments, validate, pending.continuation, sessionID)
	if err != nil {
		state.mu.Lock()
		delete(state.sessions, sessionID)
		delete(state.sessionsByConversation, session.conversationID)
		state.mu.Unlock()
		return nil, err
	}
	state.mu.Lock()
	if state.sessions[sessionID] == session {
		session.firstRunID = assistant.RunID
	}
	state.mu.Unlock()
	state.publishSession(session, "active", "")
	return result, nil
}

// SendWithFullAccessSession 显式复用当前进程内的会话授权；普通发送接口不会按会话 ID 自动提权。
func (s *ChatService) SendWithFullAccessSession(input FullAccessSessionInput) (*SendResult, error) {
	return s.sendWithFullAccessSessionInternal(input, nil, nil)
}

func (s *ChatService) sendWithFullAccessSessionInternal(input FullAccessSessionInput, reservation *agent.ForegroundReservation, queueClaim *storage.ChatQueueRunClaim) (*SendResult, error) {
	if s.fullAccess == nil || !s.FullAccessAvailable() || s.desktopRunner == nil {
		return nil, errFullAccessUnavailable
	}
	if (strings.TrimSpace(input.Content) == "" && len(input.AttachmentIDs) == 0) || strings.TrimSpace(input.SessionID) == "" || strings.TrimSpace(input.RequestID) == "" || len(input.RequestID) > 128 {
		return nil, errFullAccessPreparation
	}
	attachmentIDs := append([]string(nil), input.AttachmentIDs...)
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	if err := s.requireNoActivePlan(op.Context, input.ConversationID); err != nil {
		return nil, err
	}
	if reservation == nil && s.engine.IsBusy(input.ConversationID) {
		return nil, errors.New("当前对话已有运行中的任务")
	}
	var continuation *agent.RunTaskContinuation
	if input.TaskID != "" || input.LegacyRunID != "" || input.ExpectedRevision != 0 || input.Action != "" {
		continuation, err = taskContinuation(input.TaskID, input.LegacyRunID, input.RequestID, input.Action, input.ExpectedRevision, input.AttachmentIDs)
		if err != nil {
			return nil, err
		}
		if input.TaskID != "" {
			if s.taskRepo == nil {
				return nil, errTaskUnavailable
			}
			task, err := s.taskRepo.Get(op.Context, input.ConversationID, input.TaskID)
			if err != nil {
				return nil, err
			}
			if task.Source == storage.ConversationTaskSourcePlan || task.Source == storage.ConversationTaskSourceGoal {
				return nil, errors.New("请从原计划或目标入口继续")
			}
		}
	}
	state := s.fullAccess
	state.mu.Lock()
	if state.confirm == nil {
		state.mu.Unlock()
		return nil, errFullAccessUnavailable
	}
	session := state.sessions[input.SessionID]
	if !state.sessionReuse || session == nil || session.conversationID != input.ConversationID || state.sessionsByConversation[input.ConversationID] != input.SessionID {
		state.mu.Unlock()
		return nil, errFullAccessSession
	}
	sessionID, sessionRevision := session.id, session.revision
	sessionScopeDigest := session.scopeDigest
	requestJSON, err := json.Marshal(input)
	if err != nil {
		state.mu.Unlock()
		return nil, err
	}
	digest := fullAccessDigest(input.SessionID + ":" + string(requestJSON))
	if replay, ok := session.requests[input.RequestID]; ok {
		state.mu.Unlock()
		if replay.digest != digest {
			return nil, errors.New("同一请求 ID 已用于不同的完全访问发送")
		}
		result := replay.result
		result.replayed = true
		return &result, nil
	}
	state.mu.Unlock()
	scope, err := s.engine.InspectFullAccess(op.Context, input.ConversationID, input.ModelRef, input.PresetID, input.ReasoningEffort)
	if err != nil {
		return nil, err
	}
	if scope.ProjectID != session.projectID || scope.EvidenceDigest() != sessionScopeDigest {
		s.revokeDriftedFullAccessSession(session)
		return nil, errFullAccessSession
	}
	if err := s.validateFullAccessSessionContextMode(op.Context, sessionID, sessionScopeDigest, sessionRevision, true); err != nil {
		if errors.Is(err, errFullAccessSession) || errors.Is(err, tools.ErrFullAccessScopeChanged) {
			s.revokeDriftedFullAccessSession(session)
		}
		return nil, err
	}
	evidence, _, err := s.fullAccessEvidence(scope, input.Content, attachmentIDs, nil, continuation)
	if err != nil {
		return nil, err
	}
	auth := storage.FullAccessAuthorization{ID: uuid.NewString(), PreparationDigest: digest, SnapshotJSON: evidence,
		SessionID: sessionID, ScopeDigest: sessionScopeDigest}
	validate := func(validateCtx context.Context) error {
		return s.validateFullAccessSessionContext(validateCtx, sessionID, sessionScopeDigest, sessionRevision)
	}
	finalizeAttachments := func(refs []storage.RunAttachmentRefInput) (string, error) {
		evidence, _, err := s.fullAccessEvidence(scope, input.Content, attachmentIDs, refs, continuation)
		return evidence, err
	}

	// 慢复核不能占用全局门控；同一会话的最终启动与撤回串行，不同会话互不等待。
	releaseConversation := state.lockConversation(input.ConversationID)
	defer releaseConversation()
	state.mu.Lock()
	current := state.sessions[sessionID]
	if state.confirm == nil || !state.sessionReuse || current != session || current.revision != sessionRevision || current.scopeDigest != sessionScopeDigest {
		state.mu.Unlock()
		return nil, errFullAccessSession
	}
	if replay, ok := current.requests[input.RequestID]; ok {
		state.mu.Unlock()
		if replay.digest != digest {
			return nil, errors.New("同一请求 ID 已用于不同的完全访问发送")
		}
		result := replay.result
		result.replayed = true
		return &result, nil
	}
	state.mu.Unlock()
	_, _, result, err := s.startFullAccessSessionRunWithControl(input.Content, attachmentIDs, scope, auth, finalizeAttachments, validate, continuation, sessionID, reservation, queueClaim)
	if err != nil {
		return nil, err
	}
	state.mu.Lock()
	if current := state.sessions[sessionID]; current == session && current.revision == sessionRevision {
		current.requests[input.RequestID] = fullAccessRequestReplay{digest: digest, result: *result}
	}
	state.mu.Unlock()
	return result, nil
}

func (s *ChatService) revokeDriftedFullAccessSession(session *fullAccessSession) {
	state := s.fullAccess
	releaseConversation := state.lockConversation(session.conversationID)
	defer releaseConversation()
	state.mu.Lock()
	defer state.mu.Unlock()
	if current := state.sessions[session.id]; current == session {
		_ = state.revokeSessionLocked(session, "revoked", "scope_changed")
	}
}

func (s *ChatService) startFullAccessSessionRun(content string, attachmentIDs []string, scope *agent.FullAccessScope, auth storage.FullAccessAuthorization,
	finalizeAttachments func([]storage.RunAttachmentRefInput) (string, error),
	validate func(context.Context) error, continuation *agent.RunTaskContinuation, sessionID string,
) (*storage.Message, *storage.Message, *SendResult, error) {
	return s.startFullAccessSessionRunWithControl(content, attachmentIDs, scope, auth, finalizeAttachments, validate, continuation, sessionID, nil, nil)
}

func (s *ChatService) startFullAccessSessionRunWithControl(content string, attachmentIDs []string, scope *agent.FullAccessScope, auth storage.FullAccessAuthorization,
	finalizeAttachments func([]storage.RunAttachmentRefInput) (string, error),
	validate func(context.Context) error, continuation *agent.RunTaskContinuation, sessionID string,
	reservation *agent.ForegroundReservation, queueClaim *storage.ChatQueueRunClaim,
) (*storage.Message, *storage.Message, *SendResult, error) {
	state := s.fullAccess
	runCtx, cancelCause := context.WithCancelCause(context.Background())
	cancel := func(cause error) { cancelCause(cause) }
	operation, err := beginServiceOperation(s.lifecycle, runCtx)
	if err != nil {
		cancel(nil)
		return nil, nil, nil, err
	}
	run := &fullAccessRun{item: FullAccessRunDTO{ConversationID: scope.ConversationID, ProjectID: scope.ProjectID, SessionID: sessionID}, state: "active", cancel: cancel}
	onScopeChanged := func() {
		go func() {
			_ = s.revokeFullAccessSession(scope.ConversationID, sessionID, "scope_changed")
		}()
	}
	var user, assistant *storage.Message
	var done <-chan agent.RunResult
	var grant *tools.FullAccessGrant
	var replayed bool
	if reservation != nil {
		user, assistant, done, grant, replayed, err = s.desktopRunner.RunFullAccessReserved(operation.Context, reservation, queueClaim, content, attachmentIDs, scope, auth, finalizeAttachments, validate, onScopeChanged, continuation)
	} else {
		user, assistant, done, grant, replayed, err = s.desktopRunner.RunFullAccess(operation.Context, content, attachmentIDs, scope, auth, finalizeAttachments, validate, onScopeChanged, continuation)
	}
	if err != nil {
		cancel(nil)
		operation.Done()
		return nil, nil, nil, err
	}
	result := &SendResult{RunID: assistant.RunID, UserMessageID: user.ID, AssistantMessageID: assistant.ID, replayed: replayed}
	if grant == nil || done == nil {
		cancel(nil)
		operation.Done()
		return user, assistant, result, nil
	}
	run.grant, run.item.RunID = grant, assistant.RunID
	state.mu.Lock()
	state.active[assistant.RunID] = run
	state.mu.Unlock()
	state.publish(run, "active", "pending")
	go state.watch(run, operation, done)
	return user, assistant, result, nil
}

func (s *ChatService) hasActiveFullAccessSession(conversationID, sessionID string) bool {
	if s.fullAccess == nil || conversationID == "" || sessionID == "" {
		return false
	}
	state := s.fullAccess
	state.mu.Lock()
	defer state.mu.Unlock()
	session := state.sessions[sessionID]
	return state.sessionReuse && session != nil && session.conversationID == conversationID && state.sessionsByConversation[conversationID] == sessionID
}

func (s *ChatService) validateFullAccessSessionContext(ctx context.Context, sessionID, scopeDigest string, revision int64) error {
	return s.validateFullAccessSessionContextMode(ctx, sessionID, scopeDigest, revision, true)
}

func (s *ChatService) validateFullAccessSessionContextMode(ctx context.Context, sessionID, scopeDigest string, revision int64, checkStored bool) error {
	state := s.fullAccess
	state.mu.Lock()
	session := state.sessions[sessionID]
	if !state.sessionReuse || session == nil || session.scopeDigest != scopeDigest || session.revision != revision {
		state.mu.Unlock()
		return errFullAccessSession
	}
	conversationID := session.conversationID
	state.mu.Unlock()

	// 目录、模型、凭据和指令复核可能涉及磁盘与 Keychain，不能占用全局授权锁；
	// 其他会话的可用性查询和授权准备不应因此排队。撤销并发性由末尾状态复核
	// 以及 FullAccessGrant 自身的准入/撤回门控共同保证。
	if checkStored {
		stored, err := state.runs.GetFullAccessSession(ctx, conversationID, sessionID)
		if err != nil || stored.State != "active" || stored.Revision != revision || stored.ScopeDigest != scopeDigest {
			return errFullAccessSession
		}
	}
	validateScope := state.validateScope
	if validateScope == nil {
		validateScope = s.engine.ValidateFullAccess
	}
	if err := validateScope(ctx, session.scope); err != nil {
		return err
	}

	state.mu.Lock()
	defer state.mu.Unlock()
	current := state.sessions[sessionID]
	if !state.sessionReuse || current != session || current.scopeDigest != scopeDigest || current.revision != revision {
		return errFullAccessSession
	}
	return nil
}

// ListFullAccessSessions 返回当前进程内仍有效的会话授权。
func (s *ChatService) ListFullAccessSessions(conversationID string) ([]FullAccessSessionDTO, error) {
	if s.fullAccess == nil {
		return []FullAccessSessionDTO{}, nil
	}
	state := s.fullAccess
	type sessionSnapshot struct {
		session        *fullAccessSession
		id             string
		conversationID string
		scopeDigest    string
		revision       int64
	}
	state.mu.Lock()
	snapshots := make([]sessionSnapshot, 0, len(state.sessions))
	for _, session := range state.sessions {
		if conversationID != "" && session.conversationID != conversationID {
			continue
		}
		snapshots = append(snapshots, sessionSnapshot{
			session: session, id: session.id, conversationID: session.conversationID,
			scopeDigest: session.scopeDigest, revision: session.revision,
		})
	}
	state.mu.Unlock()

	out := make([]FullAccessSessionDTO, 0, len(snapshots))
	for _, snapshot := range snapshots {
		stored, err := state.runs.GetFullAccessSession(context.Background(), snapshot.conversationID, snapshot.id)
		if err != nil || stored.State != "active" {
			continue
		}
		state.mu.Lock()
		current := state.sessions[snapshot.id]
		if current != snapshot.session || current.revision != snapshot.revision || current.scopeDigest != snapshot.scopeDigest || stored.ScopeDigest != snapshot.scopeDigest {
			state.mu.Unlock()
			continue
		}
		item := FullAccessSessionDTO{
			ID: snapshot.id, ConversationID: snapshot.conversationID, ProjectID: current.projectID,
			FirstRunID: current.firstRunID, State: "active", ConfirmedAt: stored.ConfirmedAt, Revision: stored.Revision,
		}
		for _, run := range state.active {
			if run.item.SessionID == snapshot.id && run.state == "active" {
				item.ActiveRunID = run.item.RunID
				break
			}
		}
		state.mu.Unlock()
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// RevokeFullAccessSession 先使进程内授权失效，再取消在途资源并保存历史回执。
func (s *ChatService) RevokeFullAccessSession(conversationID, sessionID string) error {
	return s.revokeFullAccessSession(conversationID, sessionID, "user_revoked")
}

// revokeFullAccessSession 区分用户主动撤回与系统确认范围变化后的自动撤回，避免回执原因误报。
func (s *ChatService) revokeFullAccessSession(conversationID, sessionID, reason string) error {
	if s.fullAccess == nil {
		return errFullAccessUnavailable
	}
	state := s.fullAccess
	releaseConversation := state.lockConversation(conversationID)
	defer releaseConversation()
	state.mu.Lock()
	defer state.mu.Unlock()
	session := state.sessions[sessionID]
	if session == nil || session.conversationID != conversationID {
		stored, err := state.runs.GetFullAccessSession(context.Background(), conversationID, sessionID)
		if errors.Is(err, storage.ErrNotFound) {
			return errFullAccessSession
		}
		if err != nil {
			return err
		}
		if stored.State != "active" {
			return nil
		}
		return errors.New("会话授权内存状态已失效，请重新查询")
	}
	return state.revokeSessionLocked(session, "revoked", reason)
}

func (s *fullAccessState) revokeSessionLocked(session *fullAccessSession, state, reason string) error {
	delete(s.sessions, session.id)
	delete(s.sessionsByConversation, session.conversationID)
	session.revision++
	var revokeErr error
	for _, run := range s.active {
		if run.item.SessionID == session.id && run.state == "active" {
			revokeErr = errors.Join(revokeErr, s.stopRunLocked(run, "revoked", reason))
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	_, err := s.runs.RevokeFullAccessSession(ctx, session.conversationID, session.id, state, reason)
	revokeErr = errors.Join(revokeErr, err)
	s.publishSession(session, state, reason)
	if revokeErr != nil {
		return fmt.Errorf("完全访问已撤回，保存回执失败: %w", revokeErr)
	}
	return nil
}

func (s *fullAccessState) publishSession(session *fullAccessSession, state, reason string) {
	if s.bus == nil {
		return
	}
	s.bus.Publish("chat:event", events.StreamEvent{
		ConversationID: session.conversationID, Type: events.EventFullAccessSessionChanged,
		Timestamp: time.Now().UnixMilli(), Payload: events.FullAccessSessionChangedPayload{
			ConversationID: session.conversationID, SessionID: session.id, State: state, Reason: reason, Revision: session.revision,
		},
	})
}

func (s *fullAccessState) recheckSessions() {
	s.mu.Lock()
	if !s.sessionReuse {
		s.mu.Unlock()
		return
	}
	ids := make([]string, 0, len(s.sessions))
	for id := range s.sessions {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	for _, id := range ids {
		s.mu.Lock()
		session := s.sessions[id]
		if session == nil {
			s.mu.Unlock()
			continue
		}
		scopeDigest, revision := session.scopeDigest, session.revision
		s.mu.Unlock()
		err := s.chat.validateFullAccessSessionContextMode(context.Background(), id, scopeDigest, revision, true)
		if err != nil && (errors.Is(err, errFullAccessSession) || errors.Is(err, tools.ErrFullAccessScopeChanged)) {
			s.chat.revokeDriftedFullAccessSession(session)
		}
	}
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
		active := run.state == "active" && (run.item.SessionID != "" || (run.item.ExpiresAt != nil && time.Now().Before(*run.item.ExpiresAt)))
		if active && (conversationID == "" || run.item.ConversationID == conversationID) {
			out = append(out, run.item)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SessionID != "" || out[j].SessionID != "" {
			return out[i].RunID < out[j].RunID
		}
		if out[i].ExpiresAt == nil {
			return false
		}
		if out[j].ExpiresAt == nil {
			return true
		}
		return out[i].ExpiresAt.Before(*out[j].ExpiresAt)
	})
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
	if run.grant != nil {
		run.grant.Revoke()
	}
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
	s.gate.Lock()
	defer s.gate.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopMatchingLocked(after, matches, reason)
}

func (s *fullAccessState) stopMatchingLocked(after func() error, matches func(FullAccessRunDTO) bool, reason string) error {
	for _, session := range s.sessions {
		if matches(FullAccessRunDTO{ConversationID: session.conversationID, ProjectID: session.projectID, SessionID: session.id}) {
			state := "revoked"
			if reason == "shutdown" {
				state = "interrupted"
			}
			_ = s.revokeSessionLocked(session, state, reason)
		}
	}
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

func (s *fullAccessState) watch(run *fullAccessRun, operation *lifecycle.Operation, done <-chan agent.RunResult) {
	defer operation.Done()
	ctx := operation.Context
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
		}
	}
}

func (s *fullAccessState) finish(run *fullAccessRun, result agent.RunResult) {
	s.mu.Lock()
	run.cancel(nil)
	delete(s.active, run.item.RunID)
	if run.reason == "" {
		run.reason = "run_finished"
	}
	s.mu.Unlock()

	// 回执查询可能等待 SQLite；不能占用全局状态锁阻塞新发送的授权准备。
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	receipt, err := s.runs.GetFullAccess(ctx, run.item.ConversationID, run.item.RunID)
	outcome := "needs_review"
	if err == nil {
		outcome = receipt.Outcome
		if receipt.FinishedAt == nil && receipt.State != "revoked" && receipt.State != "ended" {
			run.receiptError = true
		}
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
				ConversationID: run.item.ConversationID, ProjectID: run.item.ProjectID, RunID: run.item.RunID,
				SessionID: run.item.SessionID, State: state, Reason: run.reason, Outcome: outcome, ReceiptError: run.receiptError,
			},
		})
	}
}

func fullAccessDigest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}
