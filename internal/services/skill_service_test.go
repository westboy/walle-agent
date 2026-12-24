package services

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"walle-agent/internal/skills"
	"walle-agent/internal/storage"
)

func buildServiceSkillZip(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	files := map[string]string{
		"svc-demo/SKILL.md":        "---\nname: svc-demo\ndescription: 服务导入演示\nallowed-tools: Read, Grep\n---\n正文\n",
		"svc-demo/references/a.md": "# A\n内容",
	}
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(content))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestSkillServiceImportAndDelete(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	settings := storage.NewSettingsRepo(db)
	userDir := filepath.Join(t.TempDir(), "skills")
	reg, err := skills.New(userDir, "")
	if err != nil {
		t.Fatal(err)
	}
	svc := NewSkillService(reg, settings)

	dto, err := svc.ImportSkill("svc-demo.zip", base64.StdEncoding.EncodeToString(buildServiceSkillZip(t)))
	if err != nil {
		t.Fatalf("import skill: %v", err)
	}
	if dto.Name != "svc-demo" || dto.Scope != skills.ScopeUser || !dto.Enabled || len(dto.Resources) != 1 || dto.Resources[0] != "references/a.md" {
		t.Fatalf("imported dto = %+v", dto)
	}

	// 停用后删除再使用同名重新导入：停用状态必须被清理，避免新技能被旧设置禁用。
	if err := svc.SetEnabled("svc-demo", false); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteSkill("svc-demo"); err != nil {
		t.Fatalf("delete skill: %v", err)
	}
	md := "---\nname: svc-demo\ndescription: 重新导入\n---\n新正文\n"
	dto, err = svc.ImportSkill("SKILL.md", base64.StdEncoding.EncodeToString([]byte(md)))
	if err != nil || !dto.Enabled {
		t.Fatalf("re-import after delete = %+v err=%v", dto, err)
	}
	if err := svc.ApplyPersistedState(); err != nil {
		t.Fatal(err)
	}
	list, err := svc.ListSkills()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range list {
		if item.Name == "svc-demo" {
			found = true
			if !item.Enabled {
				t.Fatal("re-imported skill should stay enabled after ApplyPersistedState")
			}
		}
	}
	if !found {
		t.Fatal("re-imported skill missing from list")
	}

	if err := svc.DeleteSkill("code-structure"); !errors.Is(err, skills.ErrBuiltinSkillReadOnly) {
		t.Fatalf("delete builtin err = %v", err)
	}
	if _, err := svc.ImportSkill("bad.zip", "!!!"); err == nil {
		t.Fatal("invalid base64 should fail")
	}
	if _, err := svc.ImportSkill("skill.txt", base64.StdEncoding.EncodeToString([]byte("x"))); err == nil {
		t.Fatal("unsupported extension should fail")
	}
	if _, err := svc.ImportSkill("../evil.zip", base64.StdEncoding.EncodeToString([]byte("x"))); err == nil || !strings.Contains(err.Error(), "文件名无效") {
		t.Fatalf("invalid filename err = %v", err)
	}
	oversized := base64.StdEncoding.EncodeToString(make([]byte, skills.MaxImportBytes+1))
	if _, err := svc.ImportSkill("big.zip", oversized); err == nil || !strings.Contains(err.Error(), "8 MiB") {
		t.Fatalf("oversized import err = %v", err)
	}
}
