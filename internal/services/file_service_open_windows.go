//go:build windows

package services

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	assocStrCommand         = 2
	assocStrFriendlyAppName = 4
	windowsTerminalCLSID    = "{2EACA947-7F5F-4CFA-BA87-8F7FBEEFBE69}"
	windowsTerminalCLSIDAlt = "{E12CFF52-A866-4C77-9A90-F570A7AA2C6B}"
	consoleHostCLSID        = "{B23D10C0-E52E-411E-9D5B-C09FDF709C7D}"
	automaticTerminalCLSID  = "{00000000-0000-0000-0000-000000000000}"
)

var assocQueryStringW = windows.NewLazySystemDLL("shlwapi.dll").NewProc("AssocQueryStringW")

type windowsTerminalApp struct {
	label           string
	executable      string
	args            []string
	windowsTerminal bool
}

func openWorkspaceTarget(workspace, target string) error {
	switch target {
	case "editor":
		return openWindowsEditor(workspace)
	case "explorer":
		return startWorkspaceProcess(workspace, "explorer.exe", workspace)
	case "terminal":
		return openWindowsTerminal(workspace)
	case "git_bash":
		path, err := findGitBashWindows()
		if err != nil {
			return err
		}
		if strings.EqualFold(filepath.Base(path), "bash.exe") {
			return startWorkspaceProcess(workspace, path, "--login", "-i")
		}
		return startWorkspaceProcess(workspace, path, "--no-cd")
	default:
		return errInvalidWorkspaceTarget
	}
}

func detectWorkspaceExternalApps() workspaceExternalApps {
	editor, _ := windowsEditorInfo()
	terminal, _ := windowsTerminalInfo()
	return workspaceExternalApps{Editor: editor, Terminal: terminal, Editors: detectWorkspaceCodeEditors()}
}

func windowsEditorInfo() (string, error) {
	command, err := queryWindowsAssociation(assocStrCommand, ".txt")
	if err != nil {
		return "", err
	}
	executable, _, err := parseWindowsEditorCommand(command, "")
	if err != nil {
		return "", err
	}
	executable, err = resolveWindowsExecutable(executable)
	if err != nil {
		return "", err
	}
	label, _ := queryWindowsAssociation(assocStrFriendlyAppName, ".txt")
	label = strings.TrimRight(strings.TrimSpace(label), "-")
	if label == "" {
		label = windowsFileDescription(executable)
	}
	if label == "" {
		label = strings.TrimSuffix(filepath.Base(executable), filepath.Ext(executable))
	}
	return label, nil
}

func openWindowsEditor(workspace string) error {
	command, err := queryWindowsAssociation(assocStrCommand, ".txt")
	if err != nil {
		return fmt.Errorf("未找到系统默认文本编辑器: %w", err)
	}
	executable, args, err := parseWindowsEditorCommand(command, workspace)
	if err != nil {
		return fmt.Errorf("解析系统默认文本编辑器失败: %w", err)
	}
	executable, err = resolveWindowsExecutable(executable)
	if err != nil {
		return fmt.Errorf("无法启动系统默认文本编辑器: %w", err)
	}
	return startWorkspaceProcess(workspace, executable, args...)
}

func queryWindowsAssociation(kind uint32, extension string) (string, error) {
	assoc, err := windows.UTF16PtrFromString(extension)
	if err != nil {
		return "", err
	}
	verb, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return "", err
	}
	buffer := make([]uint16, 32768)
	size := uint32(len(buffer))
	hr, _, _ := assocQueryStringW.Call(
		0,
		uintptr(kind),
		uintptr(unsafe.Pointer(assoc)),
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(&buffer[0])),
		uintptr(unsafe.Pointer(&size)),
	)
	if hr != 0 && hr != 1 {
		return "", fmt.Errorf("查询文件关联失败: 0x%x", uint32(hr))
	}
	if size == 0 {
		return "", fmt.Errorf("文件关联为空")
	}
	return strings.TrimRight(windows.UTF16ToString(buffer[:size]), "\x00"), nil
}

func parseWindowsEditorCommand(command, workspace string) (string, []string, error) {
	command = strings.TrimSpace(command)
	if command == "" {
		return "", nil, fmt.Errorf("默认编辑器命令为空")
	}
	expanded, err := expandWindowsEnvironment(command)
	if err != nil {
		return "", nil, err
	}
	parts, err := windows.DecomposeCommandLine(expanded)
	if err != nil {
		return "", nil, err
	}
	if len(parts) == 0 || strings.TrimSpace(parts[0]) == "" {
		return "", nil, fmt.Errorf("默认编辑器可执行文件为空")
	}
	executable := parts[0]
	args := append([]string(nil), parts[1:]...)
	replaced := false
	for index, arg := range args {
		next := strings.NewReplacer("%1", workspace, "%L", workspace, "%l", workspace, "%*", workspace).Replace(arg)
		if next != arg {
			replaced = true
			args[index] = next
		}
	}
	if !replaced {
		args = append(args, workspace)
	}
	return executable, args, nil
}

func expandWindowsEnvironment(value string) (string, error) {
	input, err := windows.UTF16PtrFromString(value)
	if err != nil {
		return "", err
	}
	size, err := windows.ExpandEnvironmentStrings(input, nil, 0)
	if err != nil {
		return "", err
	}
	if size == 0 {
		return "", fmt.Errorf("展开环境变量失败")
	}
	buffer := make([]uint16, size)
	size, err = windows.ExpandEnvironmentStrings(input, &buffer[0], size)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(windows.UTF16ToString(buffer[:size]), "\x00"), nil
}

func resolveWindowsExecutable(executable string) (string, error) {
	executable = strings.Trim(executable, `"`)
	if filepath.IsAbs(executable) {
		if info, err := os.Stat(executable); err == nil && !info.IsDir() {
			return executable, nil
		}
		return "", fmt.Errorf("可执行文件不存在: %s", executable)
	}
	return exec.LookPath(executable)
}

func windowsFileDescription(filename string) string {
	size, err := windows.GetFileVersionInfoSize(filename, nil)
	if err != nil || size == 0 {
		return ""
	}
	data := make([]byte, size)
	if err := windows.GetFileVersionInfo(filename, 0, uint32(len(data)), unsafe.Pointer(&data[0])); err != nil {
		return ""
	}
	block := unsafe.Pointer(&data[0])
	var translation unsafe.Pointer
	var translationSize uint32
	if err := windows.VerQueryValue(block, `\VarFileInfo\Translation`, unsafe.Pointer(&translation), &translationSize); err == nil && translationSize >= 4 {
		language := *(*uint16)(translation)
		codePage := *(*uint16)(unsafe.Add(translation, 2))
		if label := windowsFileDescriptionFromBlock(block, fmt.Sprintf(`\StringFileInfo%04x%04x\FileDescription`, language, codePage)); label != "" {
			return label
		}
	}
	return windowsFileDescriptionFromBlock(block, `\StringFileInfo\040904B0\FileDescription`)
}

func windowsFileDescriptionFromBlock(block unsafe.Pointer, subBlock string) string {
	var description unsafe.Pointer
	var size uint32
	if err := windows.VerQueryValue(block, subBlock, unsafe.Pointer(&description), &size); err != nil || size < 2 {
		return ""
	}
	return strings.TrimSpace(windows.UTF16ToString(unsafe.Slice((*uint16)(description), size/2)))
}

func windowsTerminalKind(consoleCLSID, terminalCLSID string) string {
	consoleCLSID = strings.ToUpper(strings.TrimSpace(consoleCLSID))
	terminalCLSID = strings.ToUpper(strings.TrimSpace(terminalCLSID))
	if consoleCLSID == windowsTerminalCLSID || terminalCLSID == windowsTerminalCLSID ||
		consoleCLSID == windowsTerminalCLSIDAlt || terminalCLSID == windowsTerminalCLSIDAlt {
		return "windows_terminal"
	}
	if consoleCLSID == consoleHostCLSID || terminalCLSID == consoleHostCLSID {
		return "console_host"
	}
	if (consoleCLSID == "" || consoleCLSID == automaticTerminalCLSID) &&
		(terminalCLSID == "" || terminalCLSID == automaticTerminalCLSID) {
		return "automatic"
	}
	return "registered"
}

func windowsTerminalInfo() (string, error) {
	app, err := resolveWindowsTerminal()
	if err != nil {
		return "", err
	}
	return app.label, nil
}

func openWindowsTerminal(workspace string) error {
	app, err := resolveWindowsTerminal()
	if err != nil {
		return err
	}
	args := app.args
	if app.windowsTerminal {
		args = append([]string{"-d", workspace}, args...)
	}
	return startWorkspaceProcess(workspace, app.executable, args...)
}

func resolveWindowsTerminal() (windowsTerminalApp, error) {
	consoleCLSID, terminalCLSID := readWindowsTerminalCLSIDs()
	switch windowsTerminalKind(consoleCLSID, terminalCLSID) {
	case "windows_terminal":
		path, err := findWindowsTerminal()
		if err != nil {
			return windowsTerminalApp{}, err
		}
		return windowsTerminalApp{label: "Windows Terminal", executable: path, windowsTerminal: true}, nil
	case "console_host":
		path, err := exec.LookPath("cmd.exe")
		if err != nil {
			return windowsTerminalApp{}, err
		}
		return windowsTerminalApp{label: "命令提示符", executable: path, args: []string{"/k"}}, nil
	case "automatic":
		if path, err := findWindowsTerminal(); err == nil {
			return windowsTerminalApp{label: "Windows Terminal", executable: path, windowsTerminal: true}, nil
		}
		path, err := exec.LookPath("cmd.exe")
		if err != nil {
			return windowsTerminalApp{}, err
		}
		return windowsTerminalApp{label: "命令提示符", executable: path, args: []string{"/k"}}, nil
	default:
		return windowsTerminalFromCLSID(terminalCLSID, consoleCLSID)
	}
}

func readWindowsTerminalCLSIDs() (string, string) {
	key, err := registry.OpenKey(registry.CURRENT_USER, `Console\%%Startup`, registry.QUERY_VALUE)
	if err != nil {
		return "", ""
	}
	defer key.Close()
	consoleCLSID, _, _ := key.GetStringValue("DelegationConsole")
	terminalCLSID, _, _ := key.GetStringValue("DelegationTerminal")
	return consoleCLSID, terminalCLSID
}

func windowsTerminalFromCLSID(terminalCLSID, consoleCLSID string) (windowsTerminalApp, error) {
	clsid := strings.TrimSpace(terminalCLSID)
	if clsid == "" || clsid == automaticTerminalCLSID {
		clsid = strings.TrimSpace(consoleCLSID)
	}
	if clsid == "" || clsid == automaticTerminalCLSID {
		return windowsTerminalApp{}, fmt.Errorf("未找到系统默认终端")
	}
	key, err := registry.OpenKey(registry.CLASSES_ROOT, `CLSID\`+clsid+`\LocalServer32`, registry.QUERY_VALUE)
	if err != nil {
		return windowsTerminalApp{}, err
	}
	defer key.Close()
	executable, _, err := key.GetStringValue("")
	if err != nil {
		return windowsTerminalApp{}, err
	}
	executable, err = expandWindowsEnvironment(executable)
	if err != nil {
		return windowsTerminalApp{}, err
	}
	executable, err = resolveWindowsExecutable(executable)
	if err != nil {
		return windowsTerminalApp{}, err
	}
	label := ""
	if nameKey, err := registry.OpenKey(registry.CLASSES_ROOT, `CLSID\`+clsid, registry.QUERY_VALUE); err == nil {
		label, _, _ = nameKey.GetStringValue("FriendlyAppName")
		nameKey.Close()
	}
	if label == "" {
		label = strings.TrimSuffix(filepath.Base(executable), filepath.Ext(executable))
	}
	return windowsTerminalApp{label: label, executable: executable}, nil
}

func findWindowsTerminal() (string, error) {
	if path, err := exec.LookPath("wt.exe"); err == nil {
		return path, nil
	}
	candidate := filepath.Join(os.Getenv("LOCALAPPDATA"), "Microsoft", "WindowsApps", "wt.exe")
	if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
		return candidate, nil
	}
	return "", fmt.Errorf("未找到 Windows Terminal")
}

func findGitBashWindows() (string, error) {
	for _, name := range []string{"git-bash.exe", "bash.exe"} {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	roots := []string{
		os.Getenv("ProgramFiles"),
		os.Getenv("ProgramFiles(x86)"),
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs"),
	}
	for _, root := range roots {
		if root == "" {
			continue
		}
		for _, relative := range []string{
			filepath.Join("Git", "git-bash.exe"),
			filepath.Join("Git", "bin", "bash.exe"),
		} {
			path := filepath.Join(root, relative)
			if info, err := os.Stat(path); err == nil && !info.IsDir() {
				return path, nil
			}
		}
	}
	return "", fmt.Errorf("未找到 Git Bash，请先安装 Git for Windows")
}

// openLocalFileDefaultApp 使用 ShellExecute 的默认 verb，避免命令 shell 对特殊路径进行二次解释。
func openLocalFileDefaultApp(workspace, absPath string) error {
	filePtr, err := windows.UTF16PtrFromString(absPath)
	if err != nil {
		return fmt.Errorf("路径无效: %w", err)
	}
	if err := windows.ShellExecute(0, nil, filePtr, nil, nil, 1); err != nil {
		return fmt.Errorf("无法调用系统默认程序打开文件（可能未安装对应的 Office/WPS/PDF 阅读器）: %w", err)
	}
	return nil
}

// revealLocalFile 将文件路径作为 /select, 的单一参数传给 Explorer，不经过 shell。
func revealLocalFile(workspace, absPath string) error {
	command := exec.Command("explorer.exe", "/select,"+absPath)
	command.Dir = workspace
	return startDetachedProcess(command)
}

// holdWorkspaceFileHandle 额外持有不含 FILE_SHARE_DELETE 的句柄，确保核验后到启动或复制完成前不能被改名或替换。
func holdWorkspaceFileHandle(absPath string) (*os.File, error) {
	pathPtr, err := windows.UTF16PtrFromString(absPath)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(pathPtr, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(handle), absPath), nil
}
