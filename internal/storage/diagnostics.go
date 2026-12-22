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
func DatabaseErrorCode(err error) (int, bool) {
	var coded interface{ Code() int }
	if !errors.As(err, &coded) {
		return 0, false
	}
	return coded.Code(), true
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

// DiagnosticErrorChain 返回错误链的类型名，兼容 errors.Join 并限制日志长度。
func DiagnosticErrorChain(err error, limit int) []string {
	if err == nil || limit <= 0 {
		return nil
	}
	chain := make([]string, 0, limit)
	var visit func(error, int)
	visit = func(cause error, depth int) {
		if cause == nil || len(chain) >= limit || depth > 16 {
			return
		}
		chain = append(chain, fmt.Sprintf("%T", cause))
		if multi, ok := cause.(interface{ Unwrap() []error }); ok {
			for _, child := range multi.Unwrap() {
				if len(chain) >= limit {
					break
				}
				visit(child, depth+1)
			}
			return
		}
		visit(errors.Unwrap(cause), depth+1)
	}
	visit(err, 0)
	return chain
}

// TaskConflictDetails 提取任务修订冲突的安全数值，不暴露查询语句或宿主路径。
func TaskConflictDetails(err error) (expected, actual int64, ok bool) {
	var conflict *TaskConflictError
	if !errors.As(err, &conflict) {
		return 0, 0, false
	}
	return conflict.ExpectedRevision, conflict.ActualRevision, true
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
		return messages
	}
	return collectDiagnosticErrorMessages(errors.Unwrap(err), depth+1, messages)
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
