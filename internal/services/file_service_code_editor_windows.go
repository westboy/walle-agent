//go:build windows

package services

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// windowsCodeEditorSpec 描述一个可探测的代码编辑器及其 Windows 安装特征。
type windowsCodeEditorSpec struct {
	ID           string
	Label        string
	DisplayNames []string // 卸载注册表 DisplayName 前缀，统一小写比较
	ExeNames     []string // 安装目录内的启动程序文件名
	PathNames    []string // PATH 中的启动命令
	DefaultDirs  []string // 常见安装目录，支持环境变量占位
}

// windowsCodeEditorSpecs 的匹配顺序有意义：更具体的名称（如 Insiders）必须排在通用名称之前。
var windowsCodeEditorSpecs = []windowsCodeEditorSpec{
	{
		ID:           "vscode-insiders",
		Label:        "Visual Studio Code Insiders",
		DisplayNames: []string{"microsoft visual studio code insiders", "visual studio code insiders", "visual studio code - insiders"},
		ExeNames:     []string{"Code - Insiders.exe"},
		PathNames:    []string{"code-insiders.cmd", "code-insiders.exe"},
		DefaultDirs:  []string{`%LOCALAPPDATA%\Programs\Microsoft VS Code Insiders`, `%ProgramFiles%\Microsoft VS Code Insiders`},
	},
	{
		ID:           "vscode",
		Label:        "Visual Studio Code",
		DisplayNames: []string{"microsoft visual studio code", "visual studio code"},
		ExeNames:     []string{"Code.exe"},
		PathNames:    []string{"code.cmd", "code.exe"},
		DefaultDirs:  []string{`%LOCALAPPDATA%\Programs\Microsoft VS Code`, `%ProgramFiles%\Microsoft VS Code`},
	},
	{
		ID:           "cursor",
		Label:        "Cursor",
		DisplayNames: []string{"cursor"},
		ExeNames:     []string{"Cursor.exe"},
		PathNames:    []string{"cursor.cmd", "cursor.exe"},
		DefaultDirs:  []string{`%LOCALAPPDATA%\Programs\cursor`, `%ProgramFiles%\Cursor`},
	},
	{
		ID:           "windsurf",
		Label:        "Windsurf",
		DisplayNames: []string{"windsurf"},
		ExeNames:     []string{"Windsurf.exe"},
		PathNames:    []string{"windsurf.cmd", "windsurf.exe"},
		DefaultDirs:  []string{`%LOCALAPPDATA%\Programs\Windsurf`},
	},
	{
		ID:           "trae",
		Label:        "Trae",
		DisplayNames: []string{"trae"},
		ExeNames:     []string{"Trae.exe", "Trae CN.exe"},
		PathNames:    []string{"trae.cmd", "trae.exe"},
		DefaultDirs:  []string{`%LOCALAPPDATA%\Programs\Trae`, `%LOCALAPPDATA%\Programs\Trae CN`},
	},
	{
		ID:           "zed",
		Label:        "Zed",
		DisplayNames: []string{"zed"},
		ExeNames:     []string{"Zed.exe"},
		PathNames:    []string{"zed.exe"},
		DefaultDirs:  []string{`%LOCALAPPDATA%\Programs\Zed`, `%ProgramFiles%\Zed`},
	},
	{
		ID:           "sublime",
		Label:        "Sublime Text",
		DisplayNames: []string{"sublime text"},
		ExeNames:     []string{"sublime_text.exe"},
		PathNames:    []string{"subl.exe", "sublime_text.exe"},
		DefaultDirs:  []string{`%ProgramFiles%\Sublime Text`, `%ProgramFiles%\Sublime Text 3`},
	},
	{
		ID:           "vscodium",
		Label:        "VSCodium",
		DisplayNames: []string{"vscodium"},
		ExeNames:     []string{"VSCodium.exe"},
		PathNames:    []string{"codium.cmd", "codium.exe"},
		DefaultDirs:  []string{`%LOCALAPPDATA%\Programs\VSCodium`},
	},
	{
		ID:           "goland",
		Label:        "GoLand",
		DisplayNames: []string{"goland"},
		ExeNames:     []string{"goland64.exe", "goland.exe"},
		PathNames:    []string{"goland64.exe", "goland.cmd"},
	},
	{
		ID:           "idea",
		Label:        "IntelliJ IDEA",
		DisplayNames: []string{"intellij idea"},
		ExeNames:     []string{"idea64.exe", "idea.exe"},
		PathNames:    []string{"idea64.exe", "idea.cmd"},
	},
	{
		ID:           "webstorm",
		Label:        "WebStorm",
		DisplayNames: []string{"webstorm"},
		ExeNames:     []string{"webstorm64.exe", "webstorm.exe"},
		PathNames:    []string{"webstorm64.exe", "webstorm.cmd"},
	},
	{
		ID:           "pycharm",
		Label:        "PyCharm",
		DisplayNames: []string{"pycharm"},
		ExeNames:     []string{"pycharm64.exe", "pycharm.exe"},
		PathNames:    []string{"pycharm64.exe", "pycharm.cmd"},
	},
	{
		ID:           "phpstorm",
		Label:        "PhpStorm",
		DisplayNames: []string{"phpstorm"},
		ExeNames:     []string{"phpstorm64.exe", "phpstorm.exe"},
		PathNames:    []string{"phpstorm64.exe", "phpstorm.cmd"},
	},
	{
		ID:           "clion",
		Label:        "CLion",
		DisplayNames: []string{"clion"},
		ExeNames:     []string{"clion64.exe", "clion.exe"},
		PathNames:    []string{"clion64.exe", "clion.cmd"},
	},
	{
		ID:           "rider",
		Label:        "Rider",
		DisplayNames: []string{"rider"},
		ExeNames:     []string{"rider64.exe", "rider.exe"},
		PathNames:    []string{"rider64.exe", "rider.cmd"},
	},
	{
		ID:           "rustrover",
		Label:        "RustRover",
		DisplayNames: []string{"rustrover"},
		ExeNames:     []string{"rustrover64.exe", "rustrover.exe"},
		PathNames:    []string{"rustrover64.exe", "rustrover.cmd"},
	},
	{
		ID:           "datagrip",
		Label:        "DataGrip",
		DisplayNames: []string{"datagrip"},
		ExeNames:     []string{"datagrip64.exe", "datagrip.exe"},
		PathNames:    []string{"datagrip64.exe", "datagrip.cmd"},
	},
}

// windowsCodeEditorRegistryEntry 描述卸载注册表中的一条应用记录。
type windowsCodeEditorRegistryEntry struct {
	DisplayName     string
	DisplayIcon     string
	InstallLocation string
}

// detectWorkspaceCodeEditors 返回本机已安装的代码编辑器，按固定优先级排序并限制数量。
func detectWorkspaceCodeEditors() []workspaceCodeEditor {
	return matchWindowsCodeEditors(readWindowsCodeEditorPrograms(), windowsFileExists, exec.LookPath)
}

func windowsFileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// matchWindowsCodeEditors 把注册表、PATH 与常见安装目录的探测结果合并为去重后的编辑器列表。
func matchWindowsCodeEditors(programs []windowsCodeEditorRegistryEntry, exists func(string) bool, lookPath func(string) (string, error)) []workspaceCodeEditor {
	found := make(map[string]string, len(windowsCodeEditorSpecs))
	for _, program := range programs {
		spec, ok := matchWindowsCodeEditorSpec(program.DisplayName)
		if !ok || found[spec.ID] != "" {
			continue
		}
		if executable := windowsCodeEditorFromProgram(spec, program, exists); executable != "" {
			found[spec.ID] = executable
		}
	}
	editors := make([]workspaceCodeEditor, 0, len(windowsCodeEditorSpecs))
	for _, spec := range windowsCodeEditorSpecs {
		executable := found[spec.ID]
		if executable == "" {
			executable = windowsCodeEditorFromPath(spec, lookPath, exists)
		}
		if executable == "" {
			executable = windowsCodeEditorFromDefaultDirs(spec, exists)
		}
		if executable != "" {
			editors = append(editors, workspaceCodeEditor{ID: spec.ID, Label: spec.Label, Executable: executable, IconPath: executable})
		}
	}
	return normalizeWorkspaceCodeEditors(editors)
}

func matchWindowsCodeEditorSpec(displayName string) (windowsCodeEditorSpec, bool) {
	normalized := strings.ToLower(strings.TrimSpace(displayName))
	for _, spec := range windowsCodeEditorSpecs {
		for _, prefix := range spec.DisplayNames {
			if strings.HasPrefix(normalized, prefix) {
				return spec, true
			}
		}
	}
	return windowsCodeEditorSpec{}, false
}

func windowsCodeEditorFromProgram(spec windowsCodeEditorSpec, program windowsCodeEditorRegistryEntry, exists func(string) bool) string {
	if icon := parseWindowsDisplayIcon(program.DisplayIcon); icon != "" && windowsCodeEditorNameMatches(icon, spec.ExeNames) && exists(icon) {
		return icon
	}
	if program.InstallLocation != "" {
		return windowsCodeEditorFirstExisting(program.InstallLocation, spec.ExeNames, exists)
	}
	return ""
}

func windowsCodeEditorNameMatches(path string, names []string) bool {
	base := strings.ToLower(filepath.Base(path))
	for _, name := range names {
		if base == strings.ToLower(name) {
			return true
		}
	}
	return false
}

func windowsCodeEditorFirstExisting(dir string, names []string, exists func(string) bool) string {
	for _, name := range names {
		for _, candidate := range []string{filepath.Join(dir, name), filepath.Join(dir, "bin", name)} {
			if exists(candidate) {
				return candidate
			}
		}
	}
	return ""
}

func windowsCodeEditorFromPath(spec windowsCodeEditorSpec, lookPath func(string) (string, error), exists func(string) bool) string {
	for _, name := range spec.PathNames {
		command, err := lookPath(name)
		if err != nil || command == "" {
			continue
		}
		switch strings.ToLower(filepath.Ext(command)) {
		case ".exe", ".com":
			if exists(command) {
				return command
			}
		default:
			// PATH 中的 .cmd/.bat 启动脚本（例如 VS Code 的 bin\code.cmd）指向安装目录内的图形程序。
			if executable := windowsCodeEditorFirstExisting(filepath.Dir(filepath.Dir(command)), spec.ExeNames, exists); executable != "" {
				return executable
			}
		}
	}
	return ""
}

func windowsCodeEditorFromDefaultDirs(spec windowsCodeEditorSpec, exists func(string) bool) string {
	for _, dir := range spec.DefaultDirs {
		expanded, err := expandWindowsEnvironment(dir)
		if err != nil || strings.TrimSpace(expanded) == "" {
			continue
		}
		if executable := windowsCodeEditorFirstExisting(expanded, spec.ExeNames, exists); executable != "" {
			return executable
		}
	}
	return ""
}

// parseWindowsDisplayIcon 去掉 DisplayIcon 的引号与图标索引后缀，返回可执行文件路径。
func parseWindowsDisplayIcon(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if strings.HasPrefix(value, `"`) {
		if end := strings.Index(value[1:], `"`); end >= 0 {
			return value[1 : end+1]
		}
	}
	if index := strings.LastIndex(value, ","); index > 0 {
		suffix := strings.TrimSpace(value[index+1:])
		if suffix != "" && strings.Trim(suffix, "0123456789") == "" {
			value = strings.TrimSpace(value[:index])
		}
	}
	return strings.Trim(value, `"`)
}

// readWindowsCodeEditorPrograms 从卸载注册表读取名称命中白名单的应用条目，不扫描磁盘。
func readWindowsCodeEditorPrograms() []windowsCodeEditorRegistryEntry {
	locations := []struct {
		root registry.Key
		path string
	}{
		{registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`},
		{registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`},
		{registry.CURRENT_USER, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`},
	}
	entries := make([]windowsCodeEditorRegistryEntry, 0, 16)
	for _, location := range locations {
		key, err := registry.OpenKey(location.root, location.path, registry.READ)
		if err != nil {
			continue
		}
		names, err := key.ReadSubKeyNames(-1)
		if err != nil {
			key.Close()
			continue
		}
		for _, name := range names {
			child, err := registry.OpenKey(location.root, location.path+`\`+name, registry.QUERY_VALUE)
			if err != nil {
				continue
			}
			displayName, _, _ := child.GetStringValue("DisplayName")
			if _, ok := matchWindowsCodeEditorSpec(displayName); !ok {
				child.Close()
				continue
			}
			entry := windowsCodeEditorRegistryEntry{DisplayName: displayName}
			entry.DisplayIcon, _, _ = child.GetStringValue("DisplayIcon")
			entry.InstallLocation, _, _ = child.GetStringValue("InstallLocation")
			child.Close()
			entries = append(entries, entry)
		}
		key.Close()
	}
	return entries
}
