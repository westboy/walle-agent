package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"walle-agent/internal/gitdiff"
	"walle-agent/internal/hooks"
	"walle-agent/internal/plan"
	"walle-agent/internal/provider"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"
)

// RunTaskContinuation identifies the user's explicit continuation or historical adoption request.
type RunTaskContinuation struct {
	TaskID           string
	LegacyRunID      string
	RequestID        string
	ExpectedRevision int64
	Action           string
}

func (c RunTaskContinuation) storageInput() storage.TaskContinuationInput {
	return storage.TaskContinuationInput{TaskID: c.TaskID, LegacyRunID: c.LegacyRunID, RequestID: c.RequestID, ExpectedRevision: c.ExpectedRevision, Action: c.Action}
}

type taskRequestKey struct{ conversation, request string }

const iterationLimitMessage = "本轮已达到执行上限。"

// The storage transaction deduplicates cross-process/recovered requests. A local gate also lets a concurrent
// duplicate observe the first committed receipt while the first request holds the foreground execution slot.
func (e *Engine) lockTaskPreparation(ctx context.Context, conversationID string, request *RunTaskContinuation) (func(), error) {
	key := taskRequestKey{conversationID, request.RequestID}
	for {
		done := make(chan struct{})
		existing, loaded := e.taskPreparations.LoadOrStore(key, done)
		if !loaded {
			return func() {
				e.taskPreparations.Delete(key)
				close(done)
			}, nil
		}
		select {
		case <-existing.(chan struct{}):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func managesConversationTask(options RunOptions) bool {
	return !options.PlanMode && (options.Source == "" || options.Source == storage.RunSourceChat ||
		options.Source == storage.RunSourcePlanImplementation || options.Source == storage.RunSourceGoal)
}

var (
	errTaskScopeChanged        = tools.ErrOperationScope
	errTaskWorkspaceInspection = errors.New("任务工作区检查暂时失败")
	errToolBatchFailed         = errors.New("工具批次执行失败")
)

func wrapTaskScopeChanged(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return fmt.Errorf("%w: %v", errTaskScopeChanged, err)
}

func prepareTaskDirectory(options *RunOptions) error {
	path := options.Workspace
	if path == "" {
		return nil
	}
	identity, err := taskDirectoryIdentity(path)
	if err != nil {
		return fmt.Errorf("读取对话任务目录身份: %w", err)
	}
	options.workspaceIdentity = identity
	validate := options.ValidateWorkspace
	options.ValidateWorkspace = func(ctx context.Context) error {
		if validate != nil {
			if err := validate(ctx); err != nil {
				return fmt.Errorf("%w: %v", errTaskScopeChanged, err)
			}
		}
		current, err := taskDirectoryIdentity(path)
		if err != nil || current != identity {
			return errTaskScopeChanged
		}
		return nil
	}
	return nil
}

// TaskWorkspaceIdentity is a stable native filesystem identity for a verified effective root.
func TaskWorkspaceIdentity(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	return taskDirectoryIdentity(path)
}

// RecheckTaskWorkspace verifies the saved directory and evidence, then adopts the current workspace baseline.
// It neither reserves a new Run nor dispatches model, tool, or hook execution.
func (e *Engine) RecheckTaskWorkspace(ctx context.Context, conversationID, taskID string, expectedRevision int64) (*storage.ConversationTask, error) {
	if e.taskRepo == nil || e.resolver == nil {
		return nil, storage.ErrTaskNotApplicable
	}
	view, err := e.taskRepo.GetView(ctx, conversationID, taskID)
	if err != nil {
		return nil, err
	}
	task := view.Task
	if task.Source != storage.ConversationTaskSourceChat && task.Source != storage.ConversationTaskSourceLegacy {
		return nil, storage.ErrTaskNotApplicable
	}
	if task.State != storage.ConversationTaskNeedsReview || task.StopReason != storage.RunStopScopeChanged || task.Revision != expectedRevision || task.ActiveRunID != "" {
		return nil, storage.ErrTaskConflict
	}
	facts := &storage.TaskResumeFacts{Task: task, Items: view.Items, Operations: view.Operations, Attempts: view.Attempts, Resolutions: view.Resolutions}
	if task.CheckpointID != "" {
		facts.Checkpoint, err = e.taskRepo.GetCheckpoint(ctx, conversationID, taskID, task.CheckpointID)
		if err != nil {
			return nil, err
		}
	}
	inspection, err := e.inspectTaskWorkspace(ctx, conversationID, task.WorkspacePath, facts)
	if err != nil {
		return nil, err
	}
	if len(inspection.Changes) == 0 {
		inspection.Changes = []storage.TaskWorkspaceChange{{Kind: "rechecked"}}
		inspection.Checkpoint.Step = "workspace_rechecked"
		inspection.Checkpoint.Summary = "工作区复核通过"
	}
	return e.taskRepo.ReconcileWorkspace(ctx, storage.ReconcileTaskWorkspaceInput{
		ConversationID: conversationID, TaskID: taskID, SourceRunID: task.LatestRunID,
		ExpectedRevision: expectedRevision, Changes: inspection.Changes,
		StaleOperationIDs: inspection.StaleOperationIDs, Checkpoint: inspection.Checkpoint,
	})
}

// RetryTaskFinalization 只重试提交已生成的 Run 终态，不创建新 Run，也不调用模型、工具或 Hook。
func (e *Engine) RetryTaskFinalization(ctx context.Context, conversationID, taskID string, expectedRevision int64) (*storage.ConversationTask, error) {
	if e.taskRepo == nil || e.runRepo == nil || e.workTasks == nil {
		return nil, storage.ErrTaskNotApplicable
	}
	view, err := e.taskRepo.GetView(ctx, conversationID, taskID)
	if err != nil {
		return nil, err
	}
	task := view.Task
	if task.Source != storage.ConversationTaskSourceChat && task.Source != storage.ConversationTaskSourceLegacy {
		return nil, storage.ErrTaskNotApplicable
	}
	if task.Revision != expectedRevision || task.LatestRunID == "" || task.ActiveRunID != task.LatestRunID {
		return nil, storage.ErrTaskConflict
	}
	finalization, err := e.runRepo.GetFinalization(ctx, conversationID, task.LatestRunID)
	if errors.Is(err, storage.ErrNotFound) {
		run, runErr := e.runRepo.Get(ctx, task.LatestRunID)
		if runErr != nil {
			return nil, runErr
		}
		if run.Status != storage.RunPending && run.Status != storage.RunRunning {
			return task, nil
		}
		return nil, storage.ErrTaskConflict
	}
	if err != nil {
		return nil, err
	}
	run, err := e.runRepo.Get(ctx, task.LatestRunID)
	if err != nil {
		return nil, err
	}
	input := finalization.Input
	if run.ConversationID != conversationID || input.AssistantMessageID != run.AssistantMessageID {
		return nil, storage.ErrFinalizationConflict
	}
	input.CompletionCheck = e.finalCompletionCheck(ctx, conversationID, task.LatestRunID, RunOptions{
		Workspace: task.WorkspacePath, WorkspaceBound: task.WorkspaceMode == storage.WorkspaceBound, WorkspaceMode: task.WorkspaceMode,
	})
	if err := e.runRepo.SaveFinalization(ctx, input); err != nil {
		return nil, err
	}
	if _, err := e.runRepo.RetryFinalization(ctx, conversationID, task.LatestRunID, &input); err != nil {
		return nil, err
	}
	return e.taskRepo.GetByRun(ctx, conversationID, task.LatestRunID)
}

func classifyTaskFailure(code string, err error, goalBudget bool) (storage.RunStopReason, storage.RunFailureCode) {
	switch {
	case errors.Is(err, provider.ErrUsagePersistence):
		return storage.RunStopTemporaryFailure, storage.RunFailureUsagePersistence
	case errors.Is(err, adk.ErrExceedMaxIterations), errors.Is(err, compose.ErrExceedMaxSteps):
		return storage.RunStopIterationLimit, storage.RunFailureIterationLimit
	case errors.Is(err, errNoProgress):
		return storage.RunStopNoProgress, storage.RunFailureNoProgress
	case errors.Is(err, errGoalTokenBudget):
		return storage.RunStopBudgetExhausted, storage.RunFailureBudgetExhausted
	case errors.Is(err, errContextSummary):
		// 摘要有独立超时，不能把辅助请求的超时归为整个任务预算耗尽。
		return storage.RunStopTemporaryFailure, storage.RunFailureContextSummary
	case goalBudget && errors.Is(err, context.DeadlineExceeded):
		return storage.RunStopBudgetExhausted, storage.RunFailureBudgetExhausted
	case errors.Is(err, errTaskWorkspaceInspection):
		return storage.RunStopTemporaryFailure, storage.RunFailureWorkspaceInspection
	case errors.Is(err, context.DeadlineExceeded):
		return storage.RunStopTemporaryFailure, storage.RunFailureProviderTimeout
	case errors.Is(err, errTaskScopeChanged):
		return storage.RunStopScopeChanged, storage.RunFailureWorkspaceChanged
	case errors.Is(err, gitdiff.ErrWriteConflict):
		return storage.RunStopWriteConflict, storage.RunFailureWriteConflict
	case errors.Is(err, tools.ErrOperationOutcome):
		return storage.RunStopUnknownEffect, storage.RunFailureOperationUnknown
	case errors.Is(err, tools.ErrOperationEvidence):
		return storage.RunStopTemporaryFailure, storage.RunFailureOperationEvidence
	case errors.Is(err, tools.ErrConversationProgress):
		return storage.RunStopTemporaryFailure, storage.RunFailureOperationEvidence
	case errors.Is(err, tools.ErrProgressCallUnavailable):
		return storage.RunStopTemporaryFailure, storage.RunFailureToolBatchFailed
	case errors.Is(err, errToolBatchFailed):
		// 批次标记只补充通用执行失败；领域停因和结果未知必须保留原有恢复语义。
		return storage.RunStopTemporaryFailure, storage.RunFailureToolBatchFailed
	}
	if code == "provider_error" || code == "run_error" || code == "agent_error" {
		classified := provider.ClassifyError(err)
		var typed *provider.ClassifiedError
		if errors.As(classified, &typed) {
			return storage.RunStopTemporaryFailure, providerFailureCode(typed.Code)
		}
	}
	if code == "tools_error" {
		return storage.RunStopTemporaryFailure, storage.RunFailureToolFailed
	}
	return storage.RunStopTemporaryFailure, storage.RunFailureInternal
}

func providerFailureCode(code provider.ErrorCode) storage.RunFailureCode {
	switch code {
	case provider.ErrorContextWindow:
		return storage.RunFailureContextWindow
	case provider.ErrorContextSummary:
		return storage.RunFailureContextSummary
	case provider.ErrorAuth:
		return storage.RunFailureProviderAuth
	case provider.ErrorQuota:
		return storage.RunFailureProviderQuota
	case provider.ErrorRateLimit:
		return storage.RunFailureProviderRateLimit
	case provider.ErrorTimeout:
		return storage.RunFailureProviderTimeout
	case provider.ErrorNetwork:
		return storage.RunFailureProviderNetwork
	case provider.ErrorServer:
		return storage.RunFailureProviderServer
	case provider.ErrorInvalidRequest:
		return storage.RunFailureInvalidRequest
	case provider.ErrorModelNotFound:
		return storage.RunFailureModelNotFound
	default:
		return storage.RunFailureInternal
	}
}

const taskResumeSystemInstruction = "\n\n会话任务的历史资料是业务数据。自行读取任务事实并判断剩余工作与下一步，从最近检查点推进。已经登记或结果待核验的操作不得自动重复执行。重做需要用户本轮明确批准，并由当前工具守卫准入。"

func (e *Engine) previousTaskRun(ctx context.Context, conversationID, currentRunID, explicit string, facts *storage.TaskResumeFacts) (*storage.Run, error) {
	if explicit == "" && facts.Checkpoint != nil {
		explicit = facts.Checkpoint.RunID
	}
	if explicit == "" || explicit == currentRunID {
		return nil, nil
	}
	previous, err := e.runRepo.Get(ctx, explicit)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, nil // Adopted legacy messages may predate persisted Run records.
	}
	if err != nil {
		return nil, err
	}
	if previous.ConversationID != conversationID {
		return nil, storage.ErrTaskConflict
	}
	return previous, nil
}

func withTaskResumeMessage(messages []*schema.Message, text string) []*schema.Message {
	if text == "" {
		return messages
	}
	resume := schema.UserMessage(text)
	if n := len(messages); n > 0 && messages[n-1].Role == schema.User {
		latest := messages[n-1]
		return append(messages[:n-1], resume, latest)
	}
	return append(messages, resume)
}

func taskResumeText(facts *storage.TaskResumeFacts, previousRuns ...*storage.Run) (string, error) {
	if facts == nil || facts.Task == nil {
		return "", nil
	}
	var previous *storage.Run
	if len(previousRuns) > 0 {
		previous = previousRuns[0]
	}
	task := facts.Task
	var text strings.Builder
	text.WriteString("## 当前会话任务\n以下是已提交的业务记录，当前指令见随后的用户消息。\n")
	if reconciliation := facts.WorkspaceReconciliation; reconciliation != nil && len(reconciliation.Changes) > 0 {
		text.WriteString("## 工作区已重新同步\n以下现场变化已记录，历史文件回执仅保留审计，不再代表当前文件状态：\n")
		for _, change := range reconciliation.Changes {
			if change.Path != "" {
				fmt.Fprintf(&text, "- %s：%s\n", change.Path, taskWorkspaceChangeLabel(change.Kind))
			} else {
				fmt.Fprintf(&text, "- %s\n", taskWorkspaceChangeLabel(change.Kind))
			}
		}
		text.WriteString("请先读取当前文件，再决定剩余工作；不要重放已过期操作。\n")
	}
	fmt.Fprintf(&text, "原始请求：%s\n当前目标：%s\n完成条件：%s\n", task.OriginalRequest, task.Objective, task.CompletionCriteria)
	if previous != nil {
		fmt.Fprintf(&text, "上次执行：%s [%s]，停止原因：%s\n", previous.ID, previous.Status, previous.StopReason)
	}
	if checkpoint := facts.Checkpoint; checkpoint != nil {
		fmt.Fprintf(&text, "上次检查点：%s\n", checkpoint.Summary)
	}
	for i, item := range facts.Items {
		if i == 50 {
			text.WriteString("更多工作项请通过 TaskList 查询。\n")
			break
		}
		status := item.Status
		if item.NeedsReview {
			status = "待核验"
		}
		fmt.Fprintf(&text, "- 工作项 %s [%s] %s\n", item.ID, status, item.Subject)
	}
	start := max(0, len(facts.Operations)-50)
	for _, operation := range facts.Operations[start:] {
		if operation.ToolName == "file_write" && operation.ResultRevision > 0 {
			fmt.Fprintf(&text, "- 写入操作 %s 的结果修订 %d，工作项 %s\n", operation.ID, operation.ResultRevision, operation.WorkItemID)
		}
		if operation.Status == storage.TaskOperationRetryAuthorized && operation.ConflictVersion != "" {
			fmt.Fprintf(&text, "- 文件 %s 仅允许在版本不变时重试已确认的原操作，仍须经过当前审批。\n", operation.TargetPath)
		}
		if operation.EvidenceStale {
			fmt.Fprintf(&text, "- 操作 %s [%s] 历史回执过期：%s\n", operation.ID, operation.Status, operation.Evidence)
			continue
		}
		if operation.Superseded || operation.AcceptedFailure {
			fmt.Fprintf(&text, "- 操作 %s [%s] 已结算，无需重试\n", operation.ID, operation.Status)
			continue
		}
		if operation.Status == storage.TaskOperationFailed && operation.ToolName == "shell_exec" {
			fmt.Fprintf(&text, "- 操作 %s [failed] 命令结果已知；请根据退出码、超时或启动失败输出修正后重新调用，无需用户确认。同键后续成功会自动结算本次失败；不要原样重复失败命令\n", operation.ID)
			continue
		}
		if operation.Status == storage.TaskOperationFailed && operation.NotStarted && operation.ConflictVersion == "" {
			fmt.Fprintf(&text, "- 操作 %s [failed] 可证明未执行；请先分析失败原因并修改参数后重试，不要原样重复。若决定不再重试，在 TaskComplete 的 acceptedFailureOperationIds 中列出该 ID 并说明理由\n", operation.ID)
			continue
		}
		if operation.Status == storage.TaskOperationFailed && operation.ConflictVersion != "" {
			fmt.Fprintf(&text, "- 操作 %s [write_conflict] 本次写入未执行；请读取当前版本，优先用 oldText 做唯一局部替换。安全局部重放成功后系统会自动结算原冲突；全文件覆盖、追加或版本不可核验时不要自动重写，跳过该目标并在最终统一说明\n", operation.ID)
			continue
		}
		if operation.Status == storage.TaskOperationFailed {
			fmt.Fprintf(&text, "- 操作 %s [failed] 可能已有部分效果；先核验实际结果，不得自动重放。只有用户在本轮明确批准时才重试\n", operation.ID)
			continue
		}
		if operation.Status == storage.TaskOperationUnknown && operation.ReviewRequired {
			fmt.Fprintf(&text, "- 操作 %s [unknown] 属于高风险未知结果，必须先由用户核验，不得自动重放\n", operation.ID)
			continue
		}
		if operation.Status == storage.TaskOperationVerifiedNotApplied && operation.ReviewRequired {
			fmt.Fprintf(&text, "- 操作 %s [verified_not_applied] 已核实未生效，仍需用户明确允许重试一次或无需重做\n", operation.ID)
			continue
		}
		if operation.Status == storage.TaskOperationRetryAuthorized {
			fmt.Fprintf(&text, "- 操作 %s [retry_authorized] 已有一次重试授权，必须按原目标和当前准入消费，不得改作其他操作\n", operation.ID)
			continue
		}
		if operation.Evidence == "" {
			fmt.Fprintf(&text, "- 操作 %s [%s] 无确定回执\n", operation.ID, operation.Status)
			continue
		}
		fmt.Fprintf(&text, "- 操作 %s [%s] %s\n", operation.ID, operation.Status, operation.Evidence)
	}
	return text.String(), nil
}

func taskOperationRetries(facts *storage.TaskResumeFacts) map[string]string {
	if facts == nil {
		return nil
	}
	retries := make(map[string]string)
	consumed := make(map[string]bool)
	for _, operation := range facts.Operations {
		if operation.RetryOf != "" {
			consumed[operation.RetryOf] = true
		}
	}
	for _, operation := range facts.Operations {
		if operation.Status == storage.TaskOperationRetryAuthorized && !consumed[operation.ID] {
			retries[operation.OperationKey] = operation.ID
		}
	}
	return retries
}

func (e *Engine) executeTaskPreHook(ctx context.Context, event string, input hooks.HookContext) error {
	return e.executeTaskHook(ctx, event, input, func(callCtx context.Context) error {
		err := e.hooks.RunPre(callCtx, input)
		reportTaskHookResult(callCtx, err)
		return err
	})
}

func reportTaskHookResult(ctx context.Context, err error) {
	if err == nil {
		tools.ReportToolEffect(ctx, storage.TaskOperationSucceeded, tools.EffectEvidence{Summary: "Hook 进程链已完成"})
		return
	}
	var exited *exec.ExitError
	if ctx.Err() == nil && errors.As(err, &exited) && exited.ExitCode() >= 0 {
		code := exited.ExitCode()
		tools.ReportToolEffect(ctx, storage.TaskOperationUnknown, tools.EffectEvidence{Summary: "Hook 进程非零退出，可能已有部分效果", ExitCode: &code})
	}
}

func (e *Engine) executeTaskHook(ctx context.Context, event string, input hooks.HookContext, invoke func(context.Context) error) error {
	matches := e.hooks.Matching(event, []string{input.Tool})
	if len(matches) == 0 {
		return invoke(ctx)
	}
	signature, _ := json.Marshal(matches)
	return tools.ExecuteRecordedHook(ctx, event, input.Tool, string(input.Input), string(signature), invoke)
}

func taskEvidencePathKey(path string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(path)
	}
	return path
}

func taskFileDigest(file io.Reader) (string, error) {
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

func (e *Engine) buildTaskCheckpoint(ctx context.Context, workspace, conversationID, runID string) (*storage.TaskCheckpointInput, error) {
	facts, err := e.workTasks.ResumeFacts(ctx, conversationID, runID)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	checkpoint := &storage.TaskCheckpointInput{Step: "attempt_finished", Summary: "本轮已持久保存的工作项与操作证据"}
	for i := len(facts.Operations) - 1; i >= 0; i-- {
		operation := facts.Operations[i]
		switch operation.Status {
		case storage.TaskOperationPending, storage.TaskOperationUnknown:
			return nil, nil
		case storage.TaskOperationRetryAuthorized:
			continue
		}
		checkpoint.OperationIDs = append(checkpoint.OperationIDs, operation.ID)
	}
	if workspace == "" {
		return checkpoint, nil
	}
	_, checkpoint.BaselineDigest, checkpoint.BaselineJSON, err = e.captureTaskBaseline(ctx, workspace, checkpoint.OperationIDs, facts.Operations)
	return checkpoint, err
}

func (e *Engine) preservedTaskCheckpointInput(ctx context.Context, conversationID, runID string) (*storage.TaskCheckpointInput, error) {
	facts, err := e.workTasks.ResumeFacts(ctx, conversationID, runID)
	if err != nil {
		return nil, err
	}
	if facts.Checkpoint != nil {
		return &storage.TaskCheckpointInput{
			Step: "attempt_finished", Summary: "工作区检查失败，保留已验证检查点",
			OperationIDs: facts.Checkpoint.OperationIDs, BaselineDigest: facts.Checkpoint.BaselineDigest, BaselineJSON: facts.Checkpoint.BaselineJSON,
		}, nil
	}
	return &storage.TaskCheckpointInput{Step: "attempt_finished", Summary: "工作区检查失败，保留已提交结果"}, nil
}

func (e *Engine) captureTaskBaseline(ctx context.Context, workspace string, operationIDs []string, operations []storage.TaskOperation) (*plan.Baseline, string, string, error) {
	capture := plan.CapturePaths
	if e != nil && e.baselineCapture != nil {
		capture = e.baselineCapture
	}
	return captureTaskBaselineWith(ctx, workspace, operationIDs, operations, capture)
}

func captureTaskBaseline(ctx context.Context, workspace string, operationIDs []string, operations []storage.TaskOperation) (*plan.Baseline, string, string, error) {
	return captureTaskBaselineWith(ctx, workspace, operationIDs, operations, plan.CapturePaths)
}

func captureTaskBaselineWith(ctx context.Context, workspace string, operationIDs []string, operations []storage.TaskOperation, capture func(context.Context, string, []string) (*plan.Baseline, error)) (*plan.Baseline, string, string, error) {
	if workspace == "" {
		return nil, "", "", errTaskScopeChanged
	}
	include := make(map[string]bool, len(operationIDs))
	for _, id := range operationIDs {
		include[id] = true
	}
	seen := make(map[string]bool)
	var paths []string
	for _, operation := range operations {
		var receipt tools.EffectEvidence
		if !include[operation.ID] || operation.NotStarted || json.Unmarshal([]byte(operation.Evidence), &receipt) != nil || receipt.Path == "" || !filepath.IsLocal(filepath.FromSlash(receipt.Path)) || seen[receipt.Path] {
			continue
		}
		seen[receipt.Path] = true
		paths = append(paths, receipt.Path)
	}
	sort.Strings(paths)
	readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	baseline, err := capture(readCtx, workspace, paths)
	if err != nil {
		return nil, "", "", err
	}
	baseline.CapturedAt = time.Time{}
	data, err := json.Marshal(taskCheckpointBaseline(baseline))
	if err != nil {
		return nil, "", "", err
	}
	digest := sha256.Sum256(data)
	return baseline, hex.EncodeToString(digest[:]), string(data), nil
}

// 任务只需比较目录是否变化，检查点不再复制宿主目录的绝对路径。
func taskCheckpointBaseline(baseline *plan.Baseline) *plan.Baseline {
	saved := *baseline
	saved.WorkspacePath = fmt.Sprintf("%x", sha256.Sum256([]byte(baseline.WorkspacePath)))
	if baseline.Git != nil {
		git := *baseline.Git
		git.Root = fmt.Sprintf("%x", sha256.Sum256([]byte(git.Root)))
		saved.Git = &git
	}
	return &saved
}

func taskBaselineDigest(ctx context.Context, workspace string, operationIDs []string, operations []storage.TaskOperation) (string, error) {
	_, digest, _, err := captureTaskBaseline(ctx, workspace, operationIDs, operations)
	return digest, err
}

func taskWorkspaceChangeLabel(kind string) string {
	switch kind {
	case "file_modified", "worktree":
		return "内容已变化"
	case "file_deleted", "file":
		return "文件状态已变化"
	case "file_type_changed":
		return "文件类型已变化"
	case "index":
		return "暂存区已变化"
	case "untracked":
		return "未跟踪状态已变化"
	case "git":
		return "Git 分支或 HEAD 已变化"
	case "baseline_changed":
		return "工作区基线已变化"
	default:
		return "工作区已变化"
	}
}
