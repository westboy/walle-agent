package skills

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeSkill(t *testing.T, dir, name, content string) {
	t.Helper()
	d := filepath.Join(dir, name)
	os.MkdirAll(d, 0o755)
	if err := os.WriteFile(filepath.Join(d, "SKILL.md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

const sampleSkill = `---
name: db-migration
description: 数据库迁移规范
triggers:
  - 迁移
  - migration
---

# 迁移规范

1. 先备份
2. 写 up/down
`

func TestBuiltinLoaded(t *testing.T) {
	r, err := New("", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"code-structure", "document-authoring", "plugin-dev", "walle-dev-skill"} {
		if _, err := r.Load(name); err != nil {
			t.Fatalf("builtin skill %q should load: %v", name, err)
		}
	}
	idx := r.Index()
	if len(idx) != 4 { // 内置技能：code-structure + document-authoring + plugin-dev + walle-dev-skill
		t.Fatalf("expected 4 builtin skills, got %d: %+v", len(idx), idx)
	}
	for _, s := range idx {
		if s.Scope != ScopeBuiltin {
			t.Fatalf("expected builtin scope: %+v", s)
		}
	}
}

func TestWalleDevSkillBuiltinGuidance(t *testing.T) {
	r, err := New("", "")
	if err != nil {
		t.Fatal(err)
	}
	var skill *Skill
	for _, candidate := range r.List() {
		if candidate.Name == "walle-dev-skill" {
			skill = candidate
			break
		}
	}
	if skill == nil {
		t.Fatal("walle-dev-skill missing from builtin skills")
	}
	if skill.Scope != ScopeBuiltin {
		t.Fatalf("walle-dev-skill scope = %q, want builtin", skill.Scope)
	}
	if wantPath := "builtin/walle-dev-skill/SKILL.md"; skill.Path != wantPath {
		t.Fatalf("walle-dev-skill path = %q, want %q", skill.Path, wantPath)
	}
	hasSlashTrigger := false
	for _, trigger := range skill.Triggers {
		if trigger == "/walle-dev-skill" {
			hasSlashTrigger = true
			break
		}
	}
	if !hasSlashTrigger {
		t.Fatalf("walle-dev-skill triggers missing /walle-dev-skill: %v", skill.Triggers)
	}
	content, err := r.Load("walle-dev-skill")
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{
		"`.rule/`",
		"First Make it Work",
		"Then Make it Right",
		"Follow Practice",
		"第一性原理",
		"PDCA",
		"Plan → Do → Check → Act",
		"原子提交",
		"一个提交只做一件事",
		"`git diff --cached`",
		"TaskCreate",
		"TaskComplete",
		"明确授权",
		"pnpm --dir frontend build",
	} {
		if !strings.Contains(content, marker) {
			t.Fatalf("walle-dev-skill content missing %q", marker)
		}
	}
	for _, unavailableTool := range []string{"crapper", "dryer", "mutator"} {
		if strings.Contains(content, unavailableTool) {
			t.Fatalf("walle-dev-skill should not depend on unavailable tool %q", unavailableTool)
		}
	}
	if strings.Contains(content, "ub-mode") {
		t.Fatal("walle-dev-skill should not retain the legacy ub-mode name")
	}
	if _, err := r.Load("ub-mode"); err == nil {
		t.Fatal("legacy ub-mode skill should not be registered")
	}
}

func TestScopeOverride(t *testing.T) {
	userDir := t.TempDir()
	projDir := t.TempDir()

	writeSkill(t, userDir, "db-migration", sampleSkill)
	// 项目级同名覆盖：改描述
	writeSkill(t, projDir, "db-migration", strings.Replace(sampleSkill, "数据库迁移规范", "项目专用迁移规范", 1))

	r, err := New(userDir, projDir)
	if err != nil {
		t.Fatal(err)
	}
	list := r.List()
	var found *Skill
	for _, s := range list {
		if s.Name == "db-migration" {
			found = s
		}
	}
	if found == nil {
		t.Fatal("db-migration not found")
	}
	if found.Scope != ScopeProject {
		t.Fatalf("project scope should win, got %s", found.Scope)
	}
	if !strings.Contains(found.Description, "项目专用") {
		t.Fatalf("project content should override: %q", found.Description)
	}
}

func TestDisableAndIndex(t *testing.T) {
	userDir := t.TempDir()
	writeSkill(t, userDir, "db-migration", sampleSkill)
	r, err := New(userDir, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Index()) != 5 { // builtin 4 + user 1
		t.Fatalf("expected 5 skills, got %d", len(r.Index()))
	}
	r.SetEnabled("db-migration", false)
	for _, s := range r.Index() {
		if s.Name == "db-migration" {
			t.Fatal("disabled skill should not appear in index")
		}
	}
	if _, err := r.Load("db-migration"); err == nil {
		t.Fatal("disabled skill should fail to load")
	}
	r.SetEnabled("db-migration", true)
	if _, err := r.Load("db-migration"); err != nil {
		t.Fatalf("re-enabled should load: %v", err)
	}
}

func TestLoadEmptyListsSkills(t *testing.T) {
	r, err := New("", "")
	if err != nil {
		t.Fatal(err)
	}
	out, err := r.Load("")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "code-structure") {
		t.Fatalf("empty name should list skills: %q", out)
	}
}

func TestRequiredToolsAreParsedAndRetainedInIndex(t *testing.T) {
	userDir := t.TempDir()
	writeSkill(t, userDir, "document-user", `---
name: document-user
description: 用户文档技能
required_tools:
  - document_render
  - file_read
---
正文
`)
	r, err := New(userDir, "")
	if err != nil {
		t.Fatal(err)
	}
	list := r.List()
	for _, skill := range list {
		if skill.Name == "document-user" && !reflect.DeepEqual(skill.RequiredTools, []string{"document_render", "file_read"}) {
			t.Fatalf("loaded required tools = %v", skill.RequiredTools)
		}
	}
	for _, summary := range r.Index() {
		if summary.Name == "document-user" && !reflect.DeepEqual(summary.RequiredTools, []string{"document_render", "file_read"}) {
			t.Fatalf("indexed required tools = %v", summary.RequiredTools)
		}
	}
}

func TestDocumentAuthoringRequiresDocumentRender(t *testing.T) {
	r, err := New("", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, summary := range r.Index() {
		if summary.Name != "document-authoring" {
			continue
		}
		if !reflect.DeepEqual(summary.RequiredTools, []string{"document_render"}) {
			t.Fatalf("required tools = %v", summary.RequiredTools)
		}
		content, err := r.Load("document-authoring")
		if err != nil {
			t.Fatal(err)
		}
		for _, marker := range []string{"DocumentIR", "WorkbookIR", "overwrite=true", "fallbackFormat"} {
			if !strings.Contains(content, marker) {
				t.Fatalf("document-authoring content missing %q", marker)
			}
		}
		return
	}
	t.Fatal("document-authoring missing from builtin index")
}

func TestRequiredToolsStayOutOfJSON(t *testing.T) {
	for _, value := range []any{
		Skill{Name: "internal", RequiredTools: []string{"document_render"}},
		Summary{Name: "internal", RequiredTools: []string{"document_render"}},
	} {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "required_tools") || strings.Contains(string(data), "RequiredTools") || strings.Contains(string(data), "document_render") {
			t.Fatalf("internal tool dependency leaked to JSON: %s", data)
		}
	}
}

func TestParseSkillInvalid(t *testing.T) {
	if _, err := parseSkill("no frontmatter", ScopeUser, "x"); err == nil {
		t.Fatal("missing name should error")
	}
}

func TestParseSkillWindowsLineEndings(t *testing.T) {
	raw := "---\r\nname: windows-skill\r\ndescription: Windows checkout\r\n---\r\n第一行\r\n第二行\r\n"
	skill, err := parseSkill(raw, ScopeUser, "windows/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if skill.Name != "windows-skill" || skill.Description != "Windows checkout" || skill.Content != "第一行\n第二行" {
		t.Fatalf("parsed skill = %+v", skill)
	}
}
