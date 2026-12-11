package agent

import (
	"bytes"
	"encoding/json"
	"errors"
)

var (
	ErrGoalModelChanged      = errors.New("model or preset changed")
	ErrGoalWorkspaceChanged  = errors.New("workspace changed")
	ErrGoalPermissionChanged = errors.New("permission or tools changed")
)

// GoalExecutionSnapshot 是 Goal 恢复时必须复核的固定执行快照。
type GoalExecutionSnapshot struct {
	ModelRef       string          `json:"modelRef"`
	EndpointID     string          `json:"endpointId"`
	PresetID       string          `json:"presetId"`
	PermissionMode string          `json:"permissionMode"`
	WorkspacePath  string          `json:"workspacePath"`
	WorkspaceMode  string          `json:"workspaceMode"`
	ToolsJSON      json.RawMessage `json:"toolsJson"`
}

// ValidateResume 比较当前执行快照与 Goal 创建时保存的快照。
func (s GoalExecutionSnapshot) ValidateResume(executionJSON string) error {
	var previous GoalExecutionSnapshot
	if err := json.Unmarshal([]byte(executionJSON), &previous); err != nil {
		return err
	}
	if previous.ModelRef != s.ModelRef || previous.EndpointID != s.EndpointID || previous.PresetID != s.PresetID {
		return ErrGoalModelChanged
	}
	if previous.WorkspacePath != s.WorkspacePath || previous.WorkspaceMode != s.WorkspaceMode {
		return ErrGoalWorkspaceChanged
	}
	if previous.PermissionMode != s.PermissionMode || !bytes.Equal(previous.ToolsJSON, s.ToolsJSON) {
		return ErrGoalPermissionChanged
	}
	return nil
}
