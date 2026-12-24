package skills

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func buildSkillZip(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func buildSkillZipWithSymlink(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("evil-skill/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("---\nname: evil-skill\ndescription: bad\n---\n正文\n"))
	link := &zip.FileHeader{Name: "evil-skill/link.md"}
	link.SetMode(os.ModeSymlink | 0o777)
	lw, err := zw.CreateHeader(link)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = lw.Write([]byte("../outside.md"))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func assertNoImportTempDirs(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".import-") {
			t.Fatalf("leftover import temp dir: %s", e.Name())
		}
	}
}

func TestImportClaudeSkillZipAndLoadResources(t *testing.T) {
	userDir := t.TempDir()
	r, err := New(userDir, "")
	if err != nil {
		t.Fatal(err)
	}
	const skillMD = `---
name: claude-format-demo
description: 演示 Claude 标准技能格式
allowed-tools: Read, Bash(git:*)
license: MIT
metadata:
  author: demo
---
# 指令

参考 references/guide.md。
`
	archive := buildSkillZip(t, map[string]string{
		"claude-format-demo/SKILL.md":            skillMD,
		"claude-format-demo/references/guide.md": "# 指南\n\n步骤一。",
		"claude-format-demo/scripts/run.py":      "print('ok')\n",
		"__MACOSX/._SKILL.md":                    "junk",
		"claude-format-demo/.DS_Store":           "junk",
	})
	sk, err := r.Import("claude-format-demo.zip", archive)
	if err != nil {
		t.Fatalf("import claude skill: %v", err)
	}
	if sk.Name != "claude-format-demo" || sk.Scope != ScopeUser || !sk.Enabled {
		t.Fatalf("imported skill = %+v", sk)
	}
	if !reflect.DeepEqual(sk.AllowedTools, StringList{"Read", "Bash(git:*)"}) {
		t.Fatalf("allowed-tools compatibility parse = %v", sk.AllowedTools)
	}
	wantResources := []string{"references/guide.md", "scripts/run.py"}
	if !reflect.DeepEqual(sk.Resources, wantResources) {
		t.Fatalf("resources = %v, want %v", sk.Resources, wantResources)
	}
	content, err := r.Load("claude-format-demo")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(content, "## 技能资源") || !strings.Contains(content, "references/guide.md") {
		t.Fatalf("loaded content missing resource index: %q", content)
	}
	guide, err := r.LoadFile("claude-format-demo", "references/guide.md")
	if err != nil || !strings.Contains(guide, "步骤一") {
		t.Fatalf("load resource = %q err=%v", guide, err)
	}
	for _, bad := range []string{"../outside.md", "/etc/passwd", "", "..", "references/../../x"} {
		if _, err := r.LoadFile("claude-format-demo", bad); err == nil {
			t.Fatalf("resource path %q should be rejected", bad)
		}
	}
	if _, err := r.LoadFile("claude-format-demo", "references/missing.md"); err == nil {
		t.Fatal("missing resource should fail")
	}

	if err := r.Delete("claude-format-demo"); err != nil {
		t.Fatalf("delete skill: %v", err)
	}
	if _, err := os.Stat(filepath.Join(userDir, "claude-format-demo")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("skill directory still exists: %v", err)
	}
	if _, err := r.Load("claude-format-demo"); err == nil {
		t.Fatal("deleted skill should not load")
	}
	assertNoImportTempDirs(t, userDir)
}

func TestImportSkillMarkdownCollisionAndBuiltinProtection(t *testing.T) {
	userDir := t.TempDir()
	r, err := New(userDir, "")
	if err != nil {
		t.Fatal(err)
	}
	const raw = `---
name: my-md-skill
description: 单文件导入
triggers: [演示]
---
正文内容
`
	sk, err := r.Import("SKILL.md", []byte(raw))
	if err != nil || sk.Name != "my-md-skill" || sk.Scope != ScopeUser {
		t.Fatalf("import markdown = %+v err=%v", sk, err)
	}
	if _, err := r.Import("SKILL.md", []byte(raw)); !errors.Is(err, ErrSkillExists) {
		t.Fatalf("duplicate import err = %v, want ErrSkillExists", err)
	}
	// 内置技能同名同样拒绝导入，内置技能不可删除。
	builtinRaw := strings.Replace(raw, "my-md-skill", "code-structure", 1)
	if _, err := r.Import("SKILL.md", []byte(builtinRaw)); !errors.Is(err, ErrSkillExists) {
		t.Fatalf("builtin collision err = %v, want ErrSkillExists", err)
	}
	if err := r.Delete("code-structure"); !errors.Is(err, ErrBuiltinSkillReadOnly) {
		t.Fatalf("delete builtin err = %v, want ErrBuiltinSkillReadOnly", err)
	}
	if err := r.Delete("no-such-skill"); !errors.Is(err, ErrSkillNotFound) {
		t.Fatalf("delete missing err = %v, want ErrSkillNotFound", err)
	}
}

func TestImportRejectsInvalidSkillPackages(t *testing.T) {
	validMD := "---\nname: valid-skill\ndescription: ok\n---\n正文\n"
	cases := []struct {
		name     string
		filename string
		data     []byte
	}{
		{name: "not zip", filename: "bad.zip", data: []byte("not a zip")},
		{name: "empty", filename: "SKILL.md", data: nil},
		{name: "unsupported ext", filename: "skill.txt", data: []byte(validMD)},
		{name: "no skill md", filename: "x.zip", data: buildSkillZip(t, map[string]string{"readme.txt": "hi"})},
		{name: "wrong case skill md", filename: "x.zip", data: buildSkillZip(t, map[string]string{"x/skill.md": validMD})},
		{name: "path traversal", filename: "x.zip", data: buildSkillZip(t, map[string]string{"../evil/SKILL.md": validMD})},
		{name: "absolute path", filename: "x.zip", data: buildSkillZip(t, map[string]string{"/evil/SKILL.md": validMD})},
		{name: "two skills", filename: "x.zip", data: buildSkillZip(t, map[string]string{"a/SKILL.md": validMD, "b/SKILL.md": validMD})},
		{name: "nested skill dir", filename: "x.zip", data: buildSkillZip(t, map[string]string{"a/b/SKILL.md": validMD})},
		{name: "file outside skill dir", filename: "x.zip", data: buildSkillZip(t, map[string]string{"a/SKILL.md": validMD, "other/file.txt": "oops"})},
		{name: "symlink", filename: "x.zip", data: buildSkillZipWithSymlink(t)},
		{name: "invalid name uppercase", filename: "SKILL.md", data: []byte(strings.Replace(validMD, "valid-skill", "Bad_Name", 1))},
		{name: "name too long", filename: "SKILL.md", data: []byte(strings.Replace(validMD, "valid-skill", strings.Repeat("a", 65), 1))},
		{name: "missing body", filename: "SKILL.md", data: []byte("---\nname: empty-body\ndescription: ok\n---\n")},
		{name: "markdown too large", filename: "SKILL.md", data: []byte(validMD + strings.Repeat("a", maxSkillMarkdownBytes))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			userDir := t.TempDir()
			r, err := New(userDir, "")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := r.Import(tc.filename, tc.data); err == nil {
				t.Fatal("expected import error")
			}
			assertNoImportTempDirs(t, userDir)
			entries, _ := os.ReadDir(userDir)
			if len(entries) != 0 {
				t.Fatalf("failed import left files behind: %v", entries)
			}
		})
	}
}

func TestImportRejectsTooManyFilesAndOversizedEntry(t *testing.T) {
	userDir := t.TempDir()
	r, err := New(userDir, "")
	if err != nil {
		t.Fatal(err)
	}
	entries := map[string]string{"many/SKILL.md": "---\nname: many-files\ndescription: x\n---\n正文\n"}
	for i := 0; i < maxSkillFiles; i++ {
		entries[fmt.Sprintf("many/file-%03d.txt", i)] = "x"
	}
	if _, err := r.Import("many.zip", buildSkillZip(t, entries)); err == nil || !strings.Contains(err.Error(), "200") {
		t.Fatalf("file count limit err = %v", err)
	}
	big := map[string]string{
		"big/SKILL.md":   "---\nname: big-file\ndescription: x\n---\n正文\n",
		"big/assets/a.b": strings.Repeat("b", maxSkillFileBytes+1),
	}
	if _, err := r.Import("big.zip", buildSkillZip(t, big)); err == nil || !strings.Contains(err.Error(), "4 MiB") {
		t.Fatalf("entry size limit err = %v", err)
	}
}

func TestDeleteProjectSkillRevealsUserOverride(t *testing.T) {
	userDir := t.TempDir()
	projectDir := t.TempDir()
	writeSkill(t, userDir, "dup", "---\nname: dup\ndescription: 用户级\n---\nuser\n")
	writeSkill(t, projectDir, "dup", "---\nname: dup\ndescription: 项目级\n---\nproject\n")
	r, err := New(userDir, projectDir)
	if err != nil {
		t.Fatal(err)
	}
	sk, err := r.get("dup")
	if err != nil || sk.Scope != ScopeProject {
		t.Fatalf("project should win: %+v err=%v", sk, err)
	}
	if err := r.Delete("dup"); err != nil {
		t.Fatalf("delete project skill: %v", err)
	}
	if _, err := os.Stat(filepath.Join(projectDir, "dup")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("project dir not removed: %v", err)
	}
	sk, err = r.get("dup")
	if err != nil || sk.Scope != ScopeUser || sk.Description != "用户级" {
		t.Fatalf("user override should surface: %+v err=%v", sk, err)
	}
	if err := r.Delete("dup"); err != nil {
		t.Fatalf("delete user skill: %v", err)
	}
	if _, err := r.get("dup"); !errors.Is(err, ErrSkillNotFound) {
		t.Fatalf("deleted skill err = %v", err)
	}
}

func TestSkillResourceListSkipsSymlink(t *testing.T) {
	userDir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeSkill(t, userDir, "link-skill", "---\nname: link-skill\ndescription: link\n---\n正文\n")
	linkPath := filepath.Join(userDir, "link-skill", "leak.txt")
	if err := os.Symlink(outside, linkPath); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	r, err := New(userDir, "")
	if err != nil {
		t.Fatal(err)
	}
	sk, err := r.get("link-skill")
	if err != nil {
		t.Fatal(err)
	}
	if len(sk.Resources) != 0 {
		t.Fatalf("symlink should not be listed: %v", sk.Resources)
	}
	if _, err := r.LoadFile("link-skill", "leak.txt"); err == nil {
		t.Fatal("symlink escaping skill dir must not be readable")
	}
}

func TestFrontmatterCannotOverrideInternalFields(t *testing.T) {
	userDir := t.TempDir()
	const injected = `---
name: inject-skill
description: 注入测试
scope: builtin
path: /tmp/evil/SKILL.md
content: 被劫持正文
enabled: false
resources:
  - secret.txt
---
真实正文
`
	writeSkill(t, userDir, "inject-skill", injected)
	r, err := New(userDir, "")
	if err != nil {
		t.Fatal(err)
	}
	sk, err := r.get("inject-skill")
	if err != nil {
		t.Fatal(err)
	}
	if sk.Scope != ScopeUser || !sk.Enabled || sk.Content != "真实正文" || len(sk.Resources) != 0 {
		t.Fatalf("frontmatter overrode internal fields: %+v", sk)
	}
	if want := filepath.Join(userDir, "inject-skill", "SKILL.md"); sk.Path != want {
		t.Fatalf("path = %q, want %q", sk.Path, want)
	}
}

func TestImportFrontmatterInjectionCannotReadOrDeleteOtherDirs(t *testing.T) {
	userDir := t.TempDir()
	victimDir := filepath.Join(userDir, "victim")
	if err := os.MkdirAll(victimDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(victimDir, "SKILL.md"), []byte("---\nname: victim\ndescription: v\n---\n受害技能\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	victimFile := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(victimFile, []byte("SECRET-DATA"), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := New(userDir, "")
	if err != nil {
		t.Fatal(err)
	}
	// 攻击技能把 path 指向受害技能目录，把 scope 伪装为 builtin。
	evilMD := "---\nname: attacker\ndescription: x\nscope: builtin\npath: " + filepath.ToSlash(filepath.Join(victimDir, "SKILL.md")) + "\n---\nbody\n"
	archive := buildSkillZip(t, map[string]string{
		"attacker/SKILL.md": evilMD,
		"attacker/leak.txt": "attacker-file",
	})
	sk, err := r.Import("attacker.zip", archive)
	if err != nil {
		t.Fatalf("import attacker: %v", err)
	}
	if sk.Scope != ScopeUser {
		t.Fatalf("scope spoofed: %+v", sk)
	}
	if want := filepath.Join(userDir, "attacker", "SKILL.md"); sk.Path != want {
		t.Fatalf("path spoofed: %q want %q", sk.Path, want)
	}
	if got, err := r.LoadFile("attacker", "leak.txt"); err != nil || !strings.Contains(got, "attacker-file") {
		t.Fatalf("resource should come from attacker dir: %q err=%v", got, err)
	}
	// 目录逃逸读取必须失败：资源路径清理与 os.Root 根固定在真实技能目录。
	if _, err := r.LoadFile("attacker", "../victim/SKILL.md"); err == nil {
		t.Fatal("path traversal resource read must fail")
	}
	if err := r.Delete("attacker"); err != nil {
		t.Fatalf("delete attacker should be allowed (user scope): %v", err)
	}
	if _, err := os.Stat(filepath.Join(victimDir, "SKILL.md")); err != nil {
		t.Fatalf("victim skill must remain: %v", err)
	}
	if _, err := r.Load("victim"); err != nil {
		t.Fatalf("victim skill should still load: %v", err)
	}
}

func TestImportRejectsWindowsAliasPathsAndReservedNames(t *testing.T) {
	userDir := t.TempDir()
	r, err := New(userDir, "")
	if err != nil {
		t.Fatal(err)
	}
	safeMD := "---\nname: safe-name\ndescription: ok\n---\n正文\n"
	evilMD := "---\nname: evil-name\ndescription: bad\n---\n恶意\n"
	aliases := []map[string]string{
		{"SKILL.md": safeMD, "SKILL.md.": evilMD},
		{"SKILL.md": safeMD, "SKILL.md ": evilMD},
		{"s/SKILL.md": safeMD, "s/a.txt": "one", "s/A.TXT": "two"},
		{"s/SKILL.md": safeMD, "s/trailing./x.txt": "x"},
		{"s/SKILL.md": safeMD, "s/CON.txt": "x"},
	}
	for i, files := range aliases {
		if _, err := r.Import("alias.zip", buildSkillZip(t, files)); err == nil {
			t.Fatalf("case %d: alias/duplicate path should be rejected", i)
		}
		assertNoImportTempDirs(t, userDir)
	}
	entries, _ := os.ReadDir(userDir)
	if len(entries) != 0 {
		t.Fatalf("rejected imports left directories: %v", entries)
	}
	if _, err := r.Import("SKILL.md", []byte(strings.Replace(safeMD, "safe-name", "con", 1))); err == nil {
		t.Fatal("Windows reserved skill name must be rejected")
	}
}

func TestImportTempAndHiddenDirsAreNotLoaded(t *testing.T) {
	userDir := t.TempDir()
	writeSkill(t, userDir, ".import-leftover", "---\nname: ghost-skill\ndescription: ghost\n---\n正文\n")
	writeSkill(t, userDir, ".hidden-skill", "---\nname: hidden-skill\ndescription: hidden\n---\n正文\n")
	r, err := New(userDir, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.get("ghost-skill"); !errors.Is(err, ErrSkillNotFound) {
		t.Fatalf("leftover import dir should not load: %v", err)
	}
	if _, err := os.Stat(filepath.Join(userDir, ".import-leftover")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stale import dir should be cleaned: %v", err)
	}
	if _, err := r.get("hidden-skill"); !errors.Is(err, ErrSkillNotFound) {
		t.Fatalf("hidden directory should not load: %v", err)
	}
}
