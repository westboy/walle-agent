// Package plan 实现计划版本准入、只读边界、工作区基线和实施配置快照。
package plan

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"
)

// ReadOnlyTools 是计划生成、细化和重新规划允许的固定只读能力。
var ReadOnlyTools = []string{"file_read", "dir_list", "grep", "project_map"}

// ErrUnansweredQuestions 表示必须先细化当前版本，不能预留实施 Run。
var ErrUnansweredQuestions = errors.New("计划仍有待回答的问题，请先补充信息并生成新版本")

// StructuredPlan 是模型必须返回的固定计划结构。
type StructuredPlan struct {
	Goal         string           `json:"goal"`
	Dependencies []string         `json:"dependencies"`
	WritePaths   []string         `json:"writePaths"`
	Renames      []Rename         `json:"renames,omitempty"`
	Steps        []Step           `json:"steps"`
	Validations  []ValidationItem `json:"validations"`
	Questions    []string         `json:"questions,omitempty"`
	Suggestions  []string         `json:"suggestions,omitempty"`
}

// Step 是一个有序实施步骤。
type Step struct {
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
}

// ValidationItem 是计划版本内稳定的验证项。
type ValidationItem struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Action   string `json:"action"`
	Expected string `json:"expected"`
}

// Rename 描述计划中的重命名端点。
type Rename struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Decode 使用严格 JSON 解码并执行领域校验。
func Decode(data []byte) (*StructuredPlan, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var result StructuredPlan
	if err := decoder.Decode(&result); err != nil {
		return nil, fmt.Errorf("decode structured plan: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("structured plan contains multiple JSON values")
		}
		return nil, fmt.Errorf("decode structured plan trailer: %w", err)
	}
	if err := result.Validate(); err != nil {
		return nil, err
	}
	return &result, nil
}

// Validate 规范化并校验计划结构。
func (p *StructuredPlan) Validate() error {
	if p == nil {
		return fmt.Errorf("structured plan is required")
	}
	p.Goal = strings.TrimSpace(p.Goal)
	if p.Goal == "" {
		return fmt.Errorf("plan goal is required")
	}
	if err := p.normalizeScope(); err != nil {
		return err
	}
	if err := p.normalizeSteps(); err != nil {
		return err
	}
	if err := p.normalizeValidations(); err != nil {
		return err
	}
	p.Questions = nonEmptyLines(p.Questions)
	p.Suggestions = nonEmptyLines(p.Suggestions)
	return nil
}

func (p *StructuredPlan) normalizeScope() error {
	var err error
	if p.Dependencies, err = normalizePaths(p.Dependencies, "dependency"); err != nil {
		return err
	}
	if p.WritePaths, err = normalizePaths(p.WritePaths, "write path"); err != nil {
		return err
	}
	if len(p.WritePaths) == 0 {
		return fmt.Errorf("at least one write path is required")
	}
	for i := range p.Renames {
		if p.Renames[i].From, err = normalizePath(p.Renames[i].From); err != nil {
			return fmt.Errorf("rename source: %w", err)
		}
		if p.Renames[i].To, err = normalizePath(p.Renames[i].To); err != nil {
			return fmt.Errorf("rename target: %w", err)
		}
		if p.Renames[i].From == p.Renames[i].To {
			return fmt.Errorf("rename source and target must differ")
		}
	}
	return nil
}

func (p *StructuredPlan) normalizeSteps() error {
	if len(p.Steps) == 0 {
		return fmt.Errorf("at least one implementation step is required")
	}
	for i := range p.Steps {
		p.Steps[i].Title = strings.TrimSpace(p.Steps[i].Title)
		p.Steps[i].Description = strings.TrimSpace(p.Steps[i].Description)
		if p.Steps[i].Title == "" {
			return fmt.Errorf("step %d title is required", i+1)
		}
	}
	return nil
}

func (p *StructuredPlan) normalizeValidations() error {
	if len(p.Validations) == 0 {
		return fmt.Errorf("at least one validation item is required")
	}
	seenIDs := make(map[string]struct{}, len(p.Validations))
	for i := range p.Validations {
		item := &p.Validations[i]
		item.ID = strings.TrimSpace(item.ID)
		item.Name = strings.TrimSpace(item.Name)
		item.Action = strings.TrimSpace(item.Action)
		item.Expected = strings.TrimSpace(item.Expected)
		if item.ID == "" || item.Name == "" || item.Action == "" || item.Expected == "" {
			return fmt.Errorf("validation %d is incomplete", i+1)
		}
		if _, exists := seenIDs[item.ID]; exists {
			return fmt.Errorf("duplicate validation ID %q", item.ID)
		}
		seenIDs[item.ID] = struct{}{}
	}
	return nil
}

func nonEmptyLines(lines []string) []string {
	out := lines[:0]
	for _, line := range lines {
		if text := strings.TrimSpace(line); text != "" {
			out = append(out, text)
		}
	}
	return out
}

// CheckImplementation 阻止仍需用户作出决定的版本进入实施。
func (p *StructuredPlan) CheckImplementation() error {
	if len(p.Questions) > 0 {
		return ErrUnansweredQuestions
	}
	return nil
}

// RelevantPaths 返回去重后的依赖、拟改和重命名路径。
func (p *StructuredPlan) RelevantPaths() []string {
	seen := make(map[string]struct{})
	add := func(value string) {
		if value != "" {
			seen[value] = struct{}{}
		}
	}
	for _, value := range p.Dependencies {
		add(value)
	}
	for _, value := range p.WritePaths {
		add(value)
	}
	for _, rename := range p.Renames {
		add(rename.From)
		add(rename.To)
	}
	out := make([]string, 0, len(seen))
	for value := range seen {
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

// Body 生成计划卡和持久版本使用的 Markdown 正文。
func (p *StructuredPlan) Body() string {
	var b strings.Builder
	b.WriteString("## 目标\n\n")
	b.WriteString(p.Goal)
	b.WriteString("\n\n## 拟改范围\n\n")
	for _, value := range p.WritePaths {
		fmt.Fprintf(&b, "- `%s`\n", value)
	}
	if len(p.Renames) > 0 {
		b.WriteString("\n## 重命名\n\n")
		for _, rename := range p.Renames {
			fmt.Fprintf(&b, "- `%s` → `%s`\n", rename.From, rename.To)
		}
	}
	b.WriteString("\n## 实施步骤\n\n")
	for i, step := range p.Steps {
		fmt.Fprintf(&b, "%d. %s\n", i+1, step.Title)
		if step.Description != "" {
			fmt.Fprintf(&b, "   %s\n", step.Description)
		}
	}
	b.WriteString("\n## 验证方式\n\n")
	for _, item := range p.Validations {
		fmt.Fprintf(&b, "- **%s**（`%s`）：%s；预期：%s\n", item.Name, item.ID, item.Action, item.Expected)
	}
	writePlanList(&b, "待补充", p.Questions)
	writePlanList(&b, "可选建议", p.Suggestions)
	return strings.TrimSpace(b.String())
}

func writePlanList(b *strings.Builder, title string, items []string) {
	if len(items) == 0 {
		return
	}
	fmt.Fprintf(b, "\n## %s\n\n", title)
	for _, item := range items {
		fmt.Fprintf(b, "- %s\n", item)
	}
}

// CanRefine 判断当前持久状态是否允许创建新的细化版本。
func CanRefine(status string) bool {
	switch status {
	case "awaiting", "needs_update", "interrupted":
		return true
	default:
		return false
	}
}

// GenerationFailureStatus 区分生成失败、用户取消与应用停机。
func GenerationFailureStatus(resultStatus string, stopping bool) string {
	if stopping || resultStatus == "cancelled" {
		return "interrupted"
	}
	return "needs_update"
}

// ImplementationStatus 将实施 Run 的终态映射为计划链状态。
func ImplementationStatus(runStatus string) string {
	switch runStatus {
	case "done":
		return "done"
	case "cancelled":
		return "cancelled"
	default:
		return "needs_update"
	}
}

// ReadOnlyWhitelist 将请求能力收窄到固定只读集合，支持 "*" 与后缀通配。
func ReadOnlyWhitelist(requested []string) []string {
	if len(requested) == 0 {
		return nil
	}
	selected := make(map[string]struct{})
	for _, pattern := range requested {
		if pattern == "*" {
			for _, name := range ReadOnlyTools {
				selected[name] = struct{}{}
			}
			continue
		}
		if strings.HasSuffix(pattern, "*") {
			prefix := strings.TrimSuffix(pattern, "*")
			for _, name := range ReadOnlyTools {
				if strings.HasPrefix(name, prefix) {
					selected[name] = struct{}{}
				}
			}
			continue
		}
		for _, name := range ReadOnlyTools {
			if pattern == name {
				selected[name] = struct{}{}
			}
		}
	}
	out := make([]string, 0, len(selected))
	for _, name := range ReadOnlyTools {
		if _, ok := selected[name]; ok {
			out = append(out, name)
		}
	}
	return out
}

func normalizePaths(values []string, label string) ([]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		normalized, err := normalizePath(value)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", label, err)
		}
		if _, exists := seen[normalized]; exists {
			return nil, fmt.Errorf("duplicate %s %q", label, normalized)
		}
		seen[normalized] = struct{}{}
		out = append(out, normalized)
	}
	return out, nil
}

func normalizePath(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("path is required")
	}
	if strings.ContainsRune(value, '\x00') {
		return "", fmt.Errorf("path contains NUL")
	}
	value = strings.ReplaceAll(value, "\\", "/")
	if strings.HasPrefix(value, "/") || strings.HasPrefix(value, "//") || len(value) >= 3 && value[1] == ':' {
		return "", fmt.Errorf("path %q must be workspace-relative", value)
	}
	cleaned := path.Clean(value)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("path %q escapes the workspace", value)
	}
	return cleaned, nil
}
