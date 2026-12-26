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
	"slices"
	"sort"
	"strings"

	"walle-agent/internal/hooks"
	"walle-agent/internal/provider"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

var errFullAccessChanged = errors.New("完全访问的对话或工具范围已变化，请重新确认")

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
	taskToolNames                                            []string
	taskToolCeilings                                         map[string]tools.ToolCeiling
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
	data, _ := json.Marshal(struct {
		Workspace   string
		Mode        uint32
		Preset      *Preset
		Tools       map[string]tools.ToolCeiling
		TaskTools   map[string]tools.ToolCeiling
		Instruction string
	}{s.Workspace, uint32(s.root.Mode()), s.preset, s.toolCeilings, s.taskToolCeilings, s.instructionDigest})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ToolIdentities returns the approved tool identity, risk and registration revision for each name.
func (s *FullAccessScope) ToolIdentities() map[string]tools.ToolCeiling {
	out := maps.Clone(s.toolCeilings)
	for name, ceiling := range s.taskToolCeilings {
		out[name] = ceiling
	}
	return out
}

func (s *FullAccessScope) hostToolIdentities() map[string]tools.ToolCeiling {
	return maps.Clone(s.toolCeilings)
}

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
	names, ceilings, err := e.fullAccessTools(preset)
	if err != nil {
		return nil, err
	}
	taskNames, taskCeilings, err := e.fullAccessTaskTools(preset)
	if err != nil {
		return nil, err
	}
	allNames := append(append([]string(nil), names...), taskNames...)
	sort.Strings(allNames)
	instructionDigest := e.fullAccessInstructionDigest(ctx, preset, resolved.Path, allNames)
	return &FullAccessScope{
		ConversationID: conv.ID, ProjectID: resolved.ProjectID, Workspace: resolved.Path, ModelRef: modelRef, PresetID: preset.ID,
		Endpoint: endpoint.Endpoint, ModelRevision: endpoint.Revision, ReasoningEffort: endpoint.Effort,
		ToolNames: allNames, toolCeilings: ceilings, taskToolNames: taskNames, taskToolCeilings: taskCeilings,
		instructionDigest: instructionDigest, root: root, preset: preset, requestedPreset: presetID, endpoint: endpoint,
		usesConversationModel: usesConversationModel, conversationPrompt: conv.SystemPrompt,
	}, nil
}

func (e *Engine) fullAccessTools(preset *Preset) ([]string, map[string]tools.ToolCeiling, error) {
	entries, err := e.toolReg.SnapshotFullAccessTools(preset.Tools)
	if err != nil {
		return nil, nil, err
	}
	if len(entries) == 0 {
		return nil, nil, errors.New("当前预设没有启用可授权的内置工具")
	}
	names := make([]string, 0, len(entries))
	ceilings := make(map[string]tools.ToolCeiling, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name)
		ceilings[entry.Name] = tools.ToolCeiling{Identity: entry.Identity, Version: entry.Version, Revision: entry.Revision, Risk: entry.Risk}
	}
	sort.Strings(names)
	if e.hooks != nil {
		for _, event := range []string{hooks.EventPreToolUse, hooks.EventPostToolUse} {
			if matches := e.hooks.Matching(event, names); len(matches) > 0 {
				return nil, nil, fmt.Errorf("完全访问禁止执行匹配工具 %q 的 %s Hook", matches[0].Matcher, event)
			}
		}
	}
	return names, ceilings, nil
}

func (e *Engine) fullAccessTaskTools(preset *Preset) ([]string, map[string]tools.ToolCeiling, error) {
	entries, err := e.toolReg.SnapshotWhitelist(preset.Tools)
	if err != nil {
		return nil, nil, err
	}
	names := make([]string, 0)
	ceilings := make(map[string]tools.ToolCeiling)
	for _, entry := range entries {
		if !tools.IsRestrictedTaskToolName(entry.Name) {
			continue
		}
		names = append(names, entry.Name)
		ceilings[entry.Name] = tools.ToolCeiling{Identity: entry.Identity, Version: entry.Version, Revision: entry.Revision, Risk: entry.Risk}
	}
	sort.Strings(names)
	return names, ceilings, nil
}

func (e *Engine) fullAccessInstructionDigest(ctx context.Context, preset *Preset, workspace string, toolNames []string) string {
	h := sha256.New()
	progressVersion := storage.ProgressVersionLegacy
	if e.conversationProgress {
		progressVersion = storage.ProgressVersionOrdered
	}
	options := RunOptions{WorkspaceBound: true, progressVersion: progressVersion}
	instruction := e.buildWorkspaceInstructionForRun(ctx, preset, workspace, toolNames, options)
	_, _ = h.Write([]byte(stableInstructionForDigest(instruction)))
	if workspace != "" {
		if data, err := os.ReadFile(filepath.Join(workspace, "AGENTS.md")); err == nil {
			_, _ = h.Write(data)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// stableInstructionForDigest 排除仅用于观察的新鲜度与日期，避免授权复核因时间推进误判指令变化。
func stableInstructionForDigest(instruction string) string {
	lines := strings.Split(instruction, "\n")
	filtered := make([]string, 0, len(lines))
	section := ""
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "## ") {
			section = trimmed
		}
		if section == "## 运行环境" && strings.HasPrefix(trimmed, "当前日期：") {
			continue
		}
		if section == "## 项目执行上下文（自动检测）" && strings.HasPrefix(trimmed, "freshness:") {
			continue
		}
		filtered = append(filtered, line)
	}
	return strings.Join(filtered, "\n")
}

// ValidateFullAccess rechecks the original directory identity, model revision and current tool ceiling.
func (e *Engine) ValidateFullAccess(ctx context.Context, scope *FullAccessScope) error {
	resolved, err := e.resolver.Resolve(ctx, scope.ConversationID)
	if err != nil || resolved.Mode != storage.WorkspaceBound || resolved.ProjectID != scope.ProjectID || resolved.Path != scope.Workspace {
		return errFullAccessChanged
	}
	root, err := os.Stat(scope.Workspace)
	if err != nil || !os.SameFile(scope.root, root) {
		return errFullAccessChanged
	}
	conv, err := e.convRepo.Get(ctx, scope.ConversationID)
	if err != nil || conv.Archived || conv.CompareGroupID != "" || conv.SystemPrompt != scope.conversationPrompt ||
		(scope.usesConversationModel && conv.ModelID != scope.ModelRef) {
		return errFullAccessChanged
	}
	preset, err := e.ResolvePreset(ctx, scope.requestedPreset, conv.PresetID)
	if err != nil {
		return errFullAccessChanged
	}
	current, _ := json.Marshal(preset)
	confirmed, _ := json.Marshal(scope.preset)
	if string(current) != string(confirmed) {
		return errFullAccessChanged
	}
	_, ceiling, err := e.fullAccessTools(preset)
	if err != nil {
		return err
	}
	if !maps.Equal(ceiling, scope.toolCeilings) {
		return errFullAccessChanged
	}
	taskNames, taskCeilings, err := e.fullAccessTaskTools(preset)
	if err != nil {
		return errFullAccessChanged
	}
	if !maps.Equal(taskCeilings, scope.taskToolCeilings) || !slices.Equal(taskNames, scope.taskToolNames) {
		return errFullAccessChanged
	}
	if e.fullAccessInstructionDigest(ctx, preset, scope.Workspace, scope.ToolNames) != scope.instructionDigest {
		return errFullAccessChanged
	}
	return e.registry.ValidateFullAccessModel(ctx, scope.endpoint)
}

type fullAccessExecution struct {
	scope               *FullAccessScope
	authorization       storage.FullAccessAuthorization
	finalizeAttachments func([]storage.RunAttachmentRefInput) (string, error)
	validateScope       func(context.Context) error
	onScopeChanged      func()
	grant               *tools.FullAccessGrant
}

// runFullAccess starts only the prepared native desktop scope as a foreground chat.
// Authority becomes available to the tools only after the shared Run transaction succeeds.
func (e *Engine) runFullAccess(ctx context.Context, content string, attachmentIDs []string, scope *FullAccessScope, authorization storage.FullAccessAuthorization,
	finalizeAttachments func([]storage.RunAttachmentRefInput) (string, error),
	validateScope func(context.Context) error, onScopeChanged func(), continuations ...*RunTaskContinuation,
) (*storage.Message, *storage.Message, <-chan RunResult, *tools.FullAccessGrant, error) {
	if scope == nil || validateScope == nil || onScopeChanged == nil || e.runRepo == nil {
		return nil, nil, nil, nil, errFullAccessChanged
	}
	execution := &fullAccessExecution{scope: scope, authorization: authorization, finalizeAttachments: finalizeAttachments, validateScope: validateScope, onScopeChanged: onScopeChanged}
	var continuation *RunTaskContinuation
	if len(continuations) > 0 {
		continuation = continuations[0]
	}
	user, assistant, done, err := e.run(ctx, scope.ConversationID, content, scope.ModelRef, scope.PresetID, scope.preset, RunOptions{
		PinModel: true, ReasoningEffort: scope.ReasoningEffort, EndpointID: scope.endpoint.Revision,
		AttachmentIDs: attachmentIDs,
		fullAccess:    execution, TaskContinuation: continuation, origin: originDesktop, segmentController: e.newDesktopSegmentController(),
	}, false)
	return user, assistant, done, execution.grant, err
}

func (e *Engine) newFullAccessGrant(runID string, access *fullAccessExecution) (*tools.FullAccessGrant, error) {
	return tools.NewFullAccessGrant(tools.FullAccessGrantSpec{
		ID: access.authorization.ID, RunID: runID, ConversationID: access.scope.ConversationID, ProjectID: access.scope.ProjectID,
		Workspace: access.scope.Workspace, ExpiresAt: access.authorization.ExpiresAt, SessionID: access.authorization.SessionID,
		Authority: e.fullAccessAuthority, Validate: access.validateScope, Tools: access.scope.hostToolIdentities(),
	})
}
