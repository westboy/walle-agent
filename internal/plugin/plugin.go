// Package plugin 实现脚本插件体系：
// 单目录纯文本资产（plugin.json + 执行脚本），三级作用域，
// 子进程执行（stdin/stdout JSON 协议），热插拔免编译。
package plugin

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

//go:embed all:builtin
var builtinFS embed.FS

// 作用域（优先级从低到高）。
const (
	ScopeBuiltin = "builtin"
	ScopeUser    = "user"
	ScopeProject = "project"
)

// Manifest 是 plugin.json 的声明结构。
type Manifest struct {
	Name        string          `json:"name"`
	Version     string          `json:"version"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"` // JSON Schema
	Entry       string          `json:"entry"`      // 执行脚本文件名（相对插件目录）
	Runtime     string          `json:"runtime"`    // python3 / node / sh / powershell；空则按扩展名推断
	RiskLevel   string          `json:"riskLevel"`  // low / medium / high；缺省 high（第三方内容从严）
	TimeoutMs   int             `json:"timeoutMs"`  // 缺省 30000
	Author      string          `json:"author"`
	CreatedBy   string          `json:"createdBy"` // manual / agent（创造模式生成）
}

// Plugin 是已加载的插件。
type Plugin struct {
	Name        string
	Version     string
	Description string
	Parameters  json.RawMessage
	Entry       string
	Runtime     string
	RiskLevel   string
	TimeoutMs   int
	Author      string
	CreatedBy   string
	Scope       string
	Path        string // 插件目录绝对路径
	Enabled     bool
}

// Summary 注入系统提示的索引项。
type Summary struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Scope       string `json:"scope"`
}

// Registry 插件注册表（并发安全）。
type Registry struct {
	mu       sync.RWMutex
	byName   map[string]*Plugin
	disabled map[string]bool
}

// New 创建注册表并加载三级作用域。
func New(userDir, projectDir string) (*Registry, error) {
	r := &Registry{byName: make(map[string]*Plugin), disabled: make(map[string]bool)}
	if err := r.loadEmbedded(); err != nil {
		return nil, err
	}
	if userDir != "" {
		if err := r.loadDir(userDir, ScopeUser); err != nil {
			return nil, err
		}
	}
	if projectDir != "" {
		if err := r.loadDir(projectDir, ScopeProject); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// Reload 在候选注册表完成全部扫描后一次替换，失败保留旧快照。
func (r *Registry) Reload(userDir, projectDir string) error {
	r.mu.RLock()
	candidate := &Registry{byName: make(map[string]*Plugin), disabled: r.disabled}
	r.mu.RUnlock()
	if err := candidate.loadEmbedded(); err != nil {
		return err
	}
	if userDir != "" {
		if err := candidate.loadDir(userDir, ScopeUser); err != nil {
			return err
		}
	}
	if projectDir != "" {
		if err := candidate.loadDir(projectDir, ScopeProject); err != nil {
			return err
		}
	}
	r.mu.Lock()
	r.byName = candidate.byName
	r.mu.Unlock()
	return nil
}

// Snapshot 返回当前插件清单的独立副本，供跨组件同步失败时恢复。
func (r *Registry) Snapshot() map[string]*Plugin {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make(map[string]*Plugin, len(r.byName))
	for name, plugin := range r.byName {
		cp := *plugin
		out[name] = &cp
	}
	return out
}

// Restore 以一次赋值恢复先前快照，避免回滚过程暴露部分清单。
func (r *Registry) Restore(snapshot map[string]*Plugin) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.byName = snapshot
}

func (r *Registry) loadEmbedded() error {
	return fs.WalkDir(builtinFS, "builtin", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Base(p) != "plugin.json" {
			return err
		}
		data, err := builtinFS.ReadFile(p)
		if err != nil {
			return err
		}
		pl, err := parseManifest(data, ScopeBuiltin, filepath.Dir(p))
		if err != nil {
			return fmt.Errorf("parse %s: %w", p, err)
		}
		r.mu.Lock()
		r.byName[pl.Name] = pl
		r.mu.Unlock()
		return nil
	})
}

func (r *Registry) loadDir(dir, scope string) error {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		path := filepath.Join(dir, e.Name(), "plugin.json")
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		pl, err := parseManifest(data, scope, filepath.Join(dir, e.Name()))
		if err != nil {
			return fmt.Errorf("parse %s: %w", path, err)
		}
		r.mu.Lock()
		r.byName[pl.Name] = pl // 高级作用域后加载，自然覆盖
		r.mu.Unlock()
	}
	return nil
}

// parseManifest 解析并校验 plugin.json。
func parseManifest(data []byte, scope, dir string) (*Plugin, error) {
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("json: %w", err)
	}
	if m.Name == "" {
		return nil, fmt.Errorf("missing name")
	}
	if m.Entry == "" {
		return nil, fmt.Errorf("missing entry")
	}
	if m.Description == "" {
		return nil, fmt.Errorf("missing description")
	}
	if len(m.Parameters) == 0 {
		m.Parameters = json.RawMessage(`{"type":"object","properties":{}}`)
	}
	if m.RiskLevel == "" {
		m.RiskLevel = "high" // 第三方内容从严
	}
	switch m.RiskLevel {
	case "low", "medium", "high":
	default:
		return nil, fmt.Errorf("invalid riskLevel %q", m.RiskLevel)
	}
	if !validPluginEntry(m.Entry) {
		return nil, fmt.Errorf("invalid plugin entry %q", m.Entry)
	}
	if m.TimeoutMs <= 0 {
		m.TimeoutMs = 30000
	}
	if m.Runtime == "" {
		m.Runtime = inferRuntime(m.Entry)
	}
	return &Plugin{
		Name: m.Name, Version: m.Version, Description: m.Description,
		Parameters: m.Parameters, Entry: m.Entry, Runtime: m.Runtime,
		RiskLevel: m.RiskLevel, TimeoutMs: m.TimeoutMs,
		Author: m.Author, CreatedBy: m.CreatedBy,
		Scope: scope, Path: dir, Enabled: true,
	}, nil
}

func validPluginEntry(entry string) bool {
	if entry == "" || entry == "." || entry == ".." || strings.ContainsAny(entry, `/\`) {
		return false
	}
	return filepath.IsLocal(entry)
}

// inferRuntime 按入口文件扩展名推断运行时。
func inferRuntime(entry string) string {
	switch strings.ToLower(filepath.Ext(entry)) {
	case ".py":
		return "python3"
	case ".js":
		return "node"
	case ".sh":
		return "sh"
	case ".ps1":
		return "powershell"
	default:
		return "sh"
	}
}

// SetEnabled 设置停用状态（Service 层持久化）。
func (r *Registry) SetEnabled(name string, enabled bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if enabled {
		delete(r.disabled, name)
	} else {
		r.disabled[name] = true
	}
}

// Get 返回单个插件。
func (r *Registry) Get(name string) (*Plugin, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.byName[name]
	return p, ok
}

// List 返回全部插件（含停用）。
func (r *Registry) List() []*Plugin {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*Plugin, 0, len(r.byName))
	for _, p := range r.byName {
		cp := *p
		cp.Enabled = !r.disabled[p.Name]
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// EnabledPlugins 返回启用的插件（注册工具用）。
func (r *Registry) EnabledPlugins() []*Plugin {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []*Plugin
	for _, p := range r.byName {
		if r.disabled[p.Name] {
			continue
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// IndexText 返回注入系统提示的插件索引。
func (r *Registry) IndexText() string {
	return r.indexText(nil, true)
}

// IndexTextForTools 只列出本轮实际可调用的插件工具；空工具集返回空索引。
func (r *Registry) IndexTextForTools(availableToolNames []string) string {
	if len(availableToolNames) == 0 {
		return ""
	}
	return r.indexText(availableToolNames, false)
}

func (r *Registry) indexText(availableToolNames []string, includeAll bool) string {
	plugins := r.EnabledPlugins()
	if len(plugins) == 0 {
		return ""
	}
	available := make(map[string]bool, len(availableToolNames))
	wildcard := includeAll
	for _, name := range availableToolNames {
		available[name] = true
		wildcard = wildcard || name == "*"
	}
	var sb strings.Builder
	sb.WriteString("## 已安装插件\n以下工具由用户安装的插件提供，按参数直接调用：\n")
	listed := false
	for _, p := range plugins {
		if !wildcard && !available[p.Name] {
			continue
		}
		listed = true
		fmt.Fprintf(&sb, "- %s：%s\n", p.Name, p.Description)
	}
	if !listed {
		return ""
	}
	return sb.String()
}
