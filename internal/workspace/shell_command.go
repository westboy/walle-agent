package workspace

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
)

var packageManagerExecutables = map[string]string{
	"npm":  "npm",
	"pnpm": "pnpm",
	"yarn": "yarn",
	"bun":  "bun",
}

// HostExecutableChecker 在 Shell 启动前复核已知 CLI；未知命令必须放行。
type HostExecutableChecker interface {
	CheckExecutable(context.Context, string) error
}

// ValidateShellCommand 在进程启动前识别常见包管理器冲突，并给出可执行的纠正建议。
func ValidateShellCommand(workspace, dir, command string) error {
	return validateShellCommand(context.Background(), workspace, dir, command, false, nil)
}

// ValidateShellCommandWithHost 在既有目录和包管理器校验之外复核已知宿主机工具。
func ValidateShellCommandWithHost(ctx context.Context, workspace, dir, command string, checker HostExecutableChecker) error {
	return validateShellCommand(ctx, workspace, dir, command, false, checker)
}

// ValidateFullAccessShellCommand 保留单轮完全访问的宿主目录语义，同时仍校验工作区内项目工具链。
func ValidateFullAccessShellCommand(workspace, dir, command string) error {
	return validateShellCommand(context.Background(), workspace, dir, command, true, nil)
}

// ValidateFullAccessShellCommandWithHost 保留完全访问目录语义，并复核已知宿主机工具。
func ValidateFullAccessShellCommandWithHost(ctx context.Context, workspace, dir, command string, checker HostExecutableChecker) error {
	return validateShellCommand(ctx, workspace, dir, command, true, checker)
}

func validateShellCommand(ctx context.Context, workspace, dir, command string, allowOutsideDirectories bool, checker HostExecutableChecker) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	canonicalWorkspace, _, err := CanonicalizeDirectory(workspace)
	if err != nil {
		return err
	}
	canonicalDir, _, err := CanonicalizeDirectory(dir)
	if err != nil {
		return err
	}
	relativeDir, err := filepath.Rel(canonicalWorkspace, canonicalDir)
	if err != nil || !filepath.IsLocal(relativeDir) {
		return ErrInvalidProjectDirectory
	}
	currentDir := canonicalDir
	checkHost := func(name string) error {
		if checker == nil {
			return nil
		}
		return checker.CheckExecutable(ctx, name)
	}
	for _, segment := range splitShellSegments(command) {
		tokens := tokenizeShellSegment(segment)
		if len(tokens) == 0 {
			continue
		}
		index := shellCommandTokenIndex(tokens)
		if index >= len(tokens) {
			continue
		}
		executable := shellExecutableName(tokens[index])
		if executable == "cd" || executable == "pushd" {
			nextDir, resolveErr := resolveShellDirectory(canonicalWorkspace, currentDir, tokens[index+1:], allowOutsideDirectories)
			if resolveErr != nil {
				return resolveErr
			}
			currentDir = nextDir
			continue
		}
		if nested, ok := nestedShellCommand(executable, tokens[index+1:]); ok {
			if err := checkHost(executable); err != nil {
				return err
			}
			if err := validateShellCommand(ctx, canonicalWorkspace, currentDir, nested, allowOutsideDirectories, checker); err != nil {
				return err
			}
			continue
		}
		manager := packageManagerExecutables[executable]
		if manager == "" {
			if err := checkHost(executable); err != nil {
				return err
			}
			continue
		}
		args := tokens[index+1:]
		if packageManagerInfoCommand(args) {
			if err := checkHost(executable); err != nil {
				return err
			}
			continue
		}
		targetDir, resolveErr := packageManagerTargetDirectory(canonicalWorkspace, currentDir, args, allowOutsideDirectories)
		if resolveErr != nil {
			return resolveErr
		}
		if allowOutsideDirectories {
			if _, err := RelativeProjectPath(canonicalWorkspace, targetDir); err != nil {
				if err := checkHost(executable); err != nil {
					return err
				}
				continue
			}
		}
		profiles, detectErr := DetectProjectAt(canonicalWorkspace, targetDir)
		if detectErr != nil {
			return detectErr
		}
		profile := nodeProjectProfile(profiles)
		if profile == nil || profile.PackageManager == "" || profile.PackageManager == manager {
			if err := checkHost(executable); err != nil {
				return err
			}
			continue
		}
		displayPath, _ := RelativeProjectPath(canonicalWorkspace, targetDir)
		suggestion := profile.PackageManager
		if commandArgs := packageManagerArgsWithoutDirectory(args); len(commandArgs) > 0 {
			suggestion += " " + strings.Join(commandArgs, " ")
		}
		return fmt.Errorf("%w: 项目 %q 声明使用 %s（%s），但命令使用 %s。请在 cwd=%q 下执行 %q", ErrPackageManagerMismatch, displayPath, profile.PackageManager, profile.PackageManagerEvidence, manager, displayPath, suggestion)
	}
	return nil
}

func nodeProjectProfile(profiles []ProjectProfile) *ProjectProfile {
	for i := range profiles {
		if profiles[i].Kind == "node" {
			return &profiles[i]
		}
	}
	return nil
}

func packageManagerInfoCommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "-v", "--version", "-h", "--help":
		return true
	default:
		return false
	}
}

func packageManagerTargetDirectory(workspace, currentDir string, args []string, allowOutsideDirectories bool) (string, error) {
	target := currentDir
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "-") {
			break
		}
		switch arg {
		case "--dir", "-C", "--cwd", "--prefix":
			if i+1 >= len(args) {
				return "", fmt.Errorf("包管理器目录参数缺少值")
			}
			resolved, err := resolveShellDirectory(workspace, currentDir, []string{args[i+1]}, allowOutsideDirectories)
			if err != nil {
				return "", err
			}
			target = resolved
			i++
		}
	}
	return target, nil
}

// packageManagerArgsWithoutDirectory 移除已计入 cwd 的目录参数，避免建议命令重复拼接项目路径。
func packageManagerArgsWithoutDirectory(args []string) []string {
	filtered := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--dir", "-C", "--cwd", "--prefix":
			if i+1 < len(args) {
				i++
			}
			continue
		}
		filtered = append(filtered, arg)
		if !strings.HasPrefix(arg, "-") {
			filtered = append(filtered, args[i+1:]...)
			break
		}
	}
	return filtered
}

func resolveShellDirectory(workspace, currentDir string, args []string, allowOutsideDirectories bool) (string, error) {
	values := make([]string, 0, len(args))
	for _, arg := range args {
		if arg == "/d" || arg == "-L" || arg == "-P" {
			continue
		}
		values = append(values, arg)
	}
	if len(values) == 0 {
		return currentDir, nil
	}
	value := values[0]
	if filepath.IsAbs(value) {
		if !allowOutsideDirectories {
			return "", fmt.Errorf("%w: Shell 目录参数必须是工作区相对路径", ErrInvalidProjectDirectory)
		}
		canonical, _, err := CanonicalizeDirectory(value)
		if err != nil {
			return currentDir, nil
		}
		return canonical, nil
	}
	candidate := filepath.Join(currentDir, filepath.FromSlash(value))
	relative, err := filepath.Rel(workspace, candidate)
	if err != nil || !filepath.IsLocal(relative) {
		if !allowOutsideDirectories {
			return "", fmt.Errorf("%w: Shell 目录参数超出工作区", ErrInvalidProjectDirectory)
		}
		canonical, _, canonicalErr := CanonicalizeDirectory(candidate)
		if canonicalErr != nil {
			return currentDir, nil
		}
		return canonical, nil
	}
	return ResolveProjectDirectory(workspace, relative)
}

func splitShellSegments(command string) []string {
	segments := make([]string, 0, 4)
	start := 0
	var quote byte
	escaped := false
	for i := 0; i < len(command); i++ {
		char := command[i]
		if escaped {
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
			}
			continue
		}
		switch char {
		case '\'', '"':
			quote = char
		case '&', '|', ';', '\n', '\r':
			end := i
			if (char == '&' || char == '|') && i+1 < len(command) && command[i+1] == char {
				i++
			}
			segments = append(segments, command[start:end])
			start = i + 1
		}
	}
	segments = append(segments, command[start:])
	return segments
}

func tokenizeShellSegment(segment string) []string {
	tokens := make([]string, 0, 8)
	var current strings.Builder
	var quote byte
	flush := func() {
		if current.Len() > 0 {
			tokens = append(tokens, current.String())
			current.Reset()
		}
	}
	for i := 0; i < len(segment); i++ {
		char := segment[i]
		if quote != 0 {
			if char == quote {
				quote = 0
				continue
			}
			current.WriteByte(char)
			continue
		}
		switch char {
		case '\'', '"':
			quote = char
		case ' ', '\t':
			flush()
		default:
			current.WriteByte(char)
		}
	}
	flush()
	return tokens
}

func shellCommandTokenIndex(tokens []string) int {
	index := 0
	for index < len(tokens) {
		token := tokens[index]
		if shellEnvironmentAssignment(token) {
			index++
			continue
		}
		switch shellExecutableName(token) {
		case "sudo":
			index++
			for index < len(tokens) && strings.HasPrefix(tokens[index], "-") {
				index++
			}
			continue
		case "env", "command", "exec", "time":
			index++
			continue
		default:
			return index
		}
	}
	return index
}

func shellEnvironmentAssignment(token string) bool {
	index := strings.IndexByte(token, '=')
	if index <= 0 {
		return false
	}
	for i, char := range token[:index] {
		if char == '_' || char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || i > 0 && char >= '0' && char <= '9' {
			continue
		}
		return false
	}
	return true
}

func shellExecutableName(token string) string {
	token = strings.ToLower(strings.TrimSpace(token))
	token = strings.Trim(token, `"'`)
	base := filepath.Base(token)
	for _, suffix := range []string{".exe", ".cmd", ".bat", ".com"} {
		base = strings.TrimSuffix(base, suffix)
	}
	return base
}

func nestedShellCommand(executable string, args []string) (string, bool) {
	switch executable {
	case "sh", "bash", "zsh", "powershell", "pwsh", "cmd":
	default:
		return "", false
	}
	for i, arg := range args {
		switch strings.ToLower(arg) {
		case "-c", "/c", "-command", "--command":
			if i+1 < len(args) {
				return args[i+1], true
			}
		}
	}
	if executable == "cmd" && len(args) > 0 {
		return strings.Join(args, " "), true
	}
	return "", false
}
