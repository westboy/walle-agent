package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"walle-agent/internal/provider"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	workspacepkg "walle-agent/internal/workspace"
)

var errFullAccessChanged = tools.ErrFullAccessScopeChanged

var (
	// ErrFullAccessExpired 表示本轮授权的已签发期限到达。
	ErrFullAccessExpired = errors.New("本轮完全访问已到期")
	// ErrFullAccessRevoked 表示本轮授权已被撤回或其范围失效。
	ErrFullAccessRevoked = errors.New("本轮完全访问已撤回")
)

// FullAccessScope is the server-side snapshot of the authorized execution boundary.
type FullAccessScope struct {
	ConversationID, ProjectID, Workspace, ModelRef, PresetID string
	Endpoint, ModelRevision, ReasoningEffort                 string
	ToolNames                                                []string
	toolCeilings                                             map[string]tools.ToolCeiling
	hostToolNames                                            []string
	hostToolCeilings                                         map[string]tools.ToolCeiling
	hookDigest                                               string
	instructionDigest                                        string
	root                                                     os.FileInfo
	preset                                                   *Preset
	requestedPreset                                          string
	usesConversationModel                                    bool
	conversationPrompt                                       string
	endpoint                                                 *provider.FullAccessModelSnapshot
}

// EvidenceDigest binds the directory and preset to the receipt without retaining raw paths or prompts.
func (s *FullAccessScope) EvidenceDigest() string {
	var mode uint32
	if s.root != nil {
		mode = uint32(s.root.Mode())
	}
	data, _ := json.Marshal(struct {
		Workspace       string
		Mode            uint32
		ModelRef        string
		PresetID        string
		Endpoint        string
		ModelRevision   string
		ReasoningEffort string
		Preset          *Preset
		Tools           map[string]tools.ToolCeiling
		HostTools       map[string]tools.ToolCeiling
		HookDigest      string
		Instruction     string
	}{s.Workspace, mode, s.ModelRef, s.PresetID, s.Endpoint, s.ModelRevision, s.ReasoningEffort,
		s.preset, s.toolCeilings, s.hostToolCeilings, s.hookDigest, s.instructionDigest})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ToolIdentities returns the approved tool identity, risk and registration revision for each name.
func (s *FullAccessScope) ToolIdentities() map[string]tools.ToolCeiling {
	return maps.Clone(s.toolCeilings)
}

// HostToolIdentities returns the six host tools that may access paths outside the workspace.
func (s *FullAccessScope) HostToolIdentities() map[string]tools.ToolCeiling {
	return maps.Clone(s.hostToolCeilings)
}

// HostToolNames returns the authorized host-tool subset for confirmation and audit.
func (s *FullAccessScope) HostToolNames() []string {
	return append([]string(nil), s.hostToolNames...)
}

// HookDigest returns the credential-free digest of matching executable hooks.
func (s *FullAccessScope) HookDigest() string { return s.hookDigest }

// InspectFullAccess resolves and validates a prospective desktop chat Run without starting it.
func (e *Engine) InspectFullAccess(ctx context.Context, conversationID, modelRef, presetID, effort string) (*FullAccessScope, error) {
	if e.registry == nil || e.runRepo == nil || e.resolver == nil || e.approval == nil || e.modelFactory != nil {
		return nil, errors.New("当前运行环境不支持完全访问")
	}
	conv, err := e.convRepo.Get(ctx, conversationID)
	if err != nil {
		return nil, err
	}
	if conv.Archived || conv.CompareGroupID != "" {
		return nil, errors.New("完全访问只支持当前普通聊天对话")
	}
	resolved, err := e.resolver.Resolve(ctx, conversationID)
	if err != nil || resolved.Mode != storage.WorkspaceBound || resolved.Path == "" {
		return nil, errors.New("完全访问需要先为当前对话绑定有效目录")
	}
	root, err := os.Stat(resolved.Path)
	if err != nil || !root.IsDir() {
		return nil, errFullAccessChanged
	}
	usesConversationModel := modelRef == ""
	if usesConversationModel {
		modelRef = conv.ModelID
	}
	providerID, modelID, err := ParseModelRef(modelRef)
	if err != nil {
		return nil, errors.New("请先选择完全访问所用的模型")
	}
	endpoint, err := e.registry.SnapshotFullAccessModel(ctx, providerID, modelID, effort)
	if err != nil {
		return nil, err
	}
	preset, err := e.ResolvePreset(ctx, presetID, conv.PresetID)
	if err != nil {
		return nil, err
	}
	if preset.ID == "chat" || preset.ID == "plan" {
		return nil, errors.New("当前预设不支持完全访问")
	}
	effectivePreset := e.fullAccessEffectivePreset(ctx, preset, resolved.Path, resolved.ProjectID)
	names, ceilings, hostNames, hostCeilings, hookDigest, err := e.fullAccessSnapshot(effectivePreset)
	if err != nil {
		return nil, err
	}
	instructionDigest := e.fullAccessInstructionDigest(ctx, effectivePreset, resolved.Path, names)
	return &FullAccessScope{
		ConversationID: conv.ID, ProjectID: resolved.ProjectID, Workspace: resolved.Path, ModelRef: modelRef, PresetID: preset.ID,
		Endpoint: endpoint.Endpoint, ModelRevision: endpoint.Revision, ReasoningEffort: endpoint.Effort,
		ToolNames: names, toolCeilings: ceilings, hostToolNames: hostNames, hostToolCeilings: hostCeilings, hookDigest: hookDigest,
		instructionDigest: instructionDigest, root: root, preset: preset, requestedPreset: presetID, endpoint: endpoint,
		usesConversationModel: usesConversationModel, conversationPrompt: conv.SystemPrompt,
	}, nil
}

func (e *Engine) fullAccessEffectivePreset(ctx context.Context, preset *Preset, workspace, projectID string) *Preset {
	effective := *preset
	if e.toolReg != nil {
		effective.Tools = e.toolReg.WhitelistForRegisteredWorkspace(preset.Tools, true)
	}
	options := RunOptions{Source: storage.RunSourceChat, Workspace: workspace, WorkspaceBound: true, WorkspaceMode: storage.WorkspaceBound, ProjectID: projectID}
	effective = *e.presetWithProjectContextScope(ctx, &effective, options)
	effective = *e.presetWithDocumentRenderScope(&effective, options)
	return &effective
}

func (e *Engine) fullAccessSnapshot(preset *Preset) ([]string, map[string]tools.ToolCeiling, []string, map[string]tools.ToolCeiling, string, error) {
	entries, err := e.toolReg.SnapshotEffectiveTools(preset.Tools)
	if err != nil {
		return nil, nil, nil, nil, "", err
	}
	if len(entries) == 0 {
		return nil, nil, nil, nil, "", errors.New("当前预设没有启用可授权的工具")
	}
	names := make([]string, 0, len(entries))
	ceilings := make(map[string]tools.ToolCeiling, len(entries))
	hostNames := make([]string, 0)
	hostCeilings := make(map[string]tools.ToolCeiling)
	for _, entry := range entries {
		if tools.IsHostAccessToolName(entry.Name) && !entry.IsHostAccessTool() {
			return nil, nil, nil, nil, "", fmt.Errorf("宿主工具 %q 未通过受控装配注册", entry.Name)
		}
		ceiling := tools.ToolCeiling{Identity: entry.Identity, Version: entry.Version, Revision: entry.Revision, Risk: entry.Risk, PostExecutionReview: entry.PostExecutionReview}
		names = append(names, entry.Name)
		ceilings[entry.Name] = ceiling
		if tools.IsHostAccessToolName(entry.Name) {
			hostNames = append(hostNames, entry.Name)
			hostCeilings[entry.Name] = ceiling
		}
	}
	sort.Strings(names)
	sort.Strings(hostNames)
	hookDigest := ""
	if e.hooks != nil {
		hookDigest = e.hooks.DigestForTools(names)
	}
	return names, ceilings, hostNames, hostCeilings, hookDigest, nil
}

func (e *Engine) fullAccessTools(preset *Preset) ([]string, map[string]tools.ToolCeiling, error) {
	names, ceilings, _, _, _, err := e.fullAccessSnapshot(preset)
	return names, ceilings, err
}

func (e *Engine) fullAccessInstructionDigest(ctx context.Context, preset *Preset, workspace string, toolNames []string) string {
	h := sha256.New()
	progressVersion := storage.ProgressVersionLegacy
	if e.conversationProgress {
		progressVersion = storage.ProgressVersionOrdered
	}
	options := RunOptions{WorkspaceBound: true, progressVersion: progressVersion, stableInstructionOnly: true}
	instruction := e.buildWorkspaceInstructionForRun(ctx, preset, workspace, toolNames, options)
	_, _ = h.Write([]byte(stableInstructionForDigest(instruction)))
	if workspace != "" {
		if data, err := os.ReadFile(filepath.Join(workspace, "AGENTS.md")); err == nil {
			_, _ = h.Write(data)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// stableInstructionForDigest 只绑定授权范围内的稳定指令。
// 运行环境与自动项目简报是观察性信息，会随日期、宿主能力缓存、Git 工作树和地图新鲜度变化；
// 它们不能改变已确认的目录、模型或工具边界，因此不得参与授权摘要。
func stableInstructionForDigest(instruction string) string {
	lines := strings.Split(instruction, "\n")
	filtered := make([]string, 0, len(lines))
	observationalSection := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "## ") {
			observationalSection = trimmed == "## 运行环境" || trimmed == "## 项目执行上下文（自动检测）"
			if observationalSection {
				continue
			}
		}
		if observationalSection {
			continue
		}
		filtered = append(filtered, line)
	}
	return strings.Join(filtered, "\n")
}

// ValidateFullAccess rechecks the original directory identity, model revision and current tool ceiling.
// 只有已确认的边界变化返回 ErrFullAccessScopeChanged；暂时无法核验的错误原样返回，供调用方非致命处理。
func (e *Engine) ValidateFullAccess(ctx context.Context, scope *FullAccessScope) error {
	resolved, err := e.resolver.Resolve(ctx, scope.ConversationID)
	if err != nil {
		if errors.Is(err, workspacepkg.ErrWorkspaceIdentityInvalid) || errors.Is(err, workspacepkg.ErrWorkspaceUnbound) || errors.Is(err, workspacepkg.ErrInvalidWorkspaceMode) {
			return fullAccessScopeChanged(err)
		}
		return fmt.Errorf("复核完全访问工作区失败: %w", err)
	}
	if resolved.Mode != storage.WorkspaceBound || resolved.ProjectID != scope.ProjectID || resolved.Path != scope.Workspace {
		return errFullAccessChanged
	}
	root, err := os.Stat(scope.Workspace)
	if err != nil {
		return fmt.Errorf("复核完全访问目录状态失败: %w", err)
	}
	if !os.SameFile(scope.root, root) {
		return errFullAccessChanged
	}
	conv, err := e.convRepo.Get(ctx, scope.ConversationID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return fullAccessScopeChanged(err)
		}
		return fmt.Errorf("复核完全访问对话失败: %w", err)
	}
	if conv.Archived || conv.CompareGroupID != "" || conv.SystemPrompt != scope.conversationPrompt ||
		(scope.usesConversationModel && conv.ModelID != scope.ModelRef) {
		return errFullAccessChanged
	}
	preset, err := e.ResolvePreset(ctx, scope.requestedPreset, conv.PresetID)
	if err != nil {
		return fullAccessScopeChanged(err)
	}
	current, _ := json.Marshal(preset)
	confirmed, _ := json.Marshal(scope.preset)
	if string(current) != string(confirmed) {
		return errFullAccessChanged
	}
	effectivePreset := e.fullAccessEffectivePreset(ctx, preset, scope.Workspace, scope.ProjectID)
	if _, err := e.toolReg.WhitelistForCeilingsIntersection(effectivePreset.Tools, scope.toolCeilings); err != nil {
		return fullAccessScopeChanged(err)
	}
	if e.fullAccessInstructionDigest(ctx, effectivePreset, scope.Workspace, scope.ToolNames) != scope.instructionDigest {
		return errFullAccessChanged
	}
	if e.hooks != nil && e.hooks.DigestForTools(scope.ToolNames) != scope.hookDigest {
		return errFullAccessChanged
	}
	if err := e.registry.ValidateFullAccessModel(ctx, scope.endpoint); err != nil {
		if errors.Is(err, provider.ErrFullAccessEndpointChanged) {
			return fullAccessScopeChanged(err)
		}
		return fmt.Errorf("复核完全访问模型配置失败: %w", err)
	}
	return nil
}

func fullAccessScopeChanged(cause error) error {
	if cause == nil {
		return errFullAccessChanged
	}
	return withSecondaryDiagnostic(errFullAccessChanged, cause)
}

type fullAccessExecution struct {
	scope               *FullAccessScope
	authorization       storage.FullAccessAuthorization
	finalizeAttachments func([]storage.RunAttachmentRefInput) (string, error)
	validateScope       func(context.Context) error
	onScopeChanged      func()
	grant               *tools.FullAccessGrant
	parentGrant         *tools.FullAccessGrant
	derived             bool
}

// runFullAccess starts only the prepared native desktop scope as a foreground chat.
// Authority becomes available to the tools only after the shared Run transaction succeeds.
func (e *Engine) runFullAccess(ctx context.Context, content string, attachmentIDs []string, scope *FullAccessScope, authorization storage.FullAccessAuthorization,
	finalizeAttachments func([]storage.RunAttachmentRefInput) (string, error),
	validateScope func(context.Context) error, onScopeChanged func(), continuations ...*RunTaskContinuation,
) (*storage.Message, *storage.Message, <-chan RunResult, *tools.FullAccessGrant, bool, error) {
	var continuation *RunTaskContinuation
	if len(continuations) > 0 {
		continuation = continuations[0]
	}
	return e.runFullAccessWithControl(ctx, nil, nil, content, attachmentIDs, scope, authorization, finalizeAttachments, validateScope, onScopeChanged, continuation)
}

func (e *Engine) runFullAccessWithControl(ctx context.Context, reservation *ForegroundReservation, queueClaim *storage.ChatQueueRunClaim,
	content string, attachmentIDs []string, scope *FullAccessScope, authorization storage.FullAccessAuthorization,
	finalizeAttachments func([]storage.RunAttachmentRefInput) (string, error),
	validateScope func(context.Context) error, onScopeChanged func(), continuation *RunTaskContinuation,
) (*storage.Message, *storage.Message, <-chan RunResult, *tools.FullAccessGrant, bool, error) {
	if scope == nil || validateScope == nil || onScopeChanged == nil || e.runRepo == nil {
		return nil, nil, nil, nil, false, errFullAccessChanged
	}
	replayed := false
	execution := &fullAccessExecution{scope: scope, authorization: authorization, finalizeAttachments: finalizeAttachments, validateScope: validateScope, onScopeChanged: onScopeChanged}
	options := RunOptions{
		PinModel: true, ReasoningEffort: scope.ReasoningEffort, EndpointID: scope.endpoint.Revision,
		AttachmentIDs: attachmentIDs,
		fullAccess:    execution, TaskContinuation: continuation, origin: originDesktop, segmentController: e.newDesktopSegmentController(),
		foregroundReservation: reservation, chatQueueClaim: queueClaim, replayed: &replayed,
	}
	user, assistant, done, err := e.run(ctx, scope.ConversationID, content, scope.ModelRef, scope.PresetID, scope.preset, options, false)
	return user, assistant, done, execution.grant, replayed, err
}

func (e *Engine) newFullAccessGrant(runID string, access *fullAccessExecution) (*tools.FullAccessGrant, error) {
	spec := tools.FullAccessGrantSpec{
		ID: access.authorization.ID, RunID: runID, ConversationID: access.scope.ConversationID, ProjectID: access.scope.ProjectID,
		Workspace: access.scope.Workspace, ExpiresAt: access.authorization.ExpiresAt, SessionID: access.authorization.SessionID,
		Authority: e.fullAccessAuthority, Validate: access.validateScope, Tools: access.scope.toolCeilings,
	}
	if access.parentGrant != nil {
		return access.parentGrant.DeriveChild(spec)
	}
	return tools.NewFullAccessGrant(spec)
}
