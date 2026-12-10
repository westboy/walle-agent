package services

import (
	"context"
	"errors"
	"os"

	"walle-agent/internal/lifecycle"
	"walle-agent/internal/plugin"
	"walle-agent/internal/storage"
)

// PluginDTO 返回给前端的插件信息。
type PluginDTO struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description"`
	Scope       string `json:"scope"`
	RiskLevel   string `json:"riskLevel"`
	Runtime     string `json:"runtime"`
	Entry       string `json:"entry"`
	Author      string `json:"author"`
	CreatedBy   string `json:"createdBy"`
	Enabled     bool   `json:"enabled"`
	Path        string `json:"path"`
	Manifest    string `json:"manifest"`
}

// PluginService 插件管理 API。
type PluginService struct {
	reg        *plugin.Registry
	settings   *storage.SettingsRepo
	userDir    string
	projectDir string
	lifecycle  *lifecycle.Manager
	// OnReload 重载后回调（main 用于把新插件注册进工具门面）。
	OnReload func() error
}

// NewPluginService 创建 PluginService。
func NewPluginService(reg *plugin.Registry, settings *storage.SettingsRepo, userDir, projectDir string, managers ...*lifecycle.Manager) *PluginService {
	var manager *lifecycle.Manager
	if len(managers) > 0 {
		manager = managers[0]
	}
	return &PluginService{reg: reg, settings: settings, userDir: userDir, projectDir: projectDir, lifecycle: manager}
}

// ListPlugins 返回全部插件（含停用与 manifest 原文）。
func (s *PluginService) ListPlugins() ([]PluginDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	list := s.reg.List()
	out := make([]PluginDTO, 0, len(list))
	for _, p := range list {
		out = append(out, toPluginDTO(p))
	}
	return out, nil
}

// GetPlugin 返回单个插件详情。
func (s *PluginService) GetPlugin(name string) (*PluginDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	p, ok := s.reg.Get(name)
	if !ok {
		return nil, errPluginNotFound
	}
	dto := toPluginDTO(p)
	return &dto, nil
}

// SetPluginEnabled 启用/停用插件（持久化到 settings）。
func (s *PluginService) SetPluginEnabled(name string, enabled bool) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	s.reg.SetEnabled(name, enabled)
	key := "plugin." + name + ".disabled"
	value := "1"
	if enabled {
		value = "0"
	}
	if err := s.settings.Set(op.Context, key, value); err != nil {
		s.reg.SetEnabled(name, !enabled)
		return err
	}
	if s.OnReload != nil {
		return s.OnReload()
	}
	return nil
}

// ApplyPersistedState 启动时把 settings 中的停用状态应用到注册表。
func (s *PluginService) ApplyPersistedState() error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	changed := false
	for _, p := range s.reg.List() {
		v, err := s.settings.Get(op.Context, "plugin."+p.Name+".disabled")
		if err != nil {
			return err
		}
		if v == "1" && p.Enabled {
			s.reg.SetEnabled(p.Name, false)
			changed = true
		}
	}
	if changed && s.OnReload != nil {
		return s.OnReload()
	}
	return nil
}

func toPluginDTO(p *plugin.Plugin) PluginDTO {
	manifest := ""
	if data, err := os.ReadFile(p.Path + string(os.PathSeparator) + "plugin.json"); err == nil {
		manifest = string(data)
	}
	return PluginDTO{
		Name: p.Name, Version: p.Version, Description: p.Description,
		Scope: p.Scope, RiskLevel: p.RiskLevel, Runtime: p.Runtime, Entry: p.Entry,
		Author: p.Author, CreatedBy: p.CreatedBy, Enabled: p.Enabled, Path: p.Path,
		Manifest: manifest,
	}
}

// ReloadPlugins 重新扫描插件目录；执行工具同步失败时恢复先前快照。
func (s *PluginService) ReloadPlugins() error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	previous := s.reg.Snapshot()
	if err := s.reg.Reload(s.userDir, s.projectDir); err != nil {
		return err
	}
	if s.OnReload != nil {
		if err := s.OnReload(); err != nil {
			s.reg.Restore(previous)
			if rollbackErr := s.OnReload(); rollbackErr != nil {
				return errors.Join(err, rollbackErr)
			}
			return err
		}
	}
	return nil
}
