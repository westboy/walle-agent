//go:build linux

package services

import (
	"bufio"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
)

// maxCodeEditorIconFileBytes 限制图标文件体积，避免异常大文件进入 DTO。
const maxCodeEditorIconFileBytes = 64 * 1024

// readWorkspaceCodeEditorIcon 按 .desktop 声明的 Icon 查找应用图标。
func readWorkspaceCodeEditorIcon(editor workspaceCodeEditor) string {
	desktop := linuxDesktopFileForEditor(editor)
	if desktop == "" {
		return ""
	}
	icon := linuxDesktopIconName(desktop)
	if icon == "" {
		return ""
	}
	return linuxIconDataURL(icon)
}

// linuxDesktopFileForEditor 在桌面应用目录中按桌面文件名或 Exec 匹配编辑器对应的 .desktop 文件。
func linuxDesktopFileForEditor(editor workspaceCodeEditor) string {
	executable := filepath.Base(editor.Executable)
	for _, dir := range linuxDesktopDirs() {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".desktop") {
				continue
			}
			path := filepath.Join(dir, entry.Name())
			base := strings.ToLower(strings.TrimSuffix(entry.Name(), ".desktop"))
			if !strings.Contains(base, editor.ID) && !linuxDesktopRunsCommand(path, executable) {
				continue
			}
			if linuxDesktopIconName(path) != "" {
				return path
			}
		}
	}
	return ""
}

func linuxDesktopDirs() []string {
	dirs := []string{
		"/usr/share/applications",
		"/usr/local/share/applications",
		"/var/lib/flatpak/exports/share/applications",
		"/var/lib/snapd/desktop/applications",
	}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append([]string{
			filepath.Join(home, ".local", "share", "applications"),
			filepath.Join(home, ".local", "share", "flatpak", "exports", "share", "applications"),
		}, dirs...)
	}
	return dirs
}

// linuxDesktopRunsCommand 判断 .desktop 的 Exec 或 TryExec 是否指向该命令。
func linuxDesktopRunsCommand(path, executable string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "[Desktop Action") {
			break
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch key {
		case "Exec":
			for _, field := range strings.Fields(value) {
				if filepath.Base(field) == executable {
					return true
				}
			}
		case "TryExec":
			if filepath.Base(strings.TrimSpace(value)) == executable {
				return true
			}
		}
	}
	return false
}

// linuxDesktopIconName 读取 .desktop 主节的 Icon 值。
func linuxDesktopIconName(path string) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "[Desktop Action") {
			break
		}
		if value, ok := strings.CutPrefix(line, "Icon="); ok {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func linuxIconDataURL(name string) string {
	if filepath.IsAbs(name) {
		return linuxIconFileDataURL(name)
	}
	for _, dir := range linuxIconDirs() {
		for _, candidate := range linuxIconCandidates(dir, name) {
			if icon := linuxIconFileDataURL(candidate); icon != "" {
				return icon
			}
		}
	}
	return ""
}

func linuxIconDirs() []string {
	dirs := []string{"/usr/share/icons", "/usr/local/share/icons", "/usr/share/pixmaps"}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append([]string{
			filepath.Join(home, ".local", "share", "icons"),
			filepath.Join(home, ".icons"),
		}, dirs...)
	}
	return dirs
}

func linuxIconCandidates(dir, name string) []string {
	sizes := []string{"64x64", "48x48", "128x128", "256x256", "32x32"}
	candidates := make([]string, 0, len(sizes)+3)
	for _, size := range sizes {
		candidates = append(candidates, filepath.Join(dir, "hicolor", size, "apps", name+".png"))
	}
	candidates = append(candidates,
		filepath.Join(dir, "hicolor", "scalable", "apps", name+".svg"),
		filepath.Join(dir, name+".png"),
		filepath.Join(dir, name+".svg"),
	)
	return candidates
}

func linuxIconFileDataURL(path string) string {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() == 0 || info.Size() > maxCodeEditorIconFileBytes {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	if strings.EqualFold(filepath.Ext(path), ".svg") {
		return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(data)
	}
	return codeEditorPNGDataURL(data)
}
