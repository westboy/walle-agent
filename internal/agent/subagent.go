package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	workspacepkg "walle-agent/internal/workspace"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
)

// 子任务摘要回传上限（防止子任务长输出撑爆父上下文）。
const maxSubagentSummaryChars = 2000

// SubagentSpawner 子智能体派生器：主 Agent 通过 task / task_batch 工具委派独立子任务。
// 子任务在隐藏会话中独立执行（默认 minimal 预设），结果以摘要回填。
type SubagentSpawner struct {
	engine    *Engine
	convRepo  *storage.ConversationRepo
	msgRepo   *storage.MessageRepo
	bus       *eventbus.Bus
	worktrees *WorktreeManager // M6 T5：可选，注入后 task_batch 支持 worktree 隔离
}

// NewSubagentSpawner 创建子智能体派生器。
func NewSubagentSpawner(engine *Engine, convRepo *storage.ConversationRepo, msgRepo *storage.MessageRepo, bus *eventbus.Bus) *SubagentSpawner {
	return &SubagentSpawner{engine: engine, convRepo: convRepo, msgRepo: msgRepo, bus: bus}
}

// UseWorktrees 注入 Worktree 管理器（M6 T5）。
// 无法建立明确请求的独立工作区时，拒绝启动该子任务。
func (s *SubagentSpawner) UseWorktrees(m *WorktreeManager) {
	s.worktrees = m
}

type taskInput struct {
	Brief    string `json:"brief" jsonschema_description:"子任务简报：要完成的具体任务，一句话到一段话"`
	PresetID string `json:"presetId" jsonschema_description:"子任务预设（默认 minimal；不允许使用含 task 工具的预设，防递归）"`
}

// spawnOptions 单次子任务派生的可选参数（M6 T5：worktree 隔离）。
type spawnOptions struct {
	worktree bool
	// progressIdentity 在剥离父工具上下文前按值复制，仅用于父消息展示归属。
	progressIdentity *tools.ProgressCallIdentity
	batchIndex       *int
}

// spawnResult 子任务执行结果（聚合摘要 + worktree 登记 ID）。
type spawnResult struct {
	summary    string
	worktreeID string
	err        error
}

type subagentEvent struct {
	ChildRunID          string `json:"childRunId"`
	ChildConversationID string `json:"childConversationId"`
	Brief               string `json:"brief"`
	Summary             string `json:"summary,omitempty"`
	// Status 为子任务运行状态：start 事件为 "running"，end 事件为 "done" | "failed" | "cancelled"。
	Status string `json:"status"`
	// FailureCode 在子任务未成功结束时透传稳定的 Run failureCode（成功时为空）。
	FailureCode     string `json:"failureCode,omitempty"`
	ProgressBatchID string `json:"progressBatchId,omitempty"`
	ProgressCallID  string `json:"progressCallId,omitempty"`
	// BatchIndex 记录 task_batch 输入序号；并发启动顺序不得改变界面顺序。
	BatchIndex *int `json:"batchIndex,omitempty"`
	// M6 T5 增量（D10 只增字段，前端忽略未知字段）：worktree 隔离信息。
	Worktree   string `json:"worktree,omitempty"`
	Branch     string `json:"branch,omitempty"`
	WorktreeID string `json:"worktreeId,omitempty"`
}

// TaskTool 创建 task 工具（中风险：balanced 模式下首次审批）。
func (s *SubagentSpawner) TaskTool() (tool.InvokableTool, error) {
	return utils.InferTool("task", "把一项独立子任务委派给子智能体：子任务在独立会话中执行，返回结果摘要。适合可并行/独立的子问题，不适合需要主上下文的连续推理。", func(ctx context.Context, in taskInput) (string, error) {
		return s.spawn(ctx, in)
	})
}

// spawn 执行一次子任务派生（阻塞直到子任务完成）。
// 子 Run 启动后的任何终态（含失败、取消、预算/迭代上限）都以摘要文本 + nil 返回父模型，绝不透传子错误链杀死父 Run（§5.7）；
// 启动前预检查/启动失败返回 ErrToolInput/ErrToolNotStarted；已发生外部效果但登记未知的 worktree 失败保留独立 unknown 类型。
func (s *SubagentSpawner) spawn(ctx context.Context, in taskInput) (string, error) {
	res, err := s.spawnOne(ctx, in, spawnOptions{})
	if err != nil {
		return "", subagentPreStartError(ctx, err)
	}
	if strings.TrimSpace(res.summary) == "" {
		res.summary = "子任务已结束，未产生文本摘要。"
	}
	summary := subagentDelegationReceiptSummary(res.err)
	tools.ReportToolEffect(ctx, storage.TaskOperationSucceeded, tools.EffectEvidence{Summary: summary})
	return res.summary, nil
}

func subagentDelegationReceiptSummary(childErr error) string {
	if childErr != nil {
		return "子任务已结束（子 Run 未成功），结果与失败说明摘要已返回模型"
	}
	return "子任务已结束，结果摘要已返回模型"
}

// subagentPreStartError 把子任务启动前错误收敛为非致命工具输入/未启动错误，不回显未脱敏宿主路径或原始内部错误。
func subagentPreStartError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var registrationUnknown *worktreeRegistrationUnknown
	if errors.As(err, &registrationUnknown) {
		return registrationUnknown
	}
	if errors.Is(err, tools.ErrToolInput) || errors.Is(err, tools.ErrToolNotStarted) {
		return err
	}
	return fmt.Errorf("%w: %s", tools.ErrToolNotStarted, storage.DiagnosticErrorText(err))
}

// spawnOne 执行一次子任务派生（阻塞直到子任务完成），可被 task_batch 并发调用。
// 每个子任务使用独立隐藏会话与独立 run，互不占用会话互斥位。
func (s *SubagentSpawner) spawnOne(ctx context.Context, in taskInput, opts spawnOptions) (spawnResult, error) {
	notStarted := func(reason, summary string, cause error) (spawnResult, error) {
		tools.ReportToolNotStarted(ctx, tools.EffectEvidence{Summary: summary, Reason: reason})
		return spawnResult{}, cause
	}
	if strings.TrimSpace(in.Brief) == "" {
		return notStarted("invalid_arguments", "子任务简报为空，未启动子任务", fmt.Errorf("%w: 子任务简报不能为空", tools.ErrToolInput))
	}
	rc, ok := tools.RunContextFrom(ctx)
	if !ok {
		return notStarted("missing_run_context", "缺少运行上下文，未启动子任务", fmt.Errorf("%w: task 工具调用缺少 run context", tools.ErrToolInput))
	}

	// 1. 父会话信息；子任务模型优先沿用父 Run 实际生效的模型。
	parentConv, err := s.convRepo.Get(ctx, rc.ConversationID)
	if err != nil {
		return notStarted("parent_conversation_unavailable", "读取父会话失败，未启动子任务",
			fmt.Errorf("%w: 无法读取父会话信息，未启动子任务: %s", tools.ErrToolNotStarted, storage.DiagnosticErrorText(err)))
	}
	// 会话 model_id 只在创建会话时写入（切换模型不回写），可能仍指向已停用或改址的旧供应商路由；
	// 父 Run 的 model_ref 才是当前运行真实生效的模型。读取不到父 Run 时回退会话 model_id，保持兼容。
	modelRef := parentConv.ModelID
	if rc.RunID != "" && s.engine != nil && s.engine.runRepo != nil {
		if parentRun, runErr := s.engine.runRepo.Get(ctx, rc.RunID); runErr == nil && parentRun != nil && strings.TrimSpace(parentRun.ModelRef) != "" {
			modelRef = strings.TrimSpace(parentRun.ModelRef)
		}
	}

	// 2. Git Worktree 隔离（M6 T5）：仅 git 工作区支持显式隔离请求。
	brief := in.Brief
	workspace := rc.Workspace
	var wt *storage.Worktree
	if opts.worktree {
		if s.worktrees == nil {
			return notStarted("worktree_unavailable", "当前未启用 Git worktree，未启动子任务",
				fmt.Errorf("%w: 当前工作区未启用 Git worktree，未启动隔离子任务", tools.ErrToolNotStarted))
		}
		if !s.worktrees.SupportsWorkspace(rc.Workspace) {
			return notStarted("worktree_unsupported", "当前工作区不支持 Git worktree，未启动子任务",
				fmt.Errorf("%w: 当前 Worktree 管理器不支持对话工作区，未启动隔离子任务", tools.ErrToolNotStarted))
		}
		taskID := fmt.Sprintf("subtask-%d", time.Now().UnixNano())
		created, err := s.worktrees.create(ctx, taskID, true)
		if err != nil {
			var registrationUnknown *worktreeRegistrationUnknown
			if errors.As(err, &registrationUnknown) {
				tools.ReportToolEffect(ctx, storage.TaskOperationUnknown, tools.EffectEvidence{
					Summary: "Git worktree 可能已创建，登记结果待核验", Reason: "worktree_registration_unknown",
				})
				return spawnResult{}, registrationUnknown
			}
			return notStarted("worktree_create_failed", "创建 Git worktree 失败，未启动子任务",
				fmt.Errorf("%w: 无法建立请求的 Git worktree，未启动子任务: %s", tools.ErrToolNotStarted, storage.DiagnosticErrorText(err)))
		}
		wt = created
		defer s.worktrees.release(wt.ID)
		workspace = wt.Path
		brief = fmt.Sprintf("【子任务工作区】文件工具的根目录及 Shell 的初始目录为 `%s`（独立分支 %s）。请使用相对路径并将操作限定在此目录。\n\n%s", wt.Path, wt.Branch, brief)
	}

	// 3. 解析子预设；未知预设必须显式报错，不能静默回退标准预设。
	presetID := in.PresetID
	if presetID == "" {
		presetID = "minimal"
	}
	childPreset, err := s.engine.ResolvePreset(ctx, presetID, "")
	if err != nil {
		return notStarted("invalid_preset", "子任务预设无效，未启动子任务",
			fmt.Errorf("%w: 子任务预设无效: %s", tools.ErrToolInput, storage.DiagnosticErrorText(err)))
	}

	// 4. 创建隐藏子会话（archived=1，不出现在会话列表）
	title := brief
	if runes := []rune(title); len(runes) > 40 {
		title = string(runes[:40]) + "…"
	}
	childWorkspaceMode := storage.WorkspaceUnbound
	var childWorkspaceIdentity string
	if workspace != "" {
		childWorkspaceMode = storage.WorkspaceBound
		canonical, _, identity, err := workspacepkg.CanonicalizeDirectoryWithIdentity(workspace)
		if err != nil {
			return notStarted("workspace_unavailable", "无法核验子任务工作区，未启动子任务",
				fmt.Errorf("%w: 无法核验子任务工作区状态，未启动子任务", tools.ErrToolNotStarted))
		}
		workspace = canonical
		childWorkspaceIdentity = identity
	}
	childConv := &storage.Conversation{
		Title:             "[子任务] " + title,
		ModelID:           modelRef,
		PresetID:          presetID,
		ProjectID:         parentConv.ProjectID,
		WorkspacePath:     workspace,
		WorkspaceMode:     childWorkspaceMode,
		WorkspaceIdentity: childWorkspaceIdentity,
		Archived:          true,
	}
	if err := s.convRepo.Create(ctx, childConv); err != nil {
		return notStarted("create_conversation_failed", "创建子任务会话失败，未启动子任务",
			fmt.Errorf("%w: 创建子任务会话失败，未启动子任务", tools.ErrToolNotStarted))
	}

	// 5. 子预设先展开所有通配形式，再按精确名称阻断递归和跨 Run 工作项。
	safePreset := *childPreset
	safePreset.Tools, err = filterSubagentTools(s.engine.toolReg, safePreset.Tools)
	if err != nil {
		return notStarted("invalid_tool_whitelist", "子任务工具白名单无效，未启动子任务",
			fmt.Errorf("%w: 子任务工具白名单无效: %s", tools.ErrToolInput, storage.DiagnosticErrorText(err)))
	}
	if rc.ToolCeilings != nil {
		safePreset.Tools, err = s.engine.toolReg.WhitelistForCeilings(safePreset.Tools, rc.ToolCeilings)
		if err != nil {
			return notStarted("invalid_tool_ceiling", "子任务工具权限范围无效，未启动子任务",
				fmt.Errorf("%w: 子任务工具权限范围无效", tools.ErrToolInput))
		}
	}
	safePreset.PermissionMode = tools.StricterPermissionMode(safePreset.PermissionMode, rc.PermissionMode)

	// 5. 启动子 Run 并通知前端。剥离父工具回执与展示槽，避免子 Run 内 Hook/工具覆写父 task 的回执或借用父进度身份。
	runOptions := RunOptions{
		Workspace:         workspace,
		ToolCeilings:      rc.ToolCeilings,
		PermissionCeiling: rc.PermissionMode,
		Source:            storage.RunSourceSubagent,
		ParentRunID:       rc.RunID,
	}
	if rc.FullAccess != nil {
		if err := rc.FullAccess.Validate(ctx); err != nil {
			return notStarted("parent_full_access_invalid", "父任务完全访问已失效，未启动子任务", fmt.Errorf("%w: %s", tools.ErrToolNotStarted, storage.DiagnosticErrorText(err)))
		}
		childPreset := *s.engine.presetWithDocumentRenderScope(&safePreset, RunOptions{
			Source: storage.RunSourceSubagent, Workspace: workspace, WorkspaceBound: true, WorkspaceMode: storage.WorkspaceBound, ProjectID: parentConv.ProjectID,
		})
		entries, err := s.engine.toolReg.SnapshotWhitelist(childPreset.Tools)
		if err != nil {
			return notStarted("child_tool_snapshot_failed", "子任务工具快照失败，未启动子任务", fmt.Errorf("%w: %s", tools.ErrToolNotStarted, storage.DiagnosticErrorText(err)))
		}
		names := make([]string, 0, len(entries))
		ceilings := make(map[string]tools.ToolCeiling, len(entries))
		hostNames := make([]string, 0)
		hostCeilings := make(map[string]tools.ToolCeiling)
		for _, entry := range entries {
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
		providerID, modelID, err := ParseModelRef(modelRef)
		if err != nil {
			return notStarted("child_model_invalid", "子任务模型无效，未启动子任务", fmt.Errorf("%w: %s", tools.ErrToolInput, storage.DiagnosticErrorText(err)))
		}
		if s.engine.registry == nil {
			return notStarted("child_model_snapshot_failed", "无法复核子任务模型端点，未启动子任务", fmt.Errorf("%w: 当前运行环境没有模型注册表", tools.ErrToolNotStarted))
		}
		endpoint, err := s.engine.registry.SnapshotFullAccessModel(ctx, providerID, modelID, rc.FullAccessReasoningEffort)
		if err != nil {
			return notStarted("child_model_snapshot_failed", "无法复核子任务模型端点，未启动子任务", fmt.Errorf("%w: %s", tools.ErrToolNotStarted, storage.DiagnosticErrorText(err)))
		}
		if rc.FullAccessModelRef != "" && rc.FullAccessModelRef != modelRef ||
			rc.FullAccessEndpoint != "" && rc.FullAccessEndpoint != endpoint.Endpoint ||
			rc.FullAccessModelRevision != "" && rc.FullAccessModelRevision != endpoint.Revision {
			return notStarted("child_model_route_changed", "子任务模型端点已变化，未启动子任务", fmt.Errorf("%w: 子任务必须沿用父任务确认的模型端点", tools.ErrToolNotStarted))
		}
		childRoot, err := os.Stat(workspace)
		if err != nil {
			return notStarted("child_workspace_invalid", "子任务工作区失效，未启动子任务", fmt.Errorf("%w: %s", tools.ErrToolNotStarted, storage.DiagnosticErrorText(err)))
		}
		hookDigest := ""
		if s.engine.hooks != nil {
			hookDigest = s.engine.hooks.DigestForTools(names)
		}
		childScope := &FullAccessScope{
			ConversationID: childConv.ID, ProjectID: parentConv.ProjectID, Workspace: workspace, ModelRef: modelRef, PresetID: presetID,
			Endpoint: endpoint.Endpoint, ModelRevision: endpoint.Revision, ReasoningEffort: endpoint.Effort,
			ToolNames: names, toolCeilings: ceilings, hostToolNames: hostNames, hostToolCeilings: hostCeilings, hookDigest: hookDigest,
			root: childRoot, preset: &childPreset, requestedPreset: presetID, endpoint: endpoint, conversationPrompt: childConv.SystemPrompt,
		}
		execution := &fullAccessExecution{
			scope: childScope, authorization: storage.FullAccessAuthorization{ID: "derived:" + rc.RunID},
			parentGrant: rc.FullAccess, derived: true,
		}
		execution.validateScope = func(validateCtx context.Context) error {
			if err := rc.FullAccess.Validate(validateCtx); err != nil {
				return err
			}
			return validateSavedTaskWorkspace(validateCtx, workspace, childWorkspaceIdentity)
		}
		execution.onScopeChanged = func() {
			if execution.grant != nil {
				execution.grant.Revoke()
			}
		}
		runOptions.fullAccess = execution
		runOptions.PinModel = true
		runOptions.ReasoningEffort = endpoint.Effort
		runOptions.EndpointID = endpoint.Revision
	}
	_, assistantMsg, done, err := s.engine.RunWithPresetAndOptions(tools.DetachToolInvocationScope(ctx), childConv.ID, brief, modelRef, &safePreset, runOptions)
	if err != nil {
		return notStarted("child_run_start_failed", "子 Run 未能启动", subagentPreStartError(ctx, err))
	}
	if wt != nil {
		// 回填失败不阻断执行
		_ = s.worktrees.AttachRun(ctx, wt.ID, assistantMsg.RunID, childConv.ID)
	}
	identity, hasIdentity := tools.ProgressCallIdentityFromContext(ctx)
	if opts.progressIdentity != nil {
		identity, hasIdentity = *opts.progressIdentity, true
	}
	startPayload := subagentEvent{ChildRunID: assistantMsg.RunID, ChildConversationID: childConv.ID, Brief: in.Brief, Status: "running"}
	if hasIdentity {
		startPayload.ProgressBatchID = identity.BatchID
		startPayload.ProgressCallID = identity.CallID
	}
	if opts.batchIndex != nil {
		batchIndex := *opts.batchIndex
		startPayload.BatchIndex = &batchIndex
	}
	if wt != nil {
		startPayload.Worktree = wt.Path
		startPayload.Branch = wt.Branch
		startPayload.WorktreeID = wt.ID
	}
	s.emit(rc, events.EventSubagentStart, startPayload)

	result := <-done

	// 6. 摘要回收（读取历史失败不杀死父 Run：退化为子 Run 内存累计文本 result.Text）。
	body, textErr := s.lastAssistantText(ctx, childConv.ID)
	if textErr != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return spawnResult{}, ctxErr
		}
		body = ""
	}
	if strings.TrimSpace(body) == "" {
		body = result.Text
	}

	// 7. Worktree diff 摘要只回传主 Agent（M6 T5），不混入 UI 展示摘要。
	var worktreeDiff string
	var worktreeDiffErr error
	if wt != nil {
		worktreeDiff, worktreeDiffErr = s.worktrees.Diff(ctx, wt.ID)
	}
	modelSummary, uiSummary, status, failureCode := subagentSummaries(body, result, wt, worktreeDiff, worktreeDiffErr)

	endPayload := startPayload
	endPayload.Summary = uiSummary
	endPayload.Status = status
	endPayload.FailureCode = failureCode
	s.emit(rc, events.EventSubagentEnd, endPayload)

	return spawnResult{summary: modelSummary, worktreeID: worktreeIDOf(wt), err: result.Err}, nil
}

// subagentSummaries 拆分给父模型的工具返回摘要与给 UI 的展示摘要。
// modelSummary 保留 worktree header/diff 与失败防盲重放指引；uiSummary 只含子任务正文与干净中文原因。
func subagentSummaries(body string, result RunResult, wt *storage.Worktree, worktreeDiff string, worktreeDiffErr error) (modelSummary, uiSummary, status, failureCode string) {
	base := strings.TrimSpace(body)
	modelSummary = base
	if result.Err != nil {
		reason := "子任务未正常完成"
		if publicErr := result.PublicError(); publicErr != nil && strings.TrimSpace(publicErr.Error()) != "" {
			reason = publicErr.Error()
		}
		notice := fmt.Sprintf("[子任务未正常完成：%s；以上为该子任务已产生的文本与执行记录，请核对后继续，不要盲目原样重放]", reason)
		if base == "" {
			modelSummary = notice
		} else {
			modelSummary += "\n\n" + notice
		}
	} else if base == "" {
		modelSummary = "子任务未产生输出"
	}
	if wt != nil {
		header := "【Worktree（" + wt.Branch + "）】ID: " + wt.ID + "\n"
		diff := worktreeDiff
		if worktreeDiffErr != nil {
			diff = fmt.Sprintf("读取摘要失败，请使用 worktree_review 再检查：%v", worktreeDiffErr)
		}
		modelSummary = header + diff + "\n\n" + modelSummary
	}

	failed := result.Err != nil || result.Status == storage.StatusError || result.Status == storage.StatusCancelled
	if !failed {
		status = "done"
		if base == "" {
			uiSummary = "子任务已完成，未留下文本说明。"
		} else {
			uiSummary = base
		}
	} else {
		if errors.Is(result.Err, context.Canceled) || result.Status == storage.StatusCancelled {
			status = "cancelled"
		} else {
			status = "failed"
		}
		failureCode = string(result.FailureCode)
		reasonText := "子任务执行未完成"
		if publicErr := result.PublicError(); publicErr != nil && strings.TrimSpace(publicErr.Error()) != "" {
			reasonText = publicErr.Error()
		}
		if base == "" {
			uiSummary = "子任务未完成：" + reasonText
		} else {
			uiSummary = base + "\n\n子任务未完成：" + reasonText
		}
	}
	return truncateForSummary(modelSummary), truncateForSummary(uiSummary), status, failureCode
}

// worktreeIDOf 取 worktree 登记 ID（无隔离时为空串）。
func worktreeIDOf(wt *storage.Worktree) string {
	if wt == nil {
		return ""
	}
	return wt.ID
}

// emit 以父 Run 的上下文推送子智能体事件（前端按 messageId 嵌套展示）。
func (s *SubagentSpawner) emit(rc *tools.RunContext, t events.EventType, payload any) {
	s.bus.Publish("chat:event", events.StreamEvent{
		ConversationID: rc.ConversationID,
		MessageID:      rc.MessageID,
		RunID:          rc.RunID,
		Type:           t,
		Seq:            0,
		Payload:        payload,
		Timestamp:      time.Now().UnixMilli(),
	})
}

func (s *SubagentSpawner) lastAssistantText(ctx context.Context, conversationID string) (string, error) {
	history, err := s.msgRepo.ListByConversation(ctx, conversationID)
	if err != nil {
		return "", fmt.Errorf("读取子任务历史: %w", err)
	}
	for i := len(history) - 1; i >= 0; i-- {
		m := history[i]
		if m.Message.Role != storage.RoleAssistant {
			continue
		}
		var sb strings.Builder
		for _, p := range m.Parts {
			if p.Type == storage.PartText {
				sb.WriteString(p.Content)
			}
		}
		if sb.Len() > 0 {
			return sb.String(), nil
		}
	}
	return "", nil
}

// filterSubagentTools 先按注册表语义展开白名单，再排除递归派生和跨 Run 工作项工具。
func filterSubagentTools(reg *tools.Registry, requested []string) ([]string, error) {
	// 工作项工具会在下一步被排除；显式名称不必先注册，避免子智能体预设因宿主未装配任务工具而失败。
	filteredRequest := make([]string, 0, len(requested))
	for _, name := range requested {
		if !isSubagentExcludedTool(name) {
			filteredRequest = append(filteredRequest, name)
		}
	}
	entries, err := reg.SnapshotWhitelist(filteredRequest)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		if isSubagentExcludedTool(entry.Name) {
			continue
		}
		out = append(out, entry.Name)
	}
	return out, nil
}

func isSubagentExcludedTool(name string) bool {
	switch name {
	case "task", "task_batch", "TaskCreate", "TaskList", "TaskGet", "TaskUpdate", "TaskComplete":
		return true
	default:
		return false
	}
}

func truncateForSummary(s string) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= maxSubagentSummaryChars {
		return string(runes)
	}
	return string(runes[:maxSubagentSummaryChars]) + "…（摘要已截断）"
}
