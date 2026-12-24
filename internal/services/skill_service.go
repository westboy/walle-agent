package services

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"unicode/utf8"

	"walle-agent/internal/lifecycle"
	"walle-agent/internal/skills"
	"walle-agent/internal/storage"
)

// SkillDTO 返回给前端的技能信息。
type SkillDTO struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Triggers    []string `json:"triggers"`
	Scope       string   `json:"scope"`
	Enabled     bool     `json:"enabled"`
	Path        string   `json:"path"`
	Content     string   `json:"content,omitempty"`
	Resources   []string `json:"resources,omitempty"`
}

// SkillService 技能管理 API。
type SkillService struct {
	reg       *skills.Registry
	settings  *storage.SettingsRepo
	lifecycle *lifecycle.Manager
}

// NewSkillService 创建 SkillService。
func NewSkillService(reg *skills.Registry, settings *storage.SettingsRepo, managers ...*lifecycle.Manager) *SkillService {
	var manager *lifecycle.Manager
	if len(managers) > 0 {
		manager = managers[0]
	}
	return &SkillService{reg: reg, settings: settings, lifecycle: manager}
}

func skillDTO(sk *skills.Skill) SkillDTO {
	return SkillDTO{
		Name: sk.Name, Description: sk.Description, Triggers: sk.Triggers,
		Scope: sk.Scope, Enabled: sk.Enabled, Path: sk.Path, Resources: sk.Resources,
	}
}

// ListSkills 返回全部技能（含停用）。
func (s *SkillService) ListSkills() ([]SkillDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	list := s.reg.List()
	out := make([]SkillDTO, 0, len(list))
	for _, sk := range list {
		out = append(out, skillDTO(sk))
	}
	return out, nil
}

// GetSkill 返回技能全文（管理页预览）。
func (s *SkillService) GetSkill(name string) (*SkillDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	content, err := s.reg.Load(name)
	if err != nil {
		return nil, err
	}
	for _, sk := range s.reg.List() {
		if sk.Name == name {
			dto := skillDTO(sk)
			dto.Content = content
			return &dto, nil
		}
	}
	return nil, errSkillNotFound
}

// ImportSkill 导入标准 Claude 技能包（.zip）或单个 SKILL.md 到用户级技能目录；encoded 为文件原始字节的 Base64。
func (s *SkillService) ImportSkill(filename, encoded string) (*SkillDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	name := strings.TrimSpace(filename)
	if name == "" || strings.ContainsAny(name, "/\\\x00\r\n") || utf8.RuneCountInString(name) > 255 {
		return nil, errors.New("技能文件名无效")
	}
	data, err := decodeSkillImport(name, encoded)
	if err != nil {
		return nil, err
	}
	sk, err := s.reg.Import(name, data)
	if err != nil {
		return nil, err
	}
	// 清理同名技能历史停用状态，确保新导入技能立即可用。
	if err := s.resetDisabledState(op.Context, sk.Name); err != nil {
		return nil, err
	}
	dto := skillDTO(sk)
	return &dto, nil
}

func decodeSkillImport(name, encoded string) ([]byte, error) {
	if len(encoded) > base64.StdEncoding.EncodedLen(skills.MaxImportBytes) {
		return nil, errors.New("技能包不能超过 8 MiB")
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(data) == 0 {
		return nil, errors.New("技能包为空或无法读取")
	}
	if len(data) > skills.MaxImportBytes {
		return nil, errors.New("技能包不能超过 8 MiB")
	}
	lower := strings.ToLower(name)
	if !strings.HasSuffix(lower, ".zip") && !strings.HasSuffix(lower, ".md") && !strings.HasSuffix(lower, ".markdown") {
		return nil, errors.New("仅支持导入 .zip 技能包或 SKILL.md 文件")
	}
	return data, nil
}

func (s *SkillService) resetDisabledState(ctx context.Context, name string) error {
	if s.settings == nil {
		return nil
	}
	return s.settings.Set(ctx, "skill."+name+".disabled", "0")
}

// DeleteSkill 删除用户级或项目级技能（含其资源目录）；内置技能不可删除。
func (s *SkillService) DeleteSkill(name string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	if err := s.reg.Delete(name); err != nil {
		return err
	}
	return s.resetDisabledState(op.Context, name)
}

// SetEnabled 启用/停用技能（持久化到 settings）。
func (s *SkillService) SetEnabled(name string, enabled bool) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	s.reg.SetEnabled(name, enabled)
	key := "skill." + name + ".disabled"
	if enabled {
		return s.settings.Set(op.Context, key, "0")
	}
	return s.settings.Set(op.Context, key, "1")
}

// ApplyPersistedState 启动时把 settings 中的停用状态应用到注册表。
func (s *SkillService) ApplyPersistedState() error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	for _, sk := range s.reg.List() {
		v, err := s.settings.Get(op.Context, "skill."+sk.Name+".disabled")
		if err != nil {
			return err
		}
		if v == "1" {
			s.reg.SetEnabled(sk.Name, false)
		}
	}
	return nil
}

// Reload 重新扫描技能目录。
func (s *SkillService) Reload(userDir, projectDir string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	return s.reg.Reload(userDir, projectDir)
}
