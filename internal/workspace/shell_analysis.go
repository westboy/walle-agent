package workspace

import (
	"errors"
	"path/filepath"
	"runtime"
	"strings"
)

// ShellReadOnlyVerdict 是一次 Shell 命令只读分类的结果。
// ReadOnly 为 true 时表示命令属于已确认的单一、无副作用白名单命令。
type ShellReadOnlyVerdict struct {
	ReadOnly bool
	Reason   string
}

// shellReadOnlyForbidden 列出只读白名单命令中绝不允许出现的字符。
// 覆盖 POSIX 与 Windows CMD 的重定向、管道、串联、变量展开、通配符与转义，
// 避免两种解释器的语义差异被用来绕过分类。
const shellReadOnlyForbidden = "|&;<>$`%!^(){}[]*?~#:\\\n\r\x00"

// shellReadOnlyRule 描述单个只读白名单命令允许的参数形态。
type shellReadOnlyRule struct {
	flags   string // 允许的单字母短选项
	value   bool   // 允许纯数字参数（如 head -n 20）
	paths   bool   // 允许工作区相对路径参数
	anyText bool   // 允许任意已通过字符过滤的文本参数（echo）
}

var shellReadOnlyRules = map[string]shellReadOnlyRule{
	"ls":       {flags: "la1hRrStFdA", paths: true},
	"dir":      {flags: "la1hRrStFdbasowpt", paths: true},
	"cat":      {flags: "nbEATvse", paths: true},
	"type":     {paths: true},
	"head":     {flags: "nc", value: true, paths: true},
	"tail":     {flags: "nc", value: true, paths: true},
	"wc":       {flags: "lwcmL", paths: true},
	"pwd":      {},
	"whoami":   {},
	"hostname": {},
	"uname":    {flags: "asrmnvo"},
	"date":     {},
	"echo":     {anyText: true},
	"ver":      {},
}

// shellVersionQueries 只允许这些工具用固定参数查询版本。
var shellVersionQueries = map[string]string{
	"go":      "version",
	"node":    "--version",
	"git":     "--version",
	"npm":     "--version",
	"pnpm":    "--version",
	"python":  "--version",
	"python3": "--version",
}

// ClassifyShellReadOnly 判断命令是否属于已确认的只读白名单。
// 只接受单一简单命令；workspace 与 dir 用于拒绝越界路径与符号链接逃逸。
func ClassifyShellReadOnly(workspace, dir, command string) ShellReadOnlyVerdict {
	if strings.TrimSpace(command) == "" {
		return ShellReadOnlyVerdict{Reason: "命令为空"}
	}
	if strings.IndexAny(command, shellReadOnlyForbidden) >= 0 {
		return ShellReadOnlyVerdict{Reason: "命令包含 Shell 语法字符"}
	}
	tokens, err := splitSimpleShellCommand(command)
	if err != nil || len(tokens) == 0 {
		return ShellReadOnlyVerdict{Reason: "命令无法解析为单一简单命令"}
	}
	executable := strings.ToLower(strings.TrimSuffix(tokens[0], ".exe"))
	if executable == "" || strings.ContainsAny(executable, "/\\") {
		return ShellReadOnlyVerdict{Reason: "命令必须是白名单内的可执行名"}
	}
	if versionArg, ok := shellVersionQueries[executable]; ok {
		if len(tokens) == 2 && tokens[1] == versionArg {
			return ShellReadOnlyVerdict{ReadOnly: true, Reason: "只读版本查询"}
		}
		return ShellReadOnlyVerdict{Reason: "版本查询只允许固定参数"}
	}
	rule, ok := shellReadOnlyRules[executable]
	if !ok {
		return ShellReadOnlyVerdict{Reason: "命令不在只读白名单"}
	}
	for _, token := range tokens[1:] {
		if !shellReadOnlyArgAllowed(rule, token, workspace, dir) {
			return ShellReadOnlyVerdict{Reason: "参数不在只读白名单"}
		}
	}
	return ShellReadOnlyVerdict{ReadOnly: true, Reason: "只读白名单命令"}
}

func shellReadOnlyArgAllowed(rule shellReadOnlyRule, token, workspace, dir string) bool {
	if token == "" {
		return rule.anyText
	}
	if strings.HasPrefix(token, "-") {
		if token == "-" {
			return rule.paths
		}
		if token == "--help" || token == "--version" {
			return true
		}
		return shellFlagLettersAllowed(strings.TrimPrefix(token, "-"), rule.flags)
	}
	if runtime.GOOS == "windows" && strings.HasPrefix(token, "/") {
		return shellFlagLettersAllowed(strings.TrimPrefix(token, "/"), rule.flags)
	}
	if rule.anyText {
		return true
	}
	if rule.value && shellDigits(token) {
		return true
	}
	if rule.paths {
		return shellPathArgWithinWorkspace(workspace, dir, token)
	}
	return false
}

func shellFlagLettersAllowed(letters, allowed string) bool {
	if letters == "" || allowed == "" {
		return false
	}
	for i := 0; i < len(letters); i++ {
		if strings.IndexByte(allowed, letters[i]) < 0 {
			return false
		}
	}
	return true
}

func shellDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// shellPathArgWithinWorkspace 只接受工作区相对路径参数，并拒绝符号链接或 Junction 逃逸。
func shellPathArgWithinWorkspace(workspace, dir, arg string) bool {
	if arg == "." {
		return true
	}
	if strings.HasPrefix(arg, "/") || strings.HasPrefix(arg, "\\") {
		return false
	}
	path := filepath.FromSlash(arg)
	if filepath.IsAbs(path) || filepath.VolumeName(path) != "" {
		return false
	}
	for _, segment := range strings.FieldsFunc(arg, func(r rune) bool { return r == '/' || r == '\\' }) {
		if segment == ".." {
			return false
		}
	}
	canonicalWorkspace, _, err := CanonicalizeDirectory(workspace)
	if err != nil {
		return false
	}
	if rel, err := filepath.Rel(canonicalWorkspace, dir); err != nil || !filepath.IsLocal(rel) {
		return false
	}
	candidate := filepath.Join(dir, path)
	if rel, err := filepath.Rel(canonicalWorkspace, candidate); err != nil || !filepath.IsLocal(rel) {
		return false
	}
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		// 目标不存在时命令会自然失败，不会读到工作区外的内容。
		return true
	}
	rel, err := filepath.Rel(canonicalWorkspace, resolved)
	return err == nil && filepath.IsLocal(rel)
}

// splitSimpleShellCommand 按空白切分单一简单命令，仅把引号当作分组。
// 调用前已拒绝全部 Shell 语法字符，因此引号内不会发生变量展开或重定向。
func splitSimpleShellCommand(command string) ([]string, error) {
	tokens := make([]string, 0, 8)
	var current strings.Builder
	var quote byte
	inToken := false
	for i := 0; i < len(command); i++ {
		char := command[i]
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
			inToken = true
		case ' ', '\t':
			if inToken {
				tokens = append(tokens, current.String())
				current.Reset()
				inToken = false
			}
		default:
			current.WriteByte(char)
			inToken = true
		}
	}
	if quote != 0 {
		return nil, errors.New("引号未闭合")
	}
	if inToken {
		tokens = append(tokens, current.String())
	}
	return tokens, nil
}
