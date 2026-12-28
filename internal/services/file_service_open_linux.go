//go:build linux

package services

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type linuxExternalApp struct {
	label      string
	executable string
	args       []string
}

func openWorkspaceTarget(workspace, target string) error {
	switch target {
	case "editor":
		app, err := resolveLinuxEditor()
		if err != nil {
			return fmt.Errorf("未找到系统默认文本编辑器: %w", err)
		}
		return startWorkspaceProcess(workspace, app.executable, replaceLinuxFieldCodes(app.args, workspace)...)
	case "explorer":
		return startWorkspaceProcess(workspace, "xdg-open", workspace)
	case "terminal":
		app, err := resolveLinuxTerminal()
		if err != nil {
			return err
		}
		return startWorkspaceProcess(workspace, app.executable, app.args...)
	case "git_bash":
		return fmt.Errorf("Git Bash 仅支持 Windows")
	default:
		return errInvalidWorkspaceTarget
	}
}

func detectWorkspaceExternalApps() workspaceExternalApps {
	editor, _ := resolveLinuxEditor()
	terminal, _ := resolveLinuxTerminal()
	return workspaceExternalApps{Editor: editor.label, Terminal: terminal.label, Editors: detectWorkspaceCodeEditors()}
}

func resolveLinuxEditor() (linuxExternalApp, error) {
	if command := firstNonEmpty(os.Getenv("VISUAL"), os.Getenv("EDITOR")); command != "" {
		executable, args, err := parsePosixCommand(command)
		if err != nil {
			return linuxExternalApp{}, err
		}
		executable, err = exec.LookPath(executable)
		if err != nil {
			return linuxExternalApp{}, err
		}
		return linuxExternalApp{label: filepath.Base(executable), executable: executable, args: args}, nil
	}

	desktopID, err := exec.Command("xdg-mime", "query", "default", "text/plain").Output()
	if err != nil {
		return linuxExternalApp{}, err
	}
	desktopPath, err := findLinuxDesktopFile(strings.TrimSpace(string(desktopID)))
	if err != nil {
		return linuxExternalApp{}, err
	}
	name, command, err := readLinuxDesktopEntry(desktopPath)
	if err != nil {
		return linuxExternalApp{}, err
	}
	executable, args, err := parsePosixCommand(command)
	if err != nil {
		return linuxExternalApp{}, err
	}
	executable, err = exec.LookPath(executable)
	if err != nil {
		return linuxExternalApp{}, err
	}
	if name == "" {
		name = filepath.Base(executable)
	}
	return linuxExternalApp{label: name, executable: executable, args: args}, nil
}

func resolveLinuxTerminal() (linuxExternalApp, error) {
	if command := strings.TrimSpace(os.Getenv("TERMINAL")); command != "" {
		executable, args, err := parsePosixCommand(command)
		if err != nil {
			return linuxExternalApp{}, err
		}
		executable, err = exec.LookPath(executable)
		if err != nil {
			return linuxExternalApp{}, err
		}
		return linuxExternalApp{label: filepath.Base(executable), executable: executable, args: args}, nil
	}
	for _, name := range []string{"x-terminal-emulator", "gnome-terminal", "konsole", "xfce4-terminal", "alacritty", "kitty", "xterm"} {
		if path, err := exec.LookPath(name); err == nil {
			return linuxExternalApp{label: filepath.Base(path), executable: path}, nil
		}
	}
	return linuxExternalApp{}, fmt.Errorf("未找到可用的终端模拟器")
}

func findLinuxDesktopFile(desktopID string) (string, error) {
	if desktopID == "" || filepath.Base(desktopID) != desktopID {
		return "", fmt.Errorf("无效的桌面应用标识")
	}
	dataHome := os.Getenv("XDG_DATA_HOME")
	if dataHome == "" {
		home, _ := os.UserHomeDir()
		dataHome = filepath.Join(home, ".local", "share")
	}
	dataDirs := os.Getenv("XDG_DATA_DIRS")
	if dataDirs == "" {
		dataDirs = "/usr/local/share:/usr/share"
	}
	roots := append([]string{dataHome}, strings.Split(dataDirs, ":")...)
	for _, root := range roots {
		if root == "" {
			continue
		}
		candidate := filepath.Join(root, "applications", desktopID)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("未找到桌面应用配置: %s", desktopID)
}

func readLinuxDesktopEntry(path string) (string, string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", "", err
	}
	defer file.Close()
	name, command := "", ""
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "Name=") && name == "" {
			name = strings.TrimSpace(strings.TrimPrefix(line, "Name="))
		}
		if strings.HasPrefix(line, "Exec=") && command == "" {
			command = strings.TrimSpace(strings.TrimPrefix(line, "Exec="))
		}
	}
	if err := scanner.Err(); err != nil {
		return "", "", err
	}
	if command == "" {
		return "", "", fmt.Errorf("桌面应用缺少启动命令")
	}
	return name, command, nil
}

func parsePosixCommand(command string) (string, []string, error) {
	parts, err := splitPosixCommand(command)
	if err != nil {
		return "", nil, err
	}
	if len(parts) == 0 || parts[0] == "" {
		return "", nil, fmt.Errorf("启动命令为空")
	}
	return parts[0], parts[1:], nil
}

func splitPosixCommand(command string) ([]string, error) {
	var parts []string
	var current strings.Builder
	var quote rune
	escaped := false
	flush := func() {
		if current.Len() > 0 {
			parts = append(parts, current.String())
			current.Reset()
		}
	}
	for _, char := range command {
		if escaped {
			current.WriteRune(char)
			escaped = false
			continue
		}
		if char == '\\' && quote != '\'' {
			escaped = true
			continue
		}
		if quote != 0 {
			if char == quote {
				quote = 0
			} else {
				current.WriteRune(char)
			}
			continue
		}
		if char == '\'' || char == '"' {
			quote = char
			continue
		}
		if char == ' ' || char == '\t' || char == '\n' {
			flush()
			continue
		}
		current.WriteRune(char)
	}
	if escaped || quote != 0 {
		return nil, fmt.Errorf("启动命令格式无效")
	}
	flush()
	return parts, nil
}

func replaceLinuxFieldCodes(args []string, workspace string) []string {
	result := make([]string, 0, len(args)+1)
	replaced := false
	for _, arg := range args {
		next := strings.NewReplacer("%u", workspace, "%U", workspace, "%f", workspace, "%F", workspace).Replace(arg)
		if next != arg {
			replaced = true
		}
		if next != "" {
			result = append(result, next)
		}
	}
	if !replaced {
		result = append(result, workspace)
	}
	return result
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// openLocalFileDefaultApp 通过 xdg-open 使用当前桌面环境登记的默认关联程序。
// openLocalFileDefaultApp 在 Linux 上默认拒绝：xdg-open 会重新解析路径，无法用零 CGO 方式传递已验证句柄。
func openLocalFileDefaultApp(workspace, absPath string) error {
	return errWorkspaceFileOpenUnsafe
}

// revealLocalFile 在 Linux 上默认拒绝，避免文件管理器重新解析路径时跟随并发替换的符号链接。
func revealLocalFile(workspace, absPath string) error {
	return errWorkspaceFileRevealUnsafe
}

// holdWorkspaceFileHandle 在 Linux 上由已打开的根内文件句柄维持导出读取稳定性。
func holdWorkspaceFileHandle(absPath string) (*os.File, error) {
	return nil, nil
}
