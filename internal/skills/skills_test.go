package skills

import (
	"os"
	"path/filepath"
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
	if _, err := r.Load("code-structure"); err != nil {
		t.Fatalf("builtin skill should load: %v", err)
	}
	idx := r.Index()
	if len(idx) != 2 { // 内置技能：code-structure + plugin-dev
		t.Fatalf("expected 2 builtin skills, got %d: %+v", len(idx), idx)
	}
	for _, s := range idx {
		if s.Scope != ScopeBuiltin {
			t.Fatalf("expected builtin scope: %+v", s)
		}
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
	if len(r.Index()) != 3 { // builtin 2 + user 1
		t.Fatalf("expected 3 skills, got %d", len(r.Index()))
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
