package plan

import (
	"fmt"
	"sort"
	"strings"

	"walle-agent/internal/tools"
)

// ConfigSnapshot 是计划版本确认所需的非秘密实施配置。
type ConfigSnapshot struct {
	ModelRef       string         `json:"modelRef"`
	ProviderID     string         `json:"providerId"`
	ModelID        string         `json:"modelId"`
	EndpointID     string         `json:"endpointId"`
	PresetID       string         `json:"presetId"`
	PermissionMode string         `json:"permissionMode"`
	ApprovalMode   string         `json:"approvalMode,omitempty"` // 仅记录显式覆盖，缺省沿用执行预设。
	WorkspacePath  string         `json:"workspacePath"`
	WorkspaceMode  string         `json:"workspaceMode"`
	Tools          []ToolSnapshot `json:"tools"`
	PinModel       bool           `json:"pinModel"`
}

// ToolSnapshot 只保存工具的非秘密身份与权限信息。
type ToolSnapshot struct {
	Name     string `json:"name"`
	Identity string `json:"identity"`
	Version  string `json:"version"`
	Risk     string `json:"risk"`
}

// Validate 校验配置快照完整且不含秘密字段。
func (c *ConfigSnapshot) Validate() error {
	if c == nil {
		return fmt.Errorf("config snapshot is required")
	}
	if strings.TrimSpace(c.ModelRef) == "" || strings.TrimSpace(c.ProviderID) == "" || strings.TrimSpace(c.ModelID) == "" {
		return fmt.Errorf("model reference, provider and model are required")
	}
	if strings.TrimSpace(c.EndpointID) == "" {
		return fmt.Errorf("resolved endpoint ID is required")
	}
	if strings.TrimSpace(c.PresetID) == "" {
		return fmt.Errorf("preset ID is required")
	}
	if c.PermissionMode == "" {
		return fmt.Errorf("effective permission mode is required")
	}
	if err := tools.ValidateApprovalMode(tools.PermissionMode(c.PermissionMode)); err != nil {
		return err
	}
	if err := tools.ValidateApprovalMode(tools.PermissionMode(c.ApprovalMode)); err != nil {
		return err
	}
	if c.ApprovalMode != "" && c.ApprovalMode != c.PermissionMode {
		return fmt.Errorf("explicit approval mode does not match the effective permission mode")
	}
	if strings.TrimSpace(c.WorkspacePath) == "" {
		return fmt.Errorf("workspace path is required")
	}
	switch c.WorkspaceMode {
	case "bound", "legacy":
	default:
		return fmt.Errorf("plan workspace must be bound or legacy")
	}
	seen := make(map[string]struct{}, len(c.Tools))
	for _, tool := range c.Tools {
		if tool.Name == "" || tool.Identity == "" {
			return fmt.Errorf("tool name and identity are required")
		}
		switch tool.Risk {
		case "low", "medium", "high":
		default:
			return fmt.Errorf("tool %q has invalid risk %q", tool.Name, tool.Risk)
		}
		if _, exists := seen[tool.Name]; exists {
			return fmt.Errorf("duplicate tool %q", tool.Name)
		}
		seen[tool.Name] = struct{}{}
	}
	sort.Slice(c.Tools, func(i, j int) bool { return c.Tools[i].Name < c.Tools[j].Name })
	return nil
}

// RetainApprovalForSamePreset 在旧细化入口无法传递审批档时保留同一预设下的显式选择。
func (c *ConfigSnapshot) RetainApprovalForSamePreset(previous *ConfigSnapshot) error {
	if previous == nil || previous.ApprovalMode == "" || previous.PresetID != c.PresetID {
		return nil
	}
	if err := previous.Validate(); err != nil {
		return err
	}
	c.ApprovalMode = previous.ApprovalMode
	c.PermissionMode = previous.PermissionMode
	return nil
}

// VerifyConfig 比较确认快照与当前非秘密配置，返回需要重新确认的漂移。
func VerifyConfig(expected, current *ConfigSnapshot) ([]Change, error) {
	if expected == nil || current == nil {
		return nil, fmt.Errorf("expected and current config snapshots are required")
	}
	if err := expected.Validate(); err != nil {
		return nil, err
	}
	if err := current.Validate(); err != nil {
		return nil, err
	}
	var changes []Change
	compare := func(field, a, b string) {
		if a != b {
			changes = append(changes, Change{Kind: "config", Path: field, Detail: field + " changed"})
		}
	}
	compare("modelRef", expected.ModelRef, current.ModelRef)
	compare("providerId", expected.ProviderID, current.ProviderID)
	compare("modelId", expected.ModelID, current.ModelID)
	compare("endpointId", expected.EndpointID, current.EndpointID)
	compare("presetId", expected.PresetID, current.PresetID)
	compare("permissionMode", expected.PermissionMode, current.PermissionMode)
	compare("approvalMode", expected.ApprovalMode, current.ApprovalMode)
	compare("workspacePath", expected.WorkspacePath, current.WorkspacePath)
	compare("workspaceMode", expected.WorkspaceMode, current.WorkspaceMode)
	if expected.PinModel != current.PinModel {
		changes = append(changes, Change{Kind: "config", Path: "pinModel", Detail: "pinModel changed"})
	}
	expectedTools := make(map[string]ToolSnapshot, len(expected.Tools))
	currentTools := make(map[string]ToolSnapshot, len(current.Tools))
	for _, tool := range expected.Tools {
		expectedTools[tool.Name] = tool
	}
	for _, tool := range current.Tools {
		currentTools[tool.Name] = tool
	}
	for name, before := range expectedTools {
		after, ok := currentTools[name]
		if !ok || before != after {
			changes = append(changes, Change{Kind: "tool", Path: name, Detail: "tool identity, version or risk changed"})
		}
	}
	for name := range currentTools {
		if _, ok := expectedTools[name]; !ok {
			changes = append(changes, Change{Kind: "tool", Path: name, Detail: "tool added to current configuration"})
		}
	}
	return changes, nil
}

// TransitionAllowed 按计划状态机判断转换是否合法。
func TransitionAllowed(from, to string) bool {
	if from == to {
		return false
	}
	switch from {
	case "draft", "refining":
		return to == "awaiting" || to == "needs_update" || to == "interrupted" || to == "cancelled"
	case "awaiting":
		return to == "confirmed" || to == "refining" || to == "needs_update" || to == "interrupted" || to == "cancelled"
	case "confirmed":
		return to == "done" || to == "needs_update" || to == "interrupted" || to == "cancelled"
	case "needs_update", "interrupted":
		return to == "refining" || to == "cancelled"
	case "done", "cancelled":
		return false
	default:
		return false
	}
}

// StructuredOutputInstruction 要求模型只返回固定结构，供服务端严格解码。
const StructuredOutputInstruction = `

## 结构化计划输出
只输出一个 JSON 对象，不要输出 Markdown 代码围栏或额外文字。字段必须为：
{
  "goal": "要交付的结果",
  "dependencies": ["相对路径"],
  "writePaths": ["预计修改或新增的相对路径"],
  "renames": [{"from": "旧相对路径", "to": "新相对路径"}],
  "steps": [{"title": "步骤标题", "description": "具体说明"}],
  "validations": [{"id": "稳定ID", "name": "验证名称", "action": "验证动作", "expected": "预期结果"}],
  "questions": ["影响实施且必须由用户决定的问题，无则为空数组"],
  "suggestions": ["已有安全默认方案的可选建议，无则为空数组"]
}
待回答的问题会阻止实施。细化时只保留尚未解决的问题，不要代替用户作关键决定。所有路径必须相对于有效工作目录，不得包含绝对路径或上级目录。至少包含一个拟改路径、一个实施步骤和一个验证项。`
