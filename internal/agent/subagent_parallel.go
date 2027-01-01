package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
)

// task_batch 并行参数（M6 T4/D1）：不改动串行 task 与 ToolsNode 配置，
// 并行派发由本工具在 internal/agent 内并发执行，全部完成后按输入序聚合返回。
const (
	defaultBatchParallel = 3 // 架构文档 §4.5 默认并发上限
	maxBatchParallel     = 5 // 硬上限
	maxBatchTasks        = 5 // 单批子任务数上限
)

// batchTask 批量子任务项。Worktree 请求 Git Worktree 隔离（M6 T5）。
type batchTask struct {
	Brief    string `json:"brief" jsonschema_description:"子任务简报：相互独立的具体任务，一句话到一段话"`
	PresetID string `json:"presetId,omitempty" jsonschema_description:"子任务预设（默认 minimal；不允许含 task/task_batch，防递归）"`
	Worktree bool   `json:"worktree,omitempty" jsonschema_description:"是否启用 Git Worktree 文件隔离（仅 git 工作区生效）"`
}

// batchInput task_batch 工具入参。
type batchInput struct {
	Tasks       []batchTask `json:"tasks" jsonschema_description:"批量子任务（1-5 个相互独立的子问题；有依赖关系的任务请自行拆分为多轮）"`
	MaxParallel int         `json:"maxParallel,omitempty" jsonschema_description:"并行上限，默认 3，最大 5"`
}

// BatchTool 创建 task_batch 工具（中风险：balanced 模式下首次审批）。
// 并行语义约束：一次派发的子任务必须相互独立；有依赖关系的子任务由模型自行拆分轮次。
func (s *SubagentSpawner) BatchTool() (tool.InvokableTool, error) {
	return utils.InferTool("task_batch",
		"把多个相互独立的子任务并行派发给子智能体，全部完成后按输入顺序返回聚合摘要。单个失败不影响其余；需要文件隔离时对子任务设置 worktree。",
		func(ctx context.Context, in batchInput) (string, error) {
			return s.runBatch(ctx, in)
		})
}

// clampParallel 收敛并行上限：缺省 3，硬顶 5，不超过任务数。
func clampParallel(maxParallel, taskCount int) int {
	if maxParallel <= 0 {
		maxParallel = defaultBatchParallel
	}
	if maxParallel > maxBatchParallel {
		maxParallel = maxBatchParallel
	}
	if maxParallel > taskCount {
		maxParallel = taskCount
	}
	return maxParallel
}

// validateBatchInput 只校验尚未派发子任务前的模型输入，不把业务参数错误升级为整轮执行失败。
func validateBatchInput(in batchInput) error {
	if len(in.Tasks) == 0 {
		return fmt.Errorf("批量子任务不能为空")
	}
	if len(in.Tasks) > maxBatchTasks {
		return fmt.Errorf("批量子任务最多 %d 个，收到 %d 个", maxBatchTasks, len(in.Tasks))
	}
	for i := range in.Tasks {
		if strings.TrimSpace(in.Tasks[i].Brief) == "" {
			return fmt.Errorf("子任务 %d 简报不能为空", i+1)
		}
	}
	return nil
}

// runBatch 并发执行一批子任务并按输入序聚合（M6 T4）。
func (s *SubagentSpawner) runBatch(ctx context.Context, in batchInput) (string, error) {
	if err := validateBatchInput(in); err != nil {
		tools.ReportToolNotStarted(ctx, tools.EffectEvidence{Summary: "批量子任务参数校验失败，未启动子任务", Reason: "invalid_arguments"})
		return "", fmt.Errorf("%w: %v", tools.ErrToolInput, err)
	}
	if _, ok := tools.RunContextFrom(ctx); !ok {
		tools.ReportToolNotStarted(ctx, tools.EffectEvidence{Summary: "缺少运行上下文，未启动子任务", Reason: "missing_run_context"})
		return "", fmt.Errorf("%w: task_batch 工具调用缺少 run context", tools.ErrToolInput)
	}

	parallel := clampParallel(in.MaxParallel, len(in.Tasks))

	// 信号量并发：子任务独立会话、独立 run，互不占用会话互斥位（M6 T4）
	sem := make(chan struct{}, parallel)
	results := make([]spawnResult, len(in.Tasks))
	errs := make([]error, len(in.Tasks))
	// 并发子任务剥离父工具回执/展示槽，避免预检查失败时多个 goroutine 并发写同一 effectReceipt。
	// 展示锚点必须在剥离前按值复制：它只是不可变字符串，保留它不会重新引入回执竞争。
	identity, hasIdentity := tools.ProgressCallIdentityFromContext(ctx)
	var progressIdentity *tools.ProgressCallIdentity
	if hasIdentity {
		progressIdentity = &identity
	}
	childScopeCtx := tools.DetachToolInvocationScope(ctx)
	var wg sync.WaitGroup
	for i := range in.Tasks {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			batchIndex := i
			res, err := s.spawnOne(childScopeCtx, taskInput{Brief: in.Tasks[i].Brief, PresetID: in.Tasks[i].PresetID}, spawnOptions{
				worktree: in.Tasks[i].Worktree, progressIdentity: progressIdentity, batchIndex: &batchIndex,
			})
			if err != nil {
				errs[i] = err
				return
			}
			results[i] = res
		}(i)
	}
	wg.Wait()

	// 聚合：按输入序拼接（[i] brief 前 20 字: 摘要），整体走摘要截断上限
	var sb strings.Builder
	registrationUnknown := false
	// 将检索入口放在长摘要之前，避免截断后无法重新审阅后续子任务的成果。
	for i, result := range results {
		if result.worktreeID != "" {
			fmt.Fprintf(&sb, "[%d] 可用 worktree_review 审阅 %s\n", i+1, result.worktreeID)
		}
	}
	for i := range in.Tasks {
		head := in.Tasks[i].Brief
		if runes := []rune(strings.TrimSpace(head)); len(runes) > 20 {
			head = string(runes[:20])
		}
		if errs[i] != nil {
			var unknown *worktreeRegistrationUnknown
			if errors.As(errs[i], &unknown) {
				registrationUnknown = true
				fmt.Fprintf(&sb, "[%d] %s: 启动结果待核对（%s）\n", i+1, head, unknown)
				continue
			}
			fmt.Fprintf(&sb, "[%d] %s: 未启动（%s）\n", i+1, head, storage.DiagnosticErrorText(errs[i]))
			continue
		}
		if results[i].err != nil {
			// 子 Run 失败只作为该子项摘要事实返回父模型，不透传原始内部错误链。
			fmt.Fprintf(&sb, "[%d] %s: 未完成\n%s\n", i+1, head, results[i].summary)
			continue
		}
		fmt.Fprintf(&sb, "[%d] %s: %s\n", i+1, head, results[i].summary)
	}
	status := storage.TaskOperationSucceeded
	evidence := tools.EffectEvidence{Summary: "并行子任务批次已结束并返回聚合摘要"}
	if registrationUnknown {
		status = storage.TaskOperationUnknown
		evidence.Summary = "并行子任务批次已结束，部分 worktree 登记结果待核对"
		evidence.Reason = "worktree_registration_unknown"
	}
	tools.ReportToolEffect(ctx, status, evidence)
	return truncateForSummary(sb.String()), nil
}
