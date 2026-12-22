package agent

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"sync"

	"walle-agent/internal/tools"
)

const presetSchemaVersion = 1

//go:embed presets/*.json
var presetFS embed.FS

var (
	presetCatalogOnce sync.Once
	presetCatalog     []Preset
	presetCatalogErr  error
)

// LoadBuiltinPresets 加载并校验随程序发布的内置预设；调用方获得独立副本。
func LoadBuiltinPresets() ([]Preset, error) {
	presetCatalogOnce.Do(func() {
		presetCatalog, presetCatalogErr = readPresetCatalog()
	})
	if presetCatalogErr != nil {
		return nil, presetCatalogErr
	}
	return clonePresets(presetCatalog), nil
}

// FindBuiltinPreset 返回指定内置预设的独立副本。
func FindBuiltinPreset(id string) (*Preset, bool) {
	presets, err := LoadBuiltinPresets()
	if err != nil {
		return nil, false
	}
	for i := range presets {
		if presets[i].ID == id {
			return &presets[i], true
		}
	}
	return nil, false
}

func readPresetCatalog() ([]Preset, error) {
	files, err := fs.Glob(presetFS, "presets/*.json")
	if err != nil {
		return nil, fmt.Errorf("list embedded presets: %w", err)
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no embedded presets found")
	}

	presets := make([]Preset, 0, len(files))
	seen := make(map[string]string, len(files))
	for _, file := range files {
		data, err := presetFS.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("read embedded preset %s: %w", file, err)
		}
		var preset Preset
		if err := json.Unmarshal(data, &preset); err != nil {
			return nil, fmt.Errorf("decode embedded preset %s: %w", file, err)
		}
		if err := validatePresetManifest(preset); err != nil {
			return nil, fmt.Errorf("invalid embedded preset %s: %w", file, err)
		}
		if previous, exists := seen[preset.ID]; exists {
			return nil, fmt.Errorf("duplicate preset id %q in %s and %s", preset.ID, previous, file)
		}
		seen[preset.ID] = file
		preset.Builtin = true
		presets = append(presets, preset)
	}

	sort.Slice(presets, func(i, j int) bool {
		if presets[i].Order != presets[j].Order {
			return presets[i].Order < presets[j].Order
		}
		return presets[i].ID < presets[j].ID
	})
	return presets, nil
}

func validatePresetManifest(preset Preset) error {
	if preset.SchemaVersion != presetSchemaVersion {
		return fmt.Errorf("unsupported schemaVersion %d", preset.SchemaVersion)
	}
	if strings.TrimSpace(preset.ID) == "" || strings.TrimSpace(preset.Name) == "" {
		return fmt.Errorf("id and name are required")
	}
	if strings.TrimSpace(preset.SystemPrompt) == "" {
		return fmt.Errorf("systemPrompt is required")
	}
	if preset.Tools == nil {
		return fmt.Errorf("tools must not be nil; use an empty array for a tool-free preset")
	}
	if err := tools.ValidateApprovalMode(preset.PermissionMode); err != nil {
		return err
	}
	if preset.PermissionMode == "" {
		return fmt.Errorf("permissionMode is required")
	}
	if preset.Builtin && len(preset.Entries) == 0 {
		return fmt.Errorf("builtin presets require explicit entries")
	}
	for _, entry := range preset.Entries {
		switch entry {
		case PresetEntryPlan, PresetEntryGoal, PresetEntryCompare:
		default:
			return fmt.Errorf("invalid preset entry %q", entry)
		}
	}
	if preset.Selectable && strings.TrimSpace(preset.Description) == "" {
		return fmt.Errorf("selectable presets require a description")
	}
	return nil
}

func clonePresets(presets []Preset) []Preset {
	out := make([]Preset, len(presets))
	for i := range presets {
		out[i] = presets[i]
		out[i].Tools = cloneStrings(presets[i].Tools)
		out[i].Skills = cloneStrings(presets[i].Skills)
		out[i].Capabilities = cloneStrings(presets[i].Capabilities)
		out[i].Entries = cloneStrings(presets[i].Entries)
	}
	return out
}

func cloneStrings(values []string) []string {
	if values == nil {
		return nil
	}
	out := make([]string, len(values))
	copy(out, values)
	return out
}
