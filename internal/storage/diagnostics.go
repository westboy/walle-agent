package storage

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

const maxDiagnosticErrorRunes = 1024

var diagnosticErrorRedactions = []struct {
	pattern     *regexp.Regexp
	replacement string
}{
	{regexp.MustCompile(`(?i)\b(?:https?|wss?)://[^\s"'<>]+`), "[url]"},
	{regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+`), "Bearer [redacted]"},
	{regexp.MustCompile(`(?i)\b(?:api[_-]?key|access[_-]?token|refresh[_-]?token|token|authorization|secret|password|passwd|cookie|message|body|response|content|output|prompt|completion|stdout|stderr|tool[_-]?output|result)"?\s*[:=]\s*(?:"[^"]*"|'[^']*'|[^\s,;]+)`), "${1}=[redacted]"},
	{regexp.MustCompile(`\b(?:sk|ghp|github_pat|xox[baprs])-[A-Za-z0-9._-]{8,}`), "[redacted]"},
	{regexp.MustCompile(`(?i)\b[A-Z]:[\\/][^\s"'<>;,)]+`), "[path]"},
	{regexp.MustCompile(`\\\\[^\s"'<>;,)]+`), "[path]"},
	{regexp.MustCompile(`"[^"\n]*[\\/][^"\n]*"|'[^'\n]*[\\/][^'\n]*'`), "[path]"},
	{regexp.MustCompile(`(?:[A-Za-z]:)?(?:[\w.@+-]+[\\/])+[\w.@+-]*`), "[path]"},
	{regexp.MustCompile(`(^|[^\w.])(/(?:[^\s/]+/)*[^\s/]+)`), "${1}[path]"},
	{regexp.MustCompile(`(?i)\b(?:exec|command|cmd|args?)\s*[:=]\s*(?:"[^"]*"|'[^']*'|[^\n;:]+)`), "${1}=[redacted]"},
	{regexp.MustCompile(`(?i)\b(?:select\s+.+\s+from|insert\s+into|update\s+.+\s+set|delete\s+from)\b[^\n;:]+`), "[sql]"},
	{regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}(?::\d+)?\b`), "[address]"},
	{regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`), "[email]"},
}

// DatabaseErrorCode 提取 SQLite 驱动暴露的数值错误码；调用方可在清理后保留底层错误文本。
// 遍历业务分类链与 DiagnosticCause 诊断链两条通道，避免分类包装隔离 cause 后丢失 sqlite_code。
func DatabaseErrorCode(err error) (int, bool) {
	var coded interface{ Code() int }
	if !DiagnosticErrorAs(err, &coded) {
		return 0, false
	}
	return coded.Code(), true
}

// retryableSQLiteBusyError 仅识别 SQLite 的瞬时写锁竞争；其他存储错误必须保留原分类。
func retryableSQLiteBusyError(err error) bool {
	var coded interface{ Code() int }
	if !errors.As(err, &coded) {
		return false
	}
	switch coded.Code() & 0xff {
	case 5, 6: // SQLITE_BUSY / SQLITE_LOCKED
		return true
	default:
		return false
	}
}

// DatabaseErrorKind 把 SQLite 主错误码映射为固定类别，扩展码只用于数值字段。
func DatabaseErrorKind(code int) string {
	switch code & 0xff {
	case 1:
		return "sqlite_error"
	case 2:
		return "sqlite_internal"
	case 3:
		return "sqlite_permission"
	case 4:
		return "sqlite_abort"
	case 5:
		return "sqlite_busy"
	case 6:
		return "sqlite_locked"
	case 7:
		return "sqlite_no_memory"
	case 8:
		return "sqlite_readonly"
	case 9:
		return "sqlite_interrupt"
	case 10:
		return "sqlite_ioerr"
	case 11:
		return "sqlite_corrupt"
	case 12:
		return "sqlite_not_found"
	case 13:
		return "sqlite_full"
	case 14:
		return "sqlite_cant_open"
	case 15:
		return "sqlite_protocol"
	case 16:
		return "sqlite_empty"
	case 17:
		return "sqlite_schema"
	case 18:
		return "sqlite_too_big"
	case 19:
		return "sqlite_constraint"
	case 20:
		return "sqlite_mismatch"
	case 21:
		return "sqlite_misuse"
	case 22:
		return "sqlite_no_lfs"
	case 23:
		return "sqlite_auth"
	case 24:
		return "sqlite_format"
	case 25:
		return "sqlite_range"
	case 26:
		return "sqlite_not_a_database"
	default:
		return "sqlite_unknown"
	}
}

// DiagnosticErrorText 保留错误链中有诊断价值的文本，并在写入日志前清理凭据、地址、路径、命令和 SQL。
func DiagnosticErrorText(err error) string {
	if err == nil {
		return ""
	}
	messages := collectDiagnosticErrorMessages(err, 0, nil)
	parts := make([]string, 0, len(messages))
	for _, message := range messages {
		text := sanitizeDiagnosticErrorText(message)
		if text == "" {
			continue
		}
		duplicate := false
		for _, existing := range parts {
			if strings.Contains(existing, text) {
				duplicate = true
				break
			}
		}
		if duplicate {
			continue
		}
		parts = append(parts, text)
		if len(parts) == 6 {
			break
		}
	}
	if len(parts) == 0 {
		return "[redacted]"
	}
	return truncateDiagnosticErrorText(strings.Join(parts, " | "))
}

// DiagnosticErrorChain 返回错误链的类型名（含 DiagnosticCause 诊断链），兼容 errors.Join 并限制日志长度。
func DiagnosticErrorChain(err error, limit int) []string {
	if err == nil || limit <= 0 {
		return nil
	}
	chain := make([]string, 0, limit)
	for _, node := range diagnosticErrorNodes(err, limit) {
		chain = append(chain, fmt.Sprintf("%T", node))
	}
	return chain
}

// TaskConflictDetails 提取任务修订冲突的安全数值，不暴露查询语句或宿主路径。
func TaskConflictDetails(err error) (expected, actual int64, ok bool) {
	var conflict *TaskConflictError
	if !DiagnosticErrorAs(err, &conflict) {
		return 0, 0, false
	}
	return conflict.ExpectedRevision, conflict.ActualRevision, true
}

// DiagnosticErrorAs 沿标准错误链与 DiagnosticCause 诊断链查找目标类型。
// 供日志与诊断字段提取内层 typed 错误（如 *openai.Error、net.Error、*TaskConflictError），不参与业务 errors.Is 分类。
func DiagnosticErrorAs(err error, target any) bool {
	if err == nil || target == nil {
		return false
	}
	for _, node := range diagnosticErrorNodes(err, 64) {
		if errors.As(node, target) {
			return true
		}
	}
	return false
}

// DiagnosticErrorIs 沿标准错误链与 DiagnosticCause 诊断链匹配哨兵错误。
// 分类包装（如 OperationEvidenceError）通过隔离 Unwrap 避免内层超时/冲突污染业务分类，
// 诊断字段仍必须识别内层根因类别，否则会与 error_chain 自相矛盾（§4.1、§4.2）。
func DiagnosticErrorIs(err error, target error) bool {
	if err == nil || target == nil {
		return false
	}
	for _, node := range diagnosticErrorNodes(err, 64) {
		if errors.Is(node, target) {
			return true
		}
	}
	return false
}

// diagnosticCauseOf 读取分类包装通过 DiagnosticCause() 单独暴露的底层原因。
func diagnosticCauseOf(err error) error {
	if withCause, ok := err.(interface{ DiagnosticCause() error }); ok {
		return withCause.DiagnosticCause()
	}
	return nil
}

func diagnosticErrorNodes(err error, limit int) []error {
	if err == nil || limit <= 0 {
		return nil
	}
	nodes := make([]error, 0, min(limit, 16))
	var visit func(error, int)
	visit = func(current error, depth int) {
		if current == nil || len(nodes) >= limit || depth > 16 {
			return
		}
		nodes = append(nodes, current)
		if multi, ok := current.(interface{ Unwrap() []error }); ok {
			for _, child := range multi.Unwrap() {
				visit(child, depth+1)
			}
		} else {
			visit(errors.Unwrap(current), depth+1)
		}
		// 诊断 cause 单独作为子分支遍历，避免分类包装因 Unwrap 隔离 cause 后丢失底层根因。
		if cause := diagnosticCauseOf(current); cause != nil {
			visit(cause, depth+1)
		}
	}
	visit(err, 0)
	return nodes
}

func collectDiagnosticErrorMessages(err error, depth int, messages []string) []string {
	if err == nil || depth > 16 || len(messages) >= 8 {
		return messages
	}
	messages = append(messages, err.Error())
	if multi, ok := err.(interface{ Unwrap() []error }); ok {
		for _, child := range multi.Unwrap() {
			if len(messages) >= 8 {
				break
			}
			messages = collectDiagnosticErrorMessages(child, depth+1, messages)
		}
	} else {
		messages = collectDiagnosticErrorMessages(errors.Unwrap(err), depth+1, messages)
	}
	if cause := diagnosticCauseOf(err); cause != nil && len(messages) < 8 {
		messages = collectDiagnosticErrorMessages(cause, depth+1, messages)
	}
	return messages
}

func sanitizeDiagnosticErrorText(text string) string {
	text = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, text)
	for _, rule := range diagnosticErrorRedactions {
		text = rule.pattern.ReplaceAllString(text, rule.replacement)
	}
	return strings.TrimSpace(strings.Join(strings.Fields(text), " "))
}

func truncateDiagnosticErrorText(text string) string {
	if utf8.RuneCountInString(text) <= maxDiagnosticErrorRunes {
		return text
	}
	return string([]rune(text)[:maxDiagnosticErrorRunes]) + "…"
}
