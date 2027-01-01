package agent

import (
	"context"
	"os"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

// InspectChatRunAdmission 在取消目标 Run 前复核普通聊天的模型、预设、审批档位和工作区，不创建执行记录。
func (e *Engine) InspectChatRunAdmission(ctx context.Context, conversationID, modelRef, presetID, reasoningEffort string, approvalMode tools.PermissionMode, continuation *RunTaskContinuation) error {
	conv, err := e.convRepo.Get(ctx, conversationID)
	if err != nil {
		return err
	}
	if modelRef == "" {
		modelRef = conv.ModelID
	}
	providerID, modelID, err := ParseModelRef(modelRef)
	if err != nil {
		return err
	}
	if e.registry != nil {
		if _, err := e.registry.ResolveReasoningEffort(providerID, modelID, reasoningEffort); err != nil {
			return err
		}
	}
	if _, err := e.ResolvePreset(ctx, presetID, conv.PresetID); err != nil {
		return err
	}
	if approvalMode != "" {
		if err := tools.ValidateApprovalMode(approvalMode); err != nil {
			return err
		}
	}

	var workspacePath string
	if continuation != nil && e.taskRepo != nil {
		if task, taskErr := e.savedTaskWorkspace(ctx, conversationID, continuation); taskErr == nil {
			if task.WorkspaceMode == storage.WorkspaceBound && task.WorkspacePath != "" {
				workspacePath = task.WorkspacePath
			}
		}
	}
	if workspacePath == "" {
		if e.resolver != nil {
			effective, resolveErr := e.resolver.Resolve(ctx, conversationID)
			if resolveErr != nil {
				return resolveErr
			}
			if effective.Mode == string(storage.WorkspaceBound) {
				workspacePath = effective.Path
			}
		} else {
			workspacePath = e.workspace
		}
	}
	if workspacePath != "" {
		if _, err := os.Stat(workspacePath); err != nil {
			return err
		}
	}
	return nil
}
