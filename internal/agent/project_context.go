package agent

import (
	"context"
	"strings"

	"walle-agent/internal/provider"
	"walle-agent/internal/storage"
	workspacepkg "walle-agent/internal/workspace"
)

const (
	// ProjectContextEnhancementsSetting 控制常驻项目简报与按需项目地图工具。
	ProjectContextEnhancementsSetting = "project.contextEnhancements"
	settingProjectContextEnhancements = ProjectContextEnhancementsSetting
	projectContextBudget              = 800
)

// projectContextInstruction 将可核验的项目标记、Git 和关键路径注入系统提示，避免模型猜测目录和包管理器。
func (e *Engine) projectContextInstruction(ctx context.Context, workspace string) string {
	if workspace == "" || !e.projectContextEnhancementsEnabled(ctx) {
		return ""
	}
	detection, err := workspacepkg.DetectProjectBrief(ctx, workspace)
	if err != nil {
		return ""
	}
	if e.hostCapabilities != nil {
		snapshot := e.hostCapabilities()
		detection.Host = &snapshot
	}
	if e.projectMapStatus != nil {
		if status, ok := e.projectMapStatus(ctx, workspace); ok && status.Exists {
			detection.MapStatus = &status
		}
	}
	text := workspacepkg.FormatProjectContextWithBudget(detection, projectContextBudget, provider.EstimateTextTokens)
	if text == "" {
		return ""
	}
	return "\n\n" + text
}

func (e *Engine) projectContextEnhancementsEnabled(ctx context.Context) bool {
	if e.settings == nil {
		return true
	}
	value, err := e.settings.Get(ctx, settingProjectContextEnhancements)
	if err != nil {
		return true
	}
	return strings.TrimSpace(value) != "0"
}

func (e *Engine) projectContextMetricsIdentity(ctx context.Context, options RunOptions) (variant, workspaceKey string) {
	source := options.Source
	if source == "" {
		source = storage.RunSourceChat
	}
	if source != storage.RunSourceChat || options.OmitLocalContext || !options.WorkspaceBound || options.Workspace == "" {
		return "", ""
	}
	identity := options.workspaceIdentity
	if identity == "" {
		identity, _ = workspacepkg.DirectoryIdentity(options.Workspace)
	}
	if identity == "" {
		return "", ""
	}
	workspaceKey = workspacepkg.ProjectMapWorkspaceKey(identity)
	if !e.projectContextEnhancementsEnabled(ctx) {
		return "off", workspaceKey
	}
	return workspacepkg.ResolveProjectContextVariant(identity, e.projectMapExperimentMode(ctx)), workspaceKey
}

func (e *Engine) projectMapExperimentMode(ctx context.Context) string {
	if e.settings == nil {
		return ""
	}
	value, err := e.settings.Get(ctx, workspacepkg.ProjectMapExperimentSetting)
	if err != nil {
		return ""
	}
	return value
}

// projectMapToolAllowed 在工具装配前收窄实验组权限，确保 control 不会把 project_map 暴露给模型。
func (e *Engine) projectMapToolAllowed(ctx context.Context, options RunOptions) bool {
	if options.OmitLocalContext || options.Source == storage.RunSourceCompare || options.fullAccess != nil || !options.WorkspaceBound || strings.TrimSpace(options.Workspace) == "" {
		return false
	}
	if !e.projectContextEnhancementsEnabled(ctx) {
		return false
	}
	mode := strings.ToLower(strings.TrimSpace(e.projectMapExperimentMode(ctx)))
	if mode == string(workspacepkg.ProjectMapVariantControl) {
		return false
	}
	if mode != "auto" {
		return true
	}
	identity := options.workspaceIdentity
	if identity == "" {
		identity, _ = workspacepkg.DirectoryIdentity(options.Workspace)
	}
	if identity == "" {
		return true
	}
	return workspacepkg.ResolveProjectContextVariant(identity, mode) != workspacepkg.ProjectMapVariantControl
}

// presetWithProjectContextScope 返回本 Run 实际工具集对应的预设副本，不修改内置或历史预设。
func (e *Engine) presetWithProjectContextScope(ctx context.Context, preset *Preset, options RunOptions) *Preset {
	if preset == nil || e.projectMapToolAllowed(ctx, options) {
		return preset
	}
	effective := *preset
	if e.toolReg != nil {
		if entries, err := e.toolReg.SnapshotWhitelist(preset.Tools); err == nil {
			filtered := make([]string, 0, len(entries))
			for _, entry := range entries {
				if entry.Name != "project_map" {
					filtered = append(filtered, entry.Name)
				}
			}
			effective.Tools = filtered
			return &effective
		}
	}
	filtered := make([]string, 0, len(preset.Tools))
	for _, name := range preset.Tools {
		if name != "project_map" {
			filtered = append(filtered, name)
		}
	}
	effective.Tools = filtered
	return &effective
}
