// Package tools 提供 walle 的统一工具框架：
// 注册表（白名单解析/风险分级）+ 审批管理器 + 工具包装链。
package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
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

// Entry 是注册表中的一项。
// Entry 注册表中的一项工具。
type Entry struct {
	Name        string
	Description string
	Risk        RiskLevel
	Tool        tool.InvokableTool
}

// Registry 工具注册表。
// Registry 工具注册表（并发安全）。
type Registry struct {
	mu      sync.RWMutex
	entries map[string]Entry
}

// NewRegistry 创建空注册表。
// NewRegistry 创建空注册表。
func NewRegistry() *Registry {
	return &Registry{entries: make(map[string]Entry)}
}

// Register 注册工具；同名覆盖，Risk 缺省 low。
func (r *Registry) Register(e Entry) error {
	return r.register(e, true)
}

// RegisterUnique 注册扩展工具，防止同名扩展改变已有工具的权限和行为。
func (r *Registry) RegisterUnique(e Entry) error {
	return r.register(e, false)
}

func (r *Registry) register(e Entry, replace bool) error {
	if e.Name == "" || e.Tool == nil {
		return fmt.Errorf("tool name and implementation are required")
	}
	if e.Risk == "" {
		e.Risk = RiskLow
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.entries[e.Name]; exists && !replace {
		return fmt.Errorf("工具 %q 已注册", e.Name)
	}
	r.entries[e.Name] = e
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
				selected[n] = e
			}
		case strings.HasSuffix(pattern, "*"):
			prefix := strings.TrimSuffix(pattern, "*")
			for n, e := range r.entries {
				if strings.HasPrefix(n, prefix) {
					selected[n] = e
				}
			}
		default:
			e, ok := r.entries[pattern]
			if !ok {
				return nil, fmt.Errorf("tool %q not registered", pattern)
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
	workspace, err := filepath.Abs(WorkspaceFrom(ctx, fallback))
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

// Remove 从注册表移除工具（MCP Server 断开时用）。
func (r *Registry) Remove(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.entries, name)
}
