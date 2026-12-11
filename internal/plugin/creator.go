package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
)

// stagingSubdir staging 临时目录名（位于用户插件目录下，重启不加载）。
const stagingSubdir = ".staging"

// maxStagingPlugins 单会话 staging 插件上限，防止堆积。
const maxStagingPlugins = 10

// ToolRegistrar 工具注册门面（由 tools.Registry 实现，避免 plugin 反向依赖具体装配）。
type ToolRegistrar interface {
	Get(name string) (tools.Entry, bool)
	RegisterUnique(e tools.Entry) error
}

// Creator 创造模式：Agent 自生成插件（create → test → register 三态）。
type Creator struct {
	pluginsDir string // 用户插件目录（固化目标）
	projectDir string // 当前项目插件目录，固化重载不得遗漏
	stagingDir string // <pluginsDir>/.staging
	reg        *Registry
	toolReg    ToolRegistrar
	approval   *tools.ApprovalManager
	bus        *eventbus.Bus

	mu      sync.Mutex
	staging map[string]string

	// OnSolidify 固化成功回调（main.go 用于热加载 + 通知前端）。
	OnSolidify func(name string) error
}

// NewCreator 创建创造器。
func NewCreator(pluginsDir, projectDir string, reg *Registry, toolReg ToolRegistrar, approval *tools.ApprovalManager, bus *eventbus.Bus) *Creator {
	return &Creator{
		pluginsDir: pluginsDir,
		projectDir: projectDir,
		stagingDir: filepath.Join(pluginsDir, stagingSubdir),
		reg:        reg,
		toolReg:    toolReg,
		approval:   approval,
		bus:        bus,
		staging:    make(map[string]string),
	}
}

type createToolInput struct {
	Name        string          `json:"name" jsonschema_description:"插件名（小写字母/数字/下划线，如 csv_to_json）"`
	Description string          `json:"description" jsonschema_description:"插件功能描述（模型据此决定何时调用）"`
	Parameters  json.RawMessage `json:"parameters" jsonschema_description:"参数 JSON Schema（object 类型）"`
	Entry       string          `json:"entry" jsonschema_description:"入口文件名（run.py / run.js / run.sh）"`
	Runtime     string          `json:"runtime" jsonschema_description:"运行时：python3 / node / sh / powershell"`
	Script      string          `json:"script" jsonschema_description:"入口脚本全文。脚本从 stdin 读参数 JSON，向 stdout 写 {\"output\": ...} 或 {\"error\": ...}"`
}

type testToolInput struct {
	Name        string         `json:"name" jsonschema_description:"要试运行的 staging 插件名"`
	SampleInput map[string]any `json:"sampleInput" jsonschema_description:"样例参数"`
}

type registerToolInput struct {
	Name string `json:"name" jsonschema_description:"要固化的 staging 插件名"`
}

// Tools 返回三个元工具（由 main 注册：create/test 为 medium，register 为 high）。
func (c *Creator) Tools() (create, test, register tool.InvokableTool, err error) {
	create, err = utils.InferTool("create_tool", "创建一个新工具插件（staging 状态，仅当前会话生效）。先写插件声明与脚本，再用 test_tool 验证，最后 register_tool 固化。", c.create)
	if err != nil {
		return nil, nil, nil, err
	}
	test, err = utils.InferTool("test_tool", "试运行一个 staging 插件，验证其行为。失败时根据错误信息修复脚本后重试。", c.test)
	if err != nil {
		return nil, nil, nil, err
	}
	register, err = utils.InferTool("register_tool", "固化一个 staging 插件到用户插件目录（需要用户审批）。固化后所有对话可用。", c.register)
	if err != nil {
		return nil, nil, nil, err
	}
	return create, test, register, nil
}

// create 生成 staging 插件。
func (c *Creator) create(ctx context.Context, in createToolInput) (string, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" || !validPluginName(name) {
		return "", fmt.Errorf("插件名必须是字母/数字/下划线且非空")
	}
	owner, err := c.conversationID(ctx)
	if err != nil {
		return "", err
	}
	if !validPluginEntry(in.Entry) || strings.TrimSpace(in.Script) == "" {
		return "", fmt.Errorf("entry 与 script 不能为空，且 entry 必须是插件目录内的文件名")
	}
	if len(in.Script) > 64*1024 {
		return "", fmt.Errorf("脚本过大（>64KB）")
	}

	// 防覆盖：已存在正式插件或 staging 同名时拒绝
	if _, ok := c.reg.Get(name); ok {
		return "", fmt.Errorf("插件 %q 已存在（正式或内置）", name)
	}
	if _, ok := c.toolReg.Get(name); ok {
		return "", fmt.Errorf("工具 %q 已注册，请选择其他插件名", name)
	}
	dir := filepath.Join(c.stagingDir, name)
	if _, err := os.Stat(dir); err == nil {
		return "", fmt.Errorf("staging 插件 %q 已存在，先注册或换名", name)
	}

	// 会话内 staging 数量上限
	c.mu.Lock()
	count := 0
	for _, conversationID := range c.staging {
		if conversationID == owner {
			count++
		}
	}
	c.mu.Unlock()
	if count >= maxStagingPlugins {
		return "", fmt.Errorf("staging 插件数量已达上限（%d）", maxStagingPlugins)
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	manifest := Manifest{
		Name: name, Version: "0.1.0", Description: in.Description,
		Parameters: in.Parameters, Entry: in.Entry, Runtime: in.Runtime,
		RiskLevel: "high", TimeoutMs: 30000, Author: "agent", CreatedBy: "agent",
	}
	if len(manifest.Parameters) == 0 {
		manifest.Parameters = json.RawMessage(`{"type":"object","properties":{}}`)
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), data, 0o644); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, in.Entry), []byte(in.Script), 0o644); err != nil {
		return "", err
	}

	// staging 只保留在会话所有权的临时目录，不进入全局工具门面。
	pl, err := parseManifest(data, ScopeUser, dir)
	if err != nil {
		return "", fmt.Errorf("manifest 校验失败: %w", err)
	}
	if _, err := NewInvokableTool(pl); err != nil {
		return "", err
	}
	c.mu.Lock()
	c.staging[name] = owner
	c.mu.Unlock()

	c.emitPluginChanged(name, "staged")
	return fmt.Sprintf("插件 %q 已创建（staging，仅本对话可用）。请用 test_tool 验证行为。", name), nil
}

// test 试运行 staging 插件。
func (c *Creator) test(ctx context.Context, in testToolInput) (string, error) {
	if err := c.checkStagingOwner(ctx, in.Name); err != nil {
		return "", err
	}
	dir := filepath.Join(c.stagingDir, in.Name)
	data, err := os.ReadFile(filepath.Join(dir, "plugin.json"))
	if err != nil {
		return "", fmt.Errorf("staging 插件 %q 不存在", in.Name)
	}
	pl, err := parseManifest(data, ScopeUser, dir)
	if err != nil {
		return "", err
	}
	tl, err := NewInvokableTool(pl)
	if err != nil {
		return "", err
	}
	argsJSON, _ := json.Marshal(in.SampleInput)
	out, err := tl.InvokableRun(ctx, string(argsJSON))
	if err != nil {
		return fmt.Sprintf("试运行失败：%v\n请根据错误修复脚本（create_tool 重新生成）后重试。", err), nil
	}
	return fmt.Sprintf("试运行成功，输出：\n%s", out), nil
}

// register 固化 staging 插件（需用户审批）。
func (c *Creator) register(ctx context.Context, in registerToolInput) (string, error) {
	name := strings.TrimSpace(in.Name)
	if err := c.checkStagingOwner(ctx, name); err != nil {
		return "", err
	}
	stagingPath := filepath.Join(c.stagingDir, name)
	if _, err := os.Stat(filepath.Join(stagingPath, "plugin.json")); err != nil {
		return "", fmt.Errorf("staging 插件 %q 不存在", name)
	}

	// 固化需人工审批（高风险）
	rc, ok := tools.RunContextFrom(ctx)
	if !ok {
		return "", fmt.Errorf("register_tool 缺少 run context")
	}
	decision, err := c.approval.RequestWithSource(ctx, tools.ApprovalSource{
		ProjectID: rc.ProjectID, ConversationID: rc.ConversationID, RunID: rc.RunID, MessageID: rc.MessageID,
		Workspace: rc.Workspace, WorkspaceMode: rc.WorkspaceMode,
		ToolIdentity: "register_tool",
	}, fmt.Sprintf("register_tool:%s", name), json.RawMessage(fmt.Sprintf(`{"plugin":%q}`, name)), tools.RiskHigh)
	if err != nil {
		return fmt.Sprintf("[审批未完成] %v", err), nil
	}
	if !decision.Allow {
		return "[用户拒绝了固化，插件保持 staging 状态]", nil
	}

	// 移动到正式插件目录并重载注册表
	target := filepath.Join(c.pluginsDir, name)
	if _, err := os.Stat(target); err == nil {
		return "", fmt.Errorf("目标插件 %q 已存在", name)
	}
	previous := c.reg.Snapshot()
	owner := rc.ConversationID
	rollback := func(cause error) error {
		c.reg.Restore(previous)
		renameErr := os.Rename(target, stagingPath)
		c.mu.Lock()
		c.staging[name] = owner
		c.mu.Unlock()
		if c.OnSolidify != nil {
			if syncErr := c.OnSolidify(name); syncErr != nil {
				return errors.Join(cause, renameErr, syncErr)
			}
		}
		return errors.Join(cause, renameErr)
	}
	if err := os.MkdirAll(c.pluginsDir, 0o755); err != nil {
		return "", err
	}
	if err := os.Rename(stagingPath, target); err != nil {
		return "", fmt.Errorf("移动失败: %w", err)
	}
	if err := c.reg.Reload(c.pluginsDir, c.projectDir); err != nil {
		return "", rollback(fmt.Errorf("重载注册表失败: %w", err))
	}
	c.mu.Lock()
	delete(c.staging, name)
	c.mu.Unlock()

	c.emitPluginChanged(name, "solidified")
	if c.OnSolidify != nil {
		if err := c.OnSolidify(name); err != nil {
			return "", rollback(fmt.Errorf("同步固化插件失败: %w", err))
		}
	}
	return fmt.Sprintf("插件 %q 已固化到用户插件目录，所有对话可用。", name), nil
}

// emitPluginChanged 发插件变更事件（前端刷新）。
func (c *Creator) emitPluginChanged(name, action string) {
	c.bus.Publish("chat:event", events.StreamEvent{
		Type:      events.EventPluginChanged,
		Seq:       0,
		Payload:   map[string]any{"pluginId": name, "action": action},
		Timestamp: time.Now().UnixMilli(),
	})
}

func (c *Creator) conversationID(ctx context.Context) (string, error) {
	rc, ok := tools.RunContextFrom(ctx)
	if !ok || strings.TrimSpace(rc.ConversationID) == "" {
		return "", fmt.Errorf("staging 操作缺少会话身份")
	}
	return rc.ConversationID, nil
}

func (c *Creator) checkStagingOwner(ctx context.Context, name string) error {
	owner, err := c.conversationID(ctx)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.staging[name] != owner {
		return fmt.Errorf("staging 插件 %q 不存在或当前会话无权访问", name)
	}
	return nil
}

// validPluginName 插件名校验：字母/数字/下划线，≤64 字符。
func validPluginName(name string) bool {
	if len(name) > 64 {
		return false
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_') {
			return false
		}
	}
	return true
}

// CleanStaging 清理 staging 目录（启动时调用：重启后 staging 失效）。
func (c *Creator) CleanStaging() error {
	c.mu.Lock()
	c.staging = make(map[string]string)
	c.mu.Unlock()
	return os.RemoveAll(c.stagingDir)
}
