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
// 未注入时 task_batch 的 worktree 请求降级为共享 workspace 执行（M6 D2 降级路径）。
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
}

type subagentEvent struct {
	ChildRunID          string `json:"childRunId"`
	ChildConversationID string `json:"childConversationId"`
	Brief               string `json:"brief"`
	Summary             string `json:"summary,omitempty"`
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
		return res.summary, nil
	})
}

// spawn 执行一次子任务派生（阻塞直到子任务完成）。
func (s *SubagentSpawner) spawn(ctx context.Context, in taskInput) (string, error) {
	res, err := s.spawnOne(ctx, in, spawnOptions{})
	if err != nil {
		return "", err
	}
	return res.summary, nil
}

// spawnOne 执行一次子任务派生（阻塞直到子任务完成），可被 task_batch 并发调用。
// 每个子任务使用独立隐藏会话与独立 run，互不占用会话互斥位。
func (s *SubagentSpawner) spawnOne(ctx context.Context, in taskInput, opts spawnOptions) (spawnResult, error) {
	if strings.TrimSpace(in.Brief) == "" {
		return spawnResult{}, fmt.Errorf("子任务简报不能为空")
	}
	rc, ok := tools.RunContextFrom(ctx)
	if !ok {
		return spawnResult{}, fmt.Errorf("task 工具调用缺少 run context")
	}

	// 1. 父会话信息（子会话沿用其模型）
	parentConv, err := s.convRepo.Get(ctx, rc.ConversationID)
	if err != nil {
		return spawnResult{}, fmt.Errorf("父会话不存在: %w", err)
	}

	// 2. Git Worktree 隔离（M6 T5）：仅 git 工作区生效，否则降级共享执行
	brief := in.Brief
	var wt *storage.Worktree
	if opts.worktree && s.worktrees != nil && s.worktrees.IsGitRepo() {
		taskID := fmt.Sprintf("subtask-%d", time.Now().UnixNano())
		created, err := s.worktrees.Create(ctx, taskID)
		if err != nil {
			// 超上限等失败不阻断子任务：降级共享执行并显式提示写冲突风险（M6 D2）
			brief = fmt.Sprintf("【并行写冲突风险】Git worktree 隔离不可用（%v），所有文件操作将在共享工作区进行，请只改动本子任务明确涉及的文件。\n\n%s", err, brief)
		} else {
			wt = created
			brief = fmt.Sprintf("【工作区隔离】所有文件读写操作必须限定在目录 `%s` 内（独立分支 %s），不要改动该目录之外的文件。\n\n%s", wt.Path, wt.Branch, brief)
		}
	} else if opts.worktree {
		brief = fmt.Sprintf("【并行写冲突风险】当前工作区非 git 仓库或无 worktree 支持，所有文件操作将在共享工作区进行，请只改动本子任务明确涉及的文件。\n\n%s", brief)
	}

	// 3. 创建隐藏子会话（archived=1，不出现在会话列表）
	title := brief
	if runes := []rune(title); len(runes) > 40 {
		title = string(runes[:40]) + "…"
	}
	childConv := &storage.Conversation{
		Title:    "[子任务] " + title,
		ModelID:  parentConv.ModelID,
		PresetID: "minimal",
		Archived: true,
	}
	if err := s.convRepo.Create(ctx, childConv); err != nil {
		return spawnResult{}, err
	}

	// 4. 子预设：剔除 task / task_batch，禁止递归派生。
	// "*" 通配先展开为显式列表再剔除，否则防递归无效。
	presetID := in.PresetID
	if presetID == "" {
		presetID = "minimal"
	}
	childPreset := s.engine.Preset(presetID)
	safePreset := *childPreset
	if containsString(safePreset.Tools, "*") {
		safePreset.Tools = s.engine.toolReg.Names()
	}
	safePreset.Tools = removeTool(safePreset.Tools, "task")
	safePreset.Tools = removeTool(safePreset.Tools, "task_batch")
	// 工作项按 Run 隔离；子智能体使用独立 Run，不能把工作项写进父 Run 的清单。
	for _, name := range []string{"TaskCreate", "TaskList", "TaskGet", "TaskUpdate"} {
		safePreset.Tools = removeTool(safePreset.Tools, name)
	}
	if len(safePreset.Tools) == 0 {
		safePreset.Tools = []string{"file_read", "dir_list", "grep"}
	}

	// 5. 启动子 Run 并通知前端
	_, assistantMsg, done, err := s.engine.RunWithPreset(ctx, childConv.ID, brief, childConv.ModelID, &safePreset)
	if err != nil {
		return spawnResult{}, err
	}
	if wt != nil {
		// 回填失败不阻断执行
		_ = s.worktrees.AttachRun(ctx, wt.ID, assistantMsg.RunID, childConv.ID)
	}
	startPayload := subagentEvent{ChildRunID: assistantMsg.RunID, ChildConversationID: childConv.ID, Brief: in.Brief}
	if wt != nil {
		startPayload.Worktree = wt.Path
		startPayload.Branch = wt.Branch
		startPayload.WorktreeID = wt.ID
	}
	s.emit(rc, events.EventSubagentStart, startPayload)

	result := <-done

	// 6. 摘要回收
	summary := s.lastAssistantText(ctx, childConv.ID)
	if summary == "" {
		if result.Err != nil {
			summary = fmt.Sprintf("子任务失败: %v", result.Err)
		} else {
			summary = "子任务未产生输出"
		}
	}

	// 7. Worktree diff 摘要并入子任务结果（M6 T5：文件清单 + 增删行数回传主 Agent）
	if wt != nil {
		diff, derr := s.worktrees.Diff(ctx, wt.ID)
		if derr == nil && diff != "" {
			summary = summary + "\n\n【Worktree 变更摘要（" + wt.Branch + "）】\n" + diff +
				"\n合并用 worktree_merge，丢弃用 worktree_discard，ID: " + wt.ID
		}
	}

	summary = truncateForSummary(summary)
	endPayload := startPayload
	endPayload.Summary = summary
	s.emit(rc, events.EventSubagentEnd, endPayload)

	return spawnResult{summary: summary, worktreeID: worktreeIDOf(wt)}, nil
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

func (s *SubagentSpawner) lastAssistantText(ctx context.Context, conversationID string) string {
	history, err := s.msgRepo.ListByConversation(ctx, conversationID)
	if err != nil {
		return ""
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
			return sb.String()
		}
	}
	return ""
}

// removeTool 从白名单移除指定工具（防递归）。
func removeTool(whitelist []string, name string) []string {
	out := make([]string, 0, len(whitelist))
	for _, t := range whitelist {
		if t == name {
			continue
		}
		out = append(out, t)
	}
	return out
}

// containsString 判断切片是否包含指定字符串。
func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func truncateForSummary(s string) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= maxSubagentSummaryChars {
		return string(runes)
	}
	return string(runes[:maxSubagentSummaryChars]) + "…（摘要已截断）"
}
