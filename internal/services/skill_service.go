package services

import (
	"context"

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
}

// SkillService 技能管理 API。
type SkillService struct {
	reg      *skills.Registry
	settings *storage.SettingsRepo
}

// NewSkillService 创建 SkillService。
func NewSkillService(reg *skills.Registry, settings *storage.SettingsRepo) *SkillService {
	return &SkillService{reg: reg, settings: settings}
}

// ListSkills 返回全部技能（含停用）。
func (s *SkillService) ListSkills() ([]SkillDTO, error) {
	list := s.reg.List()
	out := make([]SkillDTO, 0, len(list))
	for _, sk := range list {
		out = append(out, SkillDTO{
			Name: sk.Name, Description: sk.Description, Triggers: sk.Triggers,
			Scope: sk.Scope, Enabled: sk.Enabled, Path: sk.Path,
		})
	}
	return out, nil
}

// GetSkill 返回技能全文（管理页预览）。
func (s *SkillService) GetSkill(name string) (*SkillDTO, error) {
	content, err := s.reg.Load(name)
	if err != nil {
		return nil, err
	}
	for _, sk := range s.reg.List() {
		if sk.Name == name {
			return &SkillDTO{
				Name: sk.Name, Description: sk.Description, Triggers: sk.Triggers,
				Scope: sk.Scope, Enabled: sk.Enabled, Path: sk.Path, Content: content,
			}, nil
		}
	}
	return nil, errSkillNotFound
}

// SetEnabled 启用/停用技能（持久化到 settings）。
func (s *SkillService) SetEnabled(name string, enabled bool) error {
	s.reg.SetEnabled(name, enabled)
	key := "skill." + name + ".disabled"
	if enabled {
		return s.settings.Set(context.Background(), key, "0")
	}
	return s.settings.Set(context.Background(), key, "1")
}

// ApplyPersistedState 启动时把 settings 中的停用状态应用到注册表。
func (s *SkillService) ApplyPersistedState() error {
	for _, sk := range s.reg.List() {
		v, err := s.settings.Get(context.Background(), "skill."+sk.Name+".disabled")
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
	return s.reg.Reload(userDir, projectDir)
}
