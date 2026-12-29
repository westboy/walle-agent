// Package tools 提供 walle 的统一工具框架：
// 注册表（白名单解析/风险分级）+ 审批管理器 + 工具包装链。
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/cloudwego/eino/components/tool"
)

// RiskLevel 工具风险分级。
// RiskLevel 工具风险分级：low 放行 / medium 首次审批 / high 逐次审批。
type RiskLevel string

const (
	RiskLow    RiskLevel = "low"
	RiskMedium RiskLevel = "medium"
	RiskHigh   RiskLevel = "high"
)

// CallAdmission 是一次具体调用的风险判定结果。
// Risk 只能低于或等于工具静态风险；ReadOnly 表示本次调用被证明不产生副作用。
type CallAdmission struct {
	Risk     RiskLevel
	ReadOnly bool
	Reason   string
}

// AdmissionPolicy 按本次调用参数计算风险。必须无副作用：不启动进程、不访问网络、不写文件。
// 解析不确定、失败或不在白名单时必须返回空 Risk 或静态风险，调用方一律按静态风险处理。
type AdmissionPolicy func(ctx context.Context, input json.RawMessage) CallAdmission

// PostExecutionReviewPolicy 声明不可逆操作在结果未知时是否需要人工决策。
type PostExecutionReviewPolicy uint8

const (
	PostExecutionReviewNever PostExecutionReviewPolicy = iota
	PostExecutionReviewRequired
)

var (
	// ErrToolDisabled 表示工具当前被停用。
	ErrToolDisabled = errors.New("tool is disabled")
	// ErrToolRemoved 表示工具已从注册表移除。
	ErrToolRemoved = errors.New("tool is removed")
	// ErrToolChanged 表示工具在守卫创建后发生了同名换版或权限变化。
	ErrToolChanged = errors.New("tool identity or permission changed")
)

// Entry 是注册表中的一项。
// Entry 注册表中的一项工具。
type Entry struct {
	Name        string
	Description string
	Identity    string
	Version     string
	Risk        RiskLevel
	Disabled    bool
	Tool        tool.InvokableTool
	Effect      ToolEffectMode

	// ValidateInput 在审批和工具副作用前对原始参数做无副作用纯校验，失败时拒绝调用且不触发 Hook、审批或操作日志。
	// 不得写文件、访问网络、启动进程或修改数据库；允许只读检查工作区文件，执行时仍须复核 TOCTOU。
	// 不得返回或包装 ErrWorkspaceIdentity 等致命错误哨兵，应返回普通中文原因供模型修正参数。
	ValidateInput func(context.Context, string) error

	PostExecutionReview PostExecutionReviewPolicy
	Revision            uint64
	fullAccessBuiltin   bool

	// Admission 是可信内置工具的调用级风险分类器，只能通过 RegisterAdmissionBuiltin 注册；
	// 扩展注册路径会清空该字段，nil 表示按静态 Risk 处理。
	Admission AdmissionPolicy
}

// IsHostAccessTool 表示该注册项来自应用受控装配的六类宿主工具。
func (e Entry) IsHostAccessTool() bool { return e.fullAccessBuiltin }

// Registry 工具注册表。
// Registry 工具注册表（并发安全）。
type Registry struct {
	mu                  sync.RWMutex
	entries             map[string]Entry
	nextRevision        uint64
	fullAccessAuthority *FullAccessAuthority
	changeListeners     map[uint64]func()
	nextListener        uint64
}

// NewRegistry 创建空注册表。
// NewRegistry 创建空注册表。
func NewRegistry() *Registry {
	return &Registry{entries: make(map[string]Entry), changeListeners: make(map[uint64]func())}
}

// OnChange 注册工具集变化通知。回调在注册锁释放后执行，返回取消订阅函数。
func (r *Registry) OnChange(listener func()) func() {
	if listener == nil {
		return func() {}
	}
	r.mu.Lock()
	if r.changeListeners == nil {
		r.changeListeners = make(map[uint64]func())
	}
	r.nextListener++
	id := r.nextListener
	r.changeListeners[id] = listener
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		delete(r.changeListeners, id)
		r.mu.Unlock()
	}
}

func (r *Registry) notifyChange() {
	r.mu.RLock()
	listeners := make([]func(), 0, len(r.changeListeners))
	for _, listener := range r.changeListeners {
		listeners = append(listeners, listener)
	}
	r.mu.RUnlock()
	for _, listener := range listeners {
		listener()
	}
}

// BindFullAccessAuthority 将当前注册表绑定到唯一应用签发能力；不能跨实例替换或借用。
func (r *Registry) BindFullAccessAuthority(authority *FullAccessAuthority) error {
	if authority == nil {
		return errors.New("full access authority is required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fullAccessAuthority != nil && r.fullAccessAuthority != authority {
		return errors.New("full access authority already bound")
	}
	r.fullAccessAuthority = authority
	return nil
}

// Register 注册工具；同名覆盖，Risk 缺省 low。
func (r *Registry) Register(e Entry) error {
	e.fullAccessBuiltin = false
	e.Admission = nil
	return r.register(e, true)
}

// RegisterUnique 注册扩展工具，防止同名扩展改变已有工具的权限和行为。
func (r *Registry) RegisterUnique(e Entry) error {
	e.fullAccessBuiltin = false
	e.Admission = nil
	return r.register(e, false)
}

// RegisterUniqueBatch 在全部扩展工具通过校验后一次注册，冲突时不暴露部分结果。
func (r *Registry) RegisterUniqueBatch(entries []Entry) error {
	r.mu.Lock()
	next := cloneRegistryEntries(r.entries)
	nextRevision := r.nextRevision
	for _, entry := range entries {
		normalized, err := normalizeRegistryEntry(entry)
		if err != nil {
			r.mu.Unlock()
			return err
		}
		normalized.fullAccessBuiltin = false
		normalized.Admission = nil
		if _, exists := next[normalized.Name]; exists {
			r.mu.Unlock()
			return fmt.Errorf("工具 %q 已注册", normalized.Name)
		}
		nextRevision++
		normalized.Revision = nextRevision
		next[normalized.Name] = normalized
	}
	r.nextRevision = nextRevision
	r.entries = next
	r.mu.Unlock()
	r.notifyChange()
	return nil
}

// ReplacePluginEntries 原子替换正式插件工具，未变化项保留 Revision 以避免使现有守卫失效。
func (r *Registry) ReplacePluginEntries(entries []Entry) error {
	r.mu.Lock()
	next := cloneRegistryEntries(r.entries)
	for name, entry := range r.entries {
		if strings.HasPrefix(entry.Identity, "plugin:") {
			delete(next, name)
		}
	}
	nextRevision := r.nextRevision
	for _, entry := range entries {
		normalized, err := normalizeRegistryEntry(entry)
		if err != nil {
			r.mu.Unlock()
			return err
		}
		if !strings.HasPrefix(normalized.Identity, "plugin:") {
			r.mu.Unlock()
			return fmt.Errorf("工具 %q 不是插件注册项", normalized.Name)
		}
		if _, exists := next[normalized.Name]; exists {
			r.mu.Unlock()
			return fmt.Errorf("工具 %q 与现有注册项冲突", normalized.Name)
		}
		normalized.fullAccessBuiltin = false
		normalized.Admission = nil
		if current, ok := r.entries[normalized.Name]; ok && current.Identity == normalized.Identity &&
			current.Version == normalized.Version && current.Risk == normalized.Risk && current.Disabled == normalized.Disabled &&
			current.PostExecutionReview == normalized.PostExecutionReview {
			normalized.Revision = current.Revision
		} else {
			nextRevision++
			normalized.Revision = nextRevision
		}
		next[normalized.Name] = normalized
	}
	r.nextRevision = nextRevision
	r.entries = next
	r.mu.Unlock()
	r.notifyChange()
	return nil
}

// RemoveEntry 仅在当前注册项与快照完全匹配时删除，避免断开连接误删后来注册的工具。
func (r *Registry) RemoveEntry(snapshot Entry) {
	r.mu.Lock()
	current, ok := r.entries[snapshot.Name]
	removed := ok && current.Identity == snapshot.Identity && current.Version == snapshot.Version &&
		current.Risk == snapshot.Risk && current.Revision == snapshot.Revision
	if removed {
		delete(r.entries, snapshot.Name)
	}
	r.mu.Unlock()
	if removed {
		r.notifyChange()
	}
}

func cloneRegistryEntries(entries map[string]Entry) map[string]Entry {
	out := make(map[string]Entry, len(entries))
	for name, entry := range entries {
		out[name] = entry
	}
	return out
}

// RegisterFullAccessBuiltin 供应用装配已知内置实现。扩展注册无法保留此标记。
func (r *Registry) RegisterFullAccessBuiltin(e Entry) error {
	return r.registerFullAccessBuiltin(e, nil)
}

// RegisterAdmissionBuiltin 注册带调用级风险分类的可信内置工具，只能由应用装配调用。
// 常规 Register/RegisterUnique 与插件替换路径会清空分类器，扩展无法自报低风险。
func (r *Registry) RegisterAdmissionBuiltin(e Entry, admission AdmissionPolicy) error {
	if admission == nil {
		return fmt.Errorf("tool %q admission policy is required", e.Name)
	}
	return r.registerFullAccessBuiltin(e, admission)
}

func (r *Registry) registerFullAccessBuiltin(e Entry, admission AdmissionPolicy) error {
	if !IsFullAccessBuiltinName(e.Name) {
		return fmt.Errorf("工具 %q 不支持完全访问", e.Name)
	}
	e.fullAccessBuiltin = true
	e.Admission = admission
	return r.register(e, false)
}

func normalizeRegistryEntry(e Entry) (Entry, error) {
	if e.Name == "" || e.Tool == nil {
		return Entry{}, fmt.Errorf("tool name and implementation are required")
	}
	if e.Risk == "" {
		e.Risk = RiskLow
	}
	switch e.Risk {
	case RiskLow, RiskMedium, RiskHigh:
	default:
		return Entry{}, fmt.Errorf("tool %q has invalid risk level %q", e.Name, e.Risk)
	}
	switch e.PostExecutionReview {
	case PostExecutionReviewNever, PostExecutionReviewRequired:
	default:
		return Entry{}, fmt.Errorf("tool %q has invalid post-execution review policy %d", e.Name, e.PostExecutionReview)
	}
	if e.Identity == "" {
		e.Identity = e.Name
	}
	return e, nil
}

func (r *Registry) register(e Entry, replace bool) error {
	e, err := normalizeRegistryEntry(e)
	if err != nil {
		return err
	}
	r.mu.Lock()
	if _, exists := r.entries[e.Name]; exists && !replace {
		r.mu.Unlock()
		return fmt.Errorf("工具 %q 已注册", e.Name)
	}
	r.nextRevision++
	e.Revision = r.nextRevision
	r.entries[e.Name] = e
	r.mu.Unlock()
	r.notifyChange()
	return nil
}

// Get 返回单个工具项。
// Get 返回单个工具项。
func (r *Registry) Get(name string) (Entry, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.entries[name]
	return e, ok
}

// SetEnabled 动态启用或停用工具，并使已有守卫失效。
func (r *Registry) SetEnabled(name string, enabled bool) {
	r.mu.Lock()
	e, ok := r.entries[name]
	if !ok || e.Disabled == !enabled {
		r.mu.Unlock()
		return
	}
	e.Disabled = !enabled
	r.nextRevision++
	e.Revision = r.nextRevision
	r.entries[name] = e
	r.mu.Unlock()
	r.notifyChange()
}

// ValidateEntry 核验守卫创建时的工具身份、版本、风险和启用状态仍然有效。
func (r *Registry) ValidateEntry(snapshot Entry) error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.validateEntryLocked(snapshot)
}

func (r *Registry) validateEntryLocked(snapshot Entry) error {
	current, ok := r.entries[snapshot.Name]
	if !ok {
		return ErrToolRemoved
	}
	if current.Disabled {
		return ErrToolDisabled
	}
	if current.Revision != snapshot.Revision || current.Identity != snapshot.Identity || current.Version != snapshot.Version ||
		current.Risk != snapshot.Risk || current.PostExecutionReview != snapshot.PostExecutionReview || current.fullAccessBuiltin != snapshot.fullAccessBuiltin {
		return ErrToolChanged
	}
	return nil
}

// Names 返回全部已注册工具名（排序稳定）。
// Names 返回全部已注册工具名（稳定排序）。
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.entries))
	for n := range r.entries {
		names = append(names, n)
	}
	sortStrings(names)
	return names
}

// EnabledNames 返回当前启用的工具名（排序稳定）。
func (r *Registry) EnabledNames() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.entries))
	for n, e := range r.entries {
		if !e.Disabled {
			names = append(names, n)
		}
	}
	sortStrings(names)
	return names
}

// ToolCeiling 是父 Run 允许子 Run 继承的工具身份与权限上限。
type ToolCeiling struct {
	Identity            string
	Version             string
	Revision            uint64
	Risk                RiskLevel
	PostExecutionReview PostExecutionReviewPolicy
}

// Allows 判断当前工具是否仍在父 Run 授权范围内。
func (c ToolCeiling) Allows(e Entry) bool {
	return c.Identity == e.Identity && c.Version == e.Version && c.Revision == e.Revision &&
		c.PostExecutionReview == e.PostExecutionReview && riskRank(c.Risk) >= riskRank(e.Risk)
}

// AllowsStable 判断稳定身份、版本、风险和审阅策略是否仍匹配，忽略运行期注册修订。
// 完全访问会话授权使用稳定身份；每个 Run 的守卫仍通过 Revision 绑定精确注册项。
func (c ToolCeiling) AllowsStable(e Entry) bool {
	return c.Identity == e.Identity && c.Version == e.Version &&
		c.PostExecutionReview == e.PostExecutionReview && riskRank(c.Risk) >= riskRank(e.Risk)
}

func riskRank(risk RiskLevel) int {
	switch risk {
	case RiskLow:
		return 0
	case RiskMedium:
		return 1
	default:
		return 2
	}
}

// Resolve 按白名单生成 ADK 工具集。
// 支持 "*"（全部）与后缀通配（如 "mcp__*"）。
// Resolve 按白名单生成 ADK 工具集；支持 "*" 与后缀通配（如 mcp__*）。
func (r *Registry) Resolve(whitelist []string) ([]tool.BaseTool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	selected := make(map[string]Entry)
	for _, pattern := range whitelist {
		switch {
		case pattern == "*":
			for n, e := range r.entries {
				if !e.Disabled {
					selected[n] = e
				}
			}
		case strings.HasSuffix(pattern, "*"):
			prefix := strings.TrimSuffix(pattern, "*")
			for n, e := range r.entries {
				if !e.Disabled && strings.HasPrefix(n, prefix) {
					selected[n] = e
				}
			}
		default:
			e, ok := r.entries[pattern]
			if !ok {
				return nil, fmt.Errorf("tool %q not registered", pattern)
			}
			if e.Disabled {
				return nil, fmt.Errorf("tool %q is disabled", pattern)
			}
			selected[pattern] = e
		}
	}

	out := make([]tool.BaseTool, 0, len(selected))
	for _, e := range selected {
		out = append(out, e.Tool)
	}
	return out, nil
}

// WhitelistForCeilings 将白名单收敛到父 Run 的工具身份与权限上限内。
func (r *Registry) WhitelistForCeilings(whitelist []string, ceilings map[string]ToolCeiling) ([]string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	selected := make(map[string]Entry)
	for _, pattern := range whitelist {
		switch {
		case pattern == "*":
			for n, e := range r.entries {
				if !e.Disabled {
					selected[n] = e
				}
			}
		case strings.HasSuffix(pattern, "*"):
			prefix := strings.TrimSuffix(pattern, "*")
			for n, e := range r.entries {
				if !e.Disabled && strings.HasPrefix(n, prefix) {
					selected[n] = e
				}
			}
		default:
			e, ok := r.entries[pattern]
			if !ok {
				return nil, fmt.Errorf("tool %q not registered", pattern)
			}
			if e.Disabled {
				continue
			}
			selected[pattern] = e
		}
	}

	out := make([]string, 0, len(selected))
	for name, entry := range selected {
		ceiling, ok := ceilings[name]
		if ok && ceiling.Allows(entry) {
			out = append(out, name)
		}
	}
	sortStrings(out)
	return out, nil
}

// WhitelistForCeilingsIntersection 返回白名单与稳定授权身份的交集。
// 与 WhitelistForCeilings 不同，已移除、停用或换版的工具静默省略，供完全访问动态工具收敛使用。
func (r *Registry) WhitelistForCeilingsIntersection(whitelist []string, ceilings map[string]ToolCeiling) ([]string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	selected := make(map[string]Entry)
	for _, pattern := range whitelist {
		switch {
		case pattern == "*":
			for n, e := range r.entries {
				if !e.Disabled {
					selected[n] = e
				}
			}
		case strings.HasSuffix(pattern, "*"):
			prefix := strings.TrimSuffix(pattern, "*")
			for n, e := range r.entries {
				if !e.Disabled && strings.HasPrefix(n, prefix) {
					selected[n] = e
				}
			}
		default:
			if e, ok := r.entries[pattern]; ok && !e.Disabled {
				selected[pattern] = e
			}
		}
	}
	out := make([]string, 0, len(selected))
	for name, entry := range selected {
		if ceiling, ok := ceilings[name]; ok && ceiling.AllowsStable(entry) {
			out = append(out, name)
		}
	}
	sortStrings(out)
	return out, nil
}

// SnapshotWhitelist 展开白名单并返回当前启用工具的非秘密身份快照。
func (r *Registry) SnapshotWhitelist(whitelist []string) ([]Entry, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	selected := make(map[string]Entry)
	for _, pattern := range whitelist {
		switch {
		case pattern == "*":
			for name, entry := range r.entries {
				if !entry.Disabled {
					selected[name] = entry
				}
			}
		case strings.HasSuffix(pattern, "*"):
			prefix := strings.TrimSuffix(pattern, "*")
			for name, entry := range r.entries {
				if !entry.Disabled && strings.HasPrefix(name, prefix) {
					selected[name] = entry
				}
			}
		default:
			entry, ok := r.entries[pattern]
			if !ok {
				return nil, fmt.Errorf("tool %q not registered", pattern)
			}
			if entry.Disabled {
				return nil, fmt.Errorf("tool %q is disabled", pattern)
			}
			selected[pattern] = entry
		}
	}
	out := make([]Entry, 0, len(selected))
	for _, entry := range selected {
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// SnapshotEffectiveTools 展开白名单并返回当前启用的全部有效工具。
func (r *Registry) SnapshotEffectiveTools(whitelist []string) ([]Entry, error) {
	return r.SnapshotWhitelist(whitelist)
}

// SnapshotHostAccessTools 返回预设允许且来自应用受控装配的六类宿主工具。
func (r *Registry) SnapshotHostAccessTools(whitelist []string) ([]Entry, error) {
	entries, err := r.SnapshotWhitelist(whitelist)
	if err != nil {
		return nil, err
	}
	selected := entries[:0]
	for _, entry := range entries {
		if entry.IsHostAccessTool() {
			selected = append(selected, entry)
		}
	}
	return selected, nil
}

// SnapshotFullAccessTools 保留旧 API 语义，仅返回宿主工具子集。
// 新代码应使用 SnapshotEffectiveTools 或 SnapshotHostAccessTools。
func (r *Registry) SnapshotFullAccessTools(whitelist []string) ([]Entry, error) {
	return r.SnapshotHostAccessTools(whitelist)
}

// RiskOf 返回工具风险级（未注册默认 high——未知工具从严）。
// RiskOf 返回工具风险级；未注册默认 high（未知工具从严）。
func (r *Registry) RiskOf(name string) RiskLevel {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if e, ok := r.entries[name]; ok {
		return e.Risk
	}
	return RiskHigh
}

// sortStrings 插入排序（避免额外 import，集合规模小）。
func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// ResolvePath 校验路径在 workspace 内，返回绝对路径。
// 空路径或越权路径返回错误。
func ResolvePath(workspace, p string) (string, error) {
	if p == "" {
		return "", fmt.Errorf("path is required")
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(workspace, p)
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	wsAbs, err := filepath.Abs(workspace)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(wsAbs, abs)
	if err != nil || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("path %q is outside workspace %q", p, workspace)
	}
	return abs, nil
}

// OpenWorkspacePath 返回限定在有效 Run 工作区内的文件根和相对路径。调用者关闭文件根。
func OpenWorkspacePath(ctx context.Context, fallback, path string) (*os.Root, string, error) {
	workspace, ok := WorkspaceFrom(ctx, fallback)
	if !ok || workspace == "" {
		return nil, "", fmt.Errorf("conversation workspace is not bound")
	}
	workspace, err := filepath.Abs(workspace)
	if err != nil {
		return nil, "", err
	}
	abs, err := ResolvePath(workspace, path)
	if err != nil {
		return nil, "", err
	}
	rel, err := filepath.Rel(workspace, abs)
	if err != nil {
		return nil, "", err
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, "", fmt.Errorf("打开工作区: %w", err)
	}
	return root, rel, nil
}

var workspaceSafeTools = []string{
	"web_fetch",
	"load_skill",
	"save_memory",
	"recall_memory",
	"knowledge_search",
	"TaskCreate",
	"TaskList",
	"TaskGet",
	"TaskUpdate",
	"TaskComplete",
	"task",
	"task_batch",
}

// WhitelistForWorkspace 将预设白名单收敛到当前目录能力。
// 未绑定会话只保留不依赖本地目录的文本、网络与全局知识能力。
func WhitelistForWorkspace(whitelist []string, workspaceBound bool) []string {
	if workspaceBound {
		return append([]string(nil), whitelist...)
	}
	safe := make(map[string]bool, len(workspaceSafeTools))
	for _, name := range workspaceSafeTools {
		safe[name] = true
	}
	selected := make(map[string]bool)
	for _, pattern := range whitelist {
		switch {
		case pattern == "*":
			for _, name := range workspaceSafeTools {
				selected[name] = true
			}
		case strings.HasSuffix(pattern, "*"):
			prefix := strings.TrimSuffix(pattern, "*")
			for _, name := range workspaceSafeTools {
				if strings.HasPrefix(name, prefix) {
					selected[name] = true
				}
			}
		default:
			if safe[pattern] {
				selected[pattern] = true
			}
		}
	}
	out := make([]string, 0, len(selected))
	for _, name := range workspaceSafeTools {
		if selected[name] {
			out = append(out, name)
		}
	}
	return out
}

// WhitelistForRegisteredWorkspace 在目录能力过滤后再与当前注册表取交集。
// 避免安全工具未注册时把通配白名单变成显式缺失工具。
func (r *Registry) WhitelistForRegisteredWorkspace(whitelist []string, workspaceBound bool) []string {
	if workspaceBound {
		return append([]string(nil), whitelist...)
	}
	registered := make(map[string]bool)
	for _, name := range r.EnabledNames() {
		registered[name] = true
	}
	filtered := WhitelistForWorkspace(whitelist, false)
	out := filtered[:0]
	for _, name := range filtered {
		if registered[name] {
			out = append(out, name)
		}
	}
	return out
}

// Remove 从注册表移除工具（MCP Server 断开时用）。
func (r *Registry) Remove(name string) {
	r.mu.Lock()
	_, removed := r.entries[name]
	delete(r.entries, name)
	r.mu.Unlock()
	if removed {
		r.notifyChange()
	}
}
