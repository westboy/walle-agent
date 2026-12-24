// Package skills 实现 Skills 技能体系：
// SKILL.md（YAML frontmatter + Markdown 指令），三级作用域
// 项目级 > 用户级 > 内置，同名时高级覆盖低级。
package skills

import (
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

//go:embed all:builtin
var builtinFS embed.FS

// 作用域（优先级从低到高）。
const (
	ScopeBuiltin = "builtin"
	ScopeUser    = "user"
	ScopeProject = "project"
)

// Skill 是一个已加载的技能。
type Skill struct {
	Name          string   `yaml:"name" json:"name"`
	Description   string   `yaml:"description" json:"description"`
	Triggers      []string `yaml:"triggers" json:"triggers"`
	RequiredTools []string `yaml:"required_tools" json:"-"` // 内部工具依赖仅用于提示组装，不进入 Wails DTO。
	Scope         string   `json:"scope"`
	Path          string   `json:"path"` // builtin 为嵌入路径
	Content       string   `json:"content"`
	Enabled       bool     `json:"enabled"`
}

// Summary 是注入系统提示的索引项。
type Summary struct {
	Name          string   `json:"name"`
	Description   string   `json:"description"`
	RequiredTools []string `yaml:"required_tools" json:"-"`
	Scope         string   `json:"scope"`
}

// Registry 技能注册表。
type Registry struct {
	mu       sync.RWMutex
	byName   map[string]*Skill // 同名已被高级作用域覆盖
	disabled map[string]bool   // 内存级停用（由 Service 持久化到 settings）
}

// New 创建注册表并加载三级作用域。
// userDir/projectDir 为空则跳过对应作用域。
func New(userDir, projectDir string) (*Registry, error) {
	r := &Registry{
		byName:   make(map[string]*Skill),
		disabled: make(map[string]bool),
	}
	// 从低到高加载，后者覆盖前者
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

// Reload 重新扫描全部作用域。
func (r *Registry) Reload(userDir, projectDir string) error {
	r.mu.Lock()
	r.byName = make(map[string]*Skill)
	r.mu.Unlock()
	if err := r.loadEmbedded(); err != nil {
		return err
	}
	if userDir != "" {
		if err := r.loadDir(userDir, ScopeUser); err != nil {
			return err
		}
	}
	if projectDir != "" {
		if err := r.loadDir(projectDir, ScopeProject); err != nil {
			return err
		}
	}
	return nil
}

func (r *Registry) loadEmbedded() error {
	return fs.WalkDir(builtinFS, "builtin", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Base(p) != "SKILL.md" {
			return err
		}
		data, err := builtinFS.ReadFile(p)
		if err != nil {
			return err
		}
		skill, err := parseSkill(string(data), ScopeBuiltin, p)
		if err != nil {
			return fmt.Errorf("parse %s: %w", p, err)
		}
		r.mu.Lock()
		r.byName[skill.Name] = skill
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
		path := filepath.Join(dir, e.Name(), "SKILL.md")
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		skill, err := parseSkill(string(data), scope, path)
		if err != nil {
			return fmt.Errorf("parse %s: %w", path, err)
		}
		r.mu.Lock()
		r.byName[skill.Name] = skill // 高级作用域后加载，自然覆盖
		r.mu.Unlock()
	}
	return nil
}

// parseSkill 解析 SKILL.md：YAML frontmatter + Markdown 正文。
func parseSkill(raw, scope, path string) (*Skill, error) {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	s := &Skill{Scope: scope, Path: path, Enabled: true}
	body := raw
	if strings.HasPrefix(raw, "---\n") {
		end := strings.Index(raw[4:], "\n---\n")
		if end >= 0 {
			front := raw[4 : 4+end]
			body = raw[4+end+5:]
			if err := yaml.Unmarshal([]byte(front), s); err != nil {
				return nil, fmt.Errorf("yaml frontmatter: %w", err)
			}
		}
	}
	if s.Name == "" {
		return nil, fmt.Errorf("skill missing name in frontmatter")
	}
	s.Content = strings.TrimSpace(body)
	return s, nil
}

// SetEnabled 设置技能停用状态（Service 层负责持久化）。
func (r *Registry) SetEnabled(name string, enabled bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if enabled {
		delete(r.disabled, name)
	} else {
		r.disabled[name] = true
	}
}

// Index 返回启用技能的索引（注入系统提示用）。
func (r *Registry) Index() []Summary {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Summary, 0, len(r.byName))
	for name, s := range r.byName {
		if r.disabled[name] {
			continue
		}
		out = append(out, Summary{Name: s.Name, Description: s.Description, RequiredTools: append([]string(nil), s.RequiredTools...), Scope: s.Scope})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// List 返回全部技能（含停用），供管理页展示。
func (r *Registry) List() []*Skill {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*Skill, 0, len(r.byName))
	for _, s := range r.byName {
		cp := *s
		cp.Enabled = !r.disabled[s.Name]
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Load 返回技能全文；名称为空时返回可用列表文本。
func (r *Registry) Load(name string) (string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if name == "" {
		var sb strings.Builder
		sb.WriteString("可用技能：\n")
		for _, s := range r.byName {
			if r.disabled[s.Name] {
				continue
			}
			fmt.Fprintf(&sb, "- %s（%s）：%s\n", s.Name, s.Scope, s.Description)
		}
		return sb.String(), nil
	}
	s, ok := r.byName[name]
	if !ok {
		return "", fmt.Errorf("技能 %q 不存在", name)
	}
	if r.disabled[name] {
		return "", fmt.Errorf("技能 %q 已停用", name)
	}
	return fmt.Sprintf("# 技能：%s\n\n%s", s.Name, s.Content), nil
}
