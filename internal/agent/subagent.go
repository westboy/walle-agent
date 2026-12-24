package agent

import (
	"context"
	"fmt"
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
	ProgressBatchID     string `json:"progressBatchId,omitempty"`
	ProgressCallID      string `json:"progressCallId,omitempty"`
	// M6 T5 增量（D10 只增字段，前端忽略未知字段）：worktree 隔离信息。
	Worktree   string `json:"worktree,omitempty"`
	Branch     string `json:"branch,omitempty"`
	WorktreeID string `json:"worktreeId,omitempty"`
}

// TaskTool 创建 task 工具（中风险：balanced 模式下首次审批）。
func (s *SubagentSpawner) TaskTool() (tool.InvokableTool, error) {
	return utils.InferTool("task", "把一项独立子任务委派给子智能体：子任务在独立会话中执行，返回结果摘要。适合可并行/独立的子问题，不适合需要主上下文的连续推理。", func(ctx context.Context, in taskInput) (string, error) {
		res, err := s.spawnOne(ctx, in, spawnOptions{})
		if err != nil {
			return "", err
		}
		if res.err != nil {
			return "", res.err
		}
		return res.summary, nil
	})
}

// spawn 执行一次子任务派生（阻塞直到子任务完成）。
func (s *SubagentSpawner) spawn(ctx context.Context, in taskInput) (string, error) {
	res, err := s.spawnOne(ctx, in, spawnOptions{})
	if err != nil {
		return "", err
	}
	if res.err != nil {
		return "", res.err
	}
	return res.summary, nil
}

// spawnOne 执行一次子任务派生（阻塞直到子任务完成），可被 task_batch 并发调用。
// 每个子任务使用独立隐藏会话与独立 run，互不占用会话互斥位。
func (s *SubagentSpawner) spawnOne(ctx context.Context, in taskInput, opts spawnOptions) (spawnResult, error) {
	if strings.TrimSpace(in.Brief) == "" {
		tools.ReportToolEffect(ctx, storage.TaskOperationFailed, tools.EffectEvidence{Summary: "子任务参数校验失败", Reason: "invalid_arguments"})
		return spawnResult{}, fmt.Errorf("%w: 子任务简报不能为空", tools.ErrToolInput)
	}
	rc, ok := tools.RunContextFrom(ctx)
	if !ok {
		return spawnResult{}, fmt.Errorf("task 工具调用缺少 run context")
	}

	// 1. 父会话信息（子会话沿用其模型）
	parentConv, err := s.convRepo.Get(ctx, rc.ConversationID)
	if err != nil {
		return spawnResult{}, fmt.Errorf("父对话不存在: %w", err)
	}

	// 2. Git Worktree 隔离（M6 T5）：仅 git 工作区支持显式隔离请求。
	brief := in.Brief
	workspace := rc.Workspace
	var wt *storage.Worktree
	if opts.worktree {
		if s.worktrees == nil {
			return spawnResult{}, fmt.Errorf("当前工作区未启用 Git worktree，未启动隔离子任务")
		}
		if !s.worktrees.SupportsWorkspace(rc.Workspace) {
			return spawnResult{}, fmt.Errorf("当前 Worktree 管理器不支持对话工作区 %q，未启动隔离子任务", rc.Workspace)
		}
		taskID := fmt.Sprintf("subtask-%d", time.Now().UnixNano())
		created, err := s.worktrees.create(ctx, taskID, true)
		if err != nil {
			return spawnResult{}, fmt.Errorf("无法建立请求的 Git worktree，未启动子任务: %w", err)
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
		return spawnResult{}, fmt.Errorf("子任务预设无效: %w", err)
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
		_, _, childWorkspaceIdentity, err = workspacepkg.CanonicalizeDirectoryWithIdentity(workspace)
		if err != nil {
			return spawnResult{}, fmt.Errorf("无法核验子任务工作区身份: %w", err)
		}
	}
	childConv := &storage.Conversation{
		Title:             "[子任务] " + title,
		ModelID:           parentConv.ModelID,
		PresetID:          presetID,
		ProjectID:         parentConv.ProjectID,
		WorkspacePath:     workspace,
		WorkspaceMode:     childWorkspaceMode,
		WorkspaceIdentity: childWorkspaceIdentity,
		Archived:          true,
	}
	if err := s.convRepo.Create(ctx, childConv); err != nil {
		return spawnResult{}, err
	}

	// 5. 子预设先展开所有通配形式，再按精确名称阻断递归和跨 Run 工作项。
	safePreset := *childPreset
	safePreset.Tools, err = filterSubagentTools(s.engine.toolReg, safePreset.Tools)
	if err != nil {
		return spawnResult{}, fmt.Errorf("子任务工具白名单无效: %w", err)
	}
	if rc.ToolCeilings != nil {
		safePreset.Tools, err = s.engine.toolReg.WhitelistForCeilings(safePreset.Tools, rc.ToolCeilings)
		if err != nil {
			return spawnResult{}, err
		}
	}
	safePreset.PermissionMode = tools.StricterPermissionMode(safePreset.PermissionMode, rc.PermissionMode)

	// 5. 启动子 Run 并通知前端
	_, assistantMsg, done, err := s.engine.RunWithPresetAndOptions(ctx, childConv.ID, brief, childConv.ModelID, &safePreset, RunOptions{
		Workspace:         workspace,
		ToolCeilings:      rc.ToolCeilings,
		PermissionCeiling: rc.PermissionMode,
		Source:            storage.RunSourceSubagent,
		ParentRunID:       rc.RunID,
	})
	if err != nil {
		return spawnResult{}, err
	}
	if wt != nil {
		// 回填失败不阻断执行
		_ = s.worktrees.AttachRun(ctx, wt.ID, assistantMsg.RunID, childConv.ID)
	}
	startPayload := subagentEvent{ChildRunID: assistantMsg.RunID, ChildConversationID: childConv.ID, Brief: in.Brief}
	if identity, ok := tools.ProgressCallIdentityFromContext(ctx); ok {
		startPayload.ProgressBatchID = identity.BatchID
		startPayload.ProgressCallID = identity.CallID
	}
	if wt != nil {
		startPayload.Worktree = wt.Path
		startPayload.Branch = wt.Branch
		startPayload.WorktreeID = wt.ID
	}
	s.emit(rc, events.EventSubagentStart, startPayload)

	result := <-done

	// 6. 摘要回收
	summary, err := s.lastAssistantText(ctx, childConv.ID)
	if err != nil {
		return spawnResult{}, fmt.Errorf("读取子任务结果: %w", err)
	}
	if summary == "" {
		if result.Err != nil {
			summary = fmt.Sprintf("子任务失败: %v", result.PublicError())
		} else {
			summary = "子任务未产生输出"
		}
	}

	// 7. Worktree diff 摘要并入子任务结果（M6 T5：文件清单 + 增删行数回传主 Agent）
	if wt != nil {
		header := "【Worktree（" + wt.Branch + "）】ID: " + wt.ID + "\n"
		diff, err := s.worktrees.Diff(ctx, wt.ID)
		if err != nil {
			diff = fmt.Sprintf("读取摘要失败，请使用 worktree_review 再检查：%v", err)
		}
		summary = header + diff + "\n\n" + summary
	}

	summary = truncateForSummary(summary)
	endPayload := startPayload
	endPayload.Summary = summary
	s.emit(rc, events.EventSubagentEnd, endPayload)

	return spawnResult{summary: summary, worktreeID: worktreeIDOf(wt), err: result.Err}, nil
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
