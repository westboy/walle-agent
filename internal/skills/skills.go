// Package skills 实现 Skills 技能体系：
// SKILL.md（YAML frontmatter + Markdown 指令），三级作用域
// 项目级 > 用户级 > 内置，同名时高级覆盖低级。
package skills

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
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

// StringList 兼容 Claude skill frontmatter 中既可为逗号分隔字符串、也可为 YAML 列表的字段（如 allowed-tools）。
type StringList []string

// UnmarshalYAML 同时接受标量（按逗号拆分）与序列两种写法。
func (l *StringList) UnmarshalYAML(node *yaml.Node) error {
	switch node.Kind {
	case yaml.ScalarNode:
		var raw string
		if err := node.Decode(&raw); err != nil {
			return err
		}
		out := make([]string, 0)
		for _, part := range strings.Split(raw, ",") {
			if item := strings.TrimSpace(part); item != "" {
				out = append(out, item)
			}
		}
		*l = out
		return nil
	case yaml.SequenceNode:
		var items []string
		if err := node.Decode(&items); err != nil {
			return err
		}
		out := make([]string, 0, len(items))
		for _, item := range items {
			if trimmed := strings.TrimSpace(item); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		*l = out
		return nil
	default:
		return fmt.Errorf("应为字符串或字符串列表")
	}
}

// Skill 是一个已加载的技能。
type Skill struct {
	Name          string     `yaml:"name" json:"name"`
	Description   string     `yaml:"description" json:"description"`
	Triggers      []string   `yaml:"triggers" json:"triggers"`
	RequiredTools []string   `yaml:"required_tools" json:"-"` // 内部工具依赖仅用于提示组装，不进入 Wails DTO。
	AllowedTools  StringList `yaml:"allowed-tools" json:"-"`  // Claude 标准字段，仅作兼容元数据，不参与权限授予。
	Scope         string     `yaml:"-" json:"scope"`
	Path          string     `yaml:"-" json:"path"` // builtin 为嵌入路径
	Content       string     `yaml:"-" json:"content"`
	Resources     []string   `yaml:"-" json:"resources,omitempty"` // 技能目录内除 SKILL.md 外的相对路径（正斜杠），供按需加载。
	Enabled       bool       `yaml:"-" json:"enabled"`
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
	mu         sync.RWMutex
	opMu       sync.Mutex        // 串行化导入/删除/重载，避免目录切换与半成品扫描交错
	byName     map[string]*Skill // 同名已被高级作用域覆盖
	disabled   map[string]bool   // 内存级停用（由 Service 持久化到 settings）
	userDir    string            // 用户级技能根目录（导入/删除写入位置）
	projectDir string            // 项目级技能根目录（只读加载与删除）
}

// dirs 在锁内读取技能根目录快照，避免与 Reload 并发切换目录产生数据竞争。
func (r *Registry) dirs() (string, string) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.userDir, r.projectDir
}

// New 创建注册表并加载三级作用域。
// userDir/projectDir 为空则跳过对应作用域。
func New(userDir, projectDir string) (*Registry, error) {
	r := &Registry{
		byName:     make(map[string]*Skill),
		disabled:   make(map[string]bool),
		userDir:    userDir,
		projectDir: projectDir,
	}
	// 从低到高加载，后者覆盖前者
	if err := r.loadEmbedded(); err != nil {
		return nil, err
	}
	if userDir != "" {
		cleanupStaleImports(userDir)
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

// Reload 重新扫描全部作用域，并记录用户级/项目级根目录供导入与删除使用。
func (r *Registry) Reload(userDir, projectDir string) error {
	r.opMu.Lock()
	defer r.opMu.Unlock()
	return r.reload(userDir, projectDir)
}

func (r *Registry) reload(userDir, projectDir string) error {
	r.mu.Lock()
	r.byName = make(map[string]*Skill)
	r.userDir = userDir
	r.projectDir = projectDir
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
		skill.Resources = listEmbedResources(path.Dir(p))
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
		// 跳过隐藏目录（含导入暂存目录 .import-*），避免半成品或崩溃残留被当作正式技能加载。
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		skillPath := filepath.Join(dir, e.Name(), "SKILL.md")
		data, err := os.ReadFile(skillPath)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		skill, err := parseSkill(string(data), scope, skillPath)
		if err != nil {
			return fmt.Errorf("parse %s: %w", skillPath, err)
		}
		skill.Resources = listDiskResources(filepath.Dir(skillPath))
		r.mu.Lock()
		r.byName[skill.Name] = skill // 高级作用域后加载，自然覆盖
		r.mu.Unlock()
	}
	return nil
}

// parseSkill 解析 SKILL.md：YAML frontmatter + Markdown 正文。
func parseSkill(raw, scope, path string) (*Skill, error) {
	raw = strings.TrimPrefix(raw, "\ufeff")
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
		cp.Resources = resourceListCopy(s.Resources)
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
	return FormatSkillContent(s), nil
}

// FormatSkillContent 组装技能正文；存在资源文件时追加可读资源清单，兼容 Claude skill 的 references/scripts/assets 布局。
func FormatSkillContent(s *Skill) string {
	if len(s.Resources) == 0 {
		return fmt.Sprintf("# 技能：%s\n\n%s", s.Name, s.Content)
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "# 技能：%s\n\n%s\n\n## 技能资源\n", s.Name, s.Content)
	sb.WriteString("以下文件与 SKILL.md 同目录，需要时调用 load_skill(name=\"" + s.Name + "\", file=\"相对路径\") 读取：\n")
	for _, rel := range s.Resources {
		sb.WriteString("- " + rel + "\n")
	}
	return strings.TrimRight(sb.String(), "\n")
}

// LoadFile 读取技能目录内的资源文件（相对技能目录的路径），限制大小并只返回 UTF-8 文本。
func (r *Registry) LoadFile(name, rel string) (string, error) {
	r.mu.RLock()
	s, ok := r.byName[name]
	disabled := r.disabled[name]
	r.mu.RUnlock()
	if !ok {
		return "", fmt.Errorf("技能 %q 不存在", name)
	}
	if disabled {
		return "", fmt.Errorf("技能 %q 已停用", name)
	}
	clean, err := cleanResourcePath(rel)
	if err != nil {
		return "", err
	}
	var data []byte
	if s.Scope == ScopeBuiltin {
		base := path.Dir(s.Path)
		data, err = readEmbedFile(path.Join(base, clean), maxSkillResourceReadBytes)
	} else {
		data, err = readDiskResource(filepath.Dir(s.Path), clean, maxSkillResourceReadBytes)
	}
	if err != nil {
		return "", err
	}
	if !isUTF8Text(data) {
		return "", errors.New("该技能资源不是 UTF-8 文本，无法直接读取")
	}
	return fmt.Sprintf("# 技能资源：%s/%s\n\n%s", s.Name, clean, strings.TrimRight(string(data), "\n")), nil
}
