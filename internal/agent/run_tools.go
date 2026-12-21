package agent

import (
	"context"
	"encoding/json"
	"fmt"

	"walle-agent/internal/hooks"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/compose"
	"go.uber.org/zap"
)

const (
	unknownToolNotice           = "该工具不在本轮可用列表中，未执行。请仅使用本轮提供的工具，不要重复已完成的操作。"
	capabilityUnavailableNotice = "该工具已注册但本轮未启用，未执行。请仅使用本轮提供的工具；如需使用，请用户调整工作模式或工具权限后继续。"
	workspaceUnboundNotice      = "当前会话未绑定工作区，本地文件与 Shell 工具不可用，未执行。请使用当前可用工具，或请用户绑定工作区后再继续。"
)

func unavailableToolNotice(reason storage.RunStopReason) string {
	if reason == storage.RunStopWorkspaceUnbound {
		return workspaceUnboundNotice
	}
	return capabilityUnavailableNotice
}

// 由 Eino 将固定的未执行回执关联到原调用。这里只对注册元数据做安全分类，不执行或替代调用。
func (r runLog) unknownToolHandler(progress *conversationProgress) func(context.Context, string, string) (string, error) {
	return func(ctx context.Context, name, _ string) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		stop := r.availability.record(name)
		notice := unknownToolNotice
		reason := "unknown_tool"
		if stop != "" {
			notice = unavailableToolNotice(stop)
			reason = string(stop)
		}
		if entry := r.detail.Check(zap.WarnLevel, "tool.unknown"); entry != nil {
			fields := []zap.Field{zap.String("reason", reason), zap.String("action", "return_to_model")}
			if progress != nil {
				index, size := progress.callPosition(compose.GetToolCallID(ctx))
				if size > 0 {
					fields = append(fields, zap.Int("batch_size", size))
				}
				if index > 0 {
					fields = append(fields, zap.Int("tool_index", index))
				}
			}
			entry.Write(fields...)
		}
		return notice, nil
	}
}

type runTools struct {
	selectedTools []tool.BaseTool
	allowedTools  map[string]*tools.GuardedTool
	toolCeilings  map[string]tools.ToolCeiling
	context       *tools.RunContext
}

func (e *Engine) buildRunTools(conversationID, assistantMessageID, runID string, preset *Preset, options RunOptions) (*runTools, error) {
	var preHook tools.PreToolHook = func(ctx context.Context, name string, input json.RawMessage) error {
		return e.executeTaskPreHook(ctx, hooks.EventPreToolUse, hooks.HookContext{
			Event: hooks.EventPreToolUse, Tool: name, Input: input,
			Workspace: options.Workspace, ConversationID: conversationID, RunID: runID,
		})
	}
	var postHook tools.PostToolHook = func(ctx context.Context, name string, input json.RawMessage, output string, execErr error) error {
		hook := hooks.HookContext{
			Event: hooks.EventPostToolUse, Tool: name, Input: input, Output: output,
			Workspace: options.Workspace, ConversationID: conversationID, RunID: runID,
		}
		hookErr := e.executeTaskHook(ctx, hooks.EventPostToolUse, hook, func(callCtx context.Context) error {
			reportTaskHookResult(callCtx, e.hooks.RunPostResult(callCtx, hook))
			return nil
		})
		if hookErr == nil || tools.IsFatalToolError(hookErr) {
			return hookErr
		}
		return tools.NewToolResultNotice("PostToolUse Hook 执行失败，工具业务结果已保留；请查看执行诊断。")
	}
	if options.fullAccess != nil {
		preHook, postHook = nil, nil
	}
	guarded, err := e.toolReg.WrapWhitelist(preset.Tools, preHook, postHook)
	if err != nil {
		return nil, err
	}
	allowedTools := make(map[string]*tools.GuardedTool, len(guarded))
	selectedTools := guarded[:0]
	toolCeilings := make(map[string]tools.ToolCeiling, len(guarded))
	for _, base := range guarded {
		guard := base.(*tools.GuardedTool)
		if options.Source == storage.RunSourceGoal && options.tokenBudget != nil && (guard.Name == "task" || guard.Name == "task_batch") {
			continue
		}
		allowedTools[guard.Name] = guard
		selectedTools = append(selectedTools, guard)
		toolCeilings[guard.Name] = tools.ToolCeiling{Identity: guard.Identity, Version: guard.Version, Revision: guard.Revision, Risk: guard.Risk, PostExecutionReview: guard.PostExecutionReview}
	}
	invokeTool := func(ctx context.Context, name, args string) (string, error) {
		guard := allowedTools[name]
		if guard == nil {
			return "", fmt.Errorf("当前运行模式未启用工具 %q", name)
		}
		return guard.InvokableRun(tools.WithoutToolCallProgress(ctx), args)
	}
	run := &runTools{
		selectedTools: selectedTools,
		allowedTools:  allowedTools,
		toolCeilings:  toolCeilings,
		context: &tools.RunContext{
			ConversationID:       conversationID,
			Source:               options.Source,
			ProjectID:            options.ProjectID,
			RunID:                runID,
			MessageID:            assistantMessageID,
			Workspace:            options.Workspace,
			WorkspaceMode:        options.WorkspaceMode,
			WorkspaceBound:       options.WorkspaceBound,
			ToolCeilings:         toolCeilings,
			ValidateWorkspace:    options.ValidateWorkspace,
			InvokeTool:           invokeTool,
			PermissionMode:       preset.PermissionMode,
			Approval:             e.approval,
			RequireFreshApproval: options.TaskContinuation != nil || options.Source == storage.RunSourcePlanImplementation || options.Source == storage.RunSourceGoal,
		},
	}
	if (options.Source == "" || options.Source == storage.RunSourceChat) && options.fullAccess == nil && e.resolver != nil {
		run.context.AdditionalRoots = e.resolver
	}
	return run, nil
}

func (e *Engine) configureRunContext(ctx context.Context, run *runTools, conversationID, runID string, options RunOptions, taskFacts *storage.TaskResumeFacts, progress *conversationProgress) {
	// 只把确认过的验证项交给对应实施 Run。子 Run 不继承父 Run 的证据身份。
	if options.Source == storage.RunSourcePlanImplementation && !options.PlanMode && options.PlanID != "" && options.PlanVersion > 0 && len(options.ValidationCommands) > 0 {
		run.context.Verification = &tools.RunVerification{
			PlanID: options.PlanID, Version: options.PlanVersion, Commands: options.ValidationCommands, FinishContext: ctx,
		}
	}
	if e.workTasks != nil && managesConversationTask(options) {
		run.context.OperationJournal = e.workTasks
		e.configureCompletionChecks(run.context, options)
		run.context.OperationFinishContext = ctx
		run.context.AuthorizedOperationRetries = taskOperationRetries(taskFacts)
		run.context.ApprovalWaiting = tools.NewApprovalWaitState(ctx, func(waitCtx context.Context, waiting bool) error {
			return e.workTasks.SetApprovalWaiting(waitCtx, conversationID, runID, waiting)
		})
		run.context.CheckOperationCircuit = func(callCtx context.Context, operationKey string) (string, bool) {
			return e.checkOperationCircuit(callCtx, conversationID, runID, operationKey)
		}
	}
	if options.fullAccess != nil {
		run.context.FullAccess = options.fullAccess.grant
		run.context.ValidateFullAccessSession = options.ValidateWorkspace
		run.context.MarkFullAccessUnverified = func(callCtx context.Context) error {
			return e.runRepo.MarkFullAccessUnverified(callCtx, runID)
		}
	}
	if progress != nil {
		run.context.Progress = progress
	}
}
