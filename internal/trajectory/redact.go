package trajectory

import (
	"encoding/json"
	"regexp"
	"strings"
)

var authorizationRedaction = regexp.MustCompile(`(?i)\b(Authorization\s*[:=]\s*)(?:(Bearer|Basic)\s+)?([A-Za-z0-9._~+/=-]+)`)

var sensitiveTextRedactions = []struct {
	pattern     *regexp.Regexp
	replacement string
}{
	{regexp.MustCompile(`(?s)-----BEGIN [^-]*PRIVATE KEY-----.*?-----END [^-]*PRIVATE KEY-----`), "[redacted private key]"},
	{regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://)[^/\s:@]+:[^/\s@]+@`), "${1}[redacted]@"},
	{regexp.MustCompile(`(?i)([?&](?:api[_-]?key|access[_-]?token|refresh[_-]?token|auth[_-]?token|token|secret|password|passwd|sig|signature|key)=)[^&\s"'<>]+`), "${1}[redacted]"},
	{regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+`), "Bearer [redacted]"},
	{regexp.MustCompile(`(?i)("(?:api[_-]?key|access[_-]?token|refresh[_-]?token|auth[_-]?token|client[_-]?secret|private[_-]?key|password|passwd|secret|token|authorization|cookie)"\s*:\s*)"(?:\\.|[^"\\])*"`), `${1}"[redacted]"`},
	{regexp.MustCompile(`(?i)('(?:api[_-]?key|access[_-]?token|refresh[_-]?token|auth[_-]?token|client[_-]?secret|private[_-]?key|password|passwd|secret|token|authorization|cookie)'\s*:\s*)'(?:\\.|[^'\\])*'`), `${1}'[redacted]'`},
	{regexp.MustCompile(`(?i)\b(api[_-]?key|access[_-]?token|refresh[_-]?token|auth[_-]?token|client[_-]?secret|private[_-]?key|password|passwd|secret|token|cookie)\b\s*[:=]\s*(?:"[^"]*"|'[^']*'|[^\s,;}\]]+)`), `${1}=[redacted]`},
	{regexp.MustCompile(`\b(?:sk|ghp|github_pat|xox[baprs])-[A-Za-z0-9._-]{8,}`), "[redacted]"},
	{regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{20,}\b`), "[redacted]"},
	{regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`), "[redacted]"},
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`), "[redacted]"},
}

// RedactSensitiveText 只替换可识别的凭据，保留命令、路径、退出码和错误正文供本机排查。
func RedactSensitiveText(text string) string {
	text = authorizationRedaction.ReplaceAllStringFunc(text, func(match string) string {
		parts := authorizationRedaction.FindStringSubmatch(match)
		if len(parts) != 4 {
			return match
		}
		scheme := ""
		if parts[2] != "" {
			scheme = parts[2] + " "
		}
		return parts[1] + scheme + "[redacted]"
	})
	for _, rule := range sensitiveTextRedactions {
		text = rule.pattern.ReplaceAllString(text, rule.replacement)
	}
	return text
}

func redactSensitiveText(text string) string { return RedactSensitiveText(text) }

// SanitizePayload 先把任意 payload 归一化为 JSON 数据，再递归清理明确凭据。
// 这样结构化事件类型与 map 载荷走同一套脱敏规则，且不修改调用方持有的实时事件对象。
func SanitizePayload(payload any) any {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return payload
	}
	decoded, err := decodePayload(encoded)
	if err != nil {
		return payload
	}
	return sanitizePayload(decoded)
}

// sanitizePayload 递归清理事件载荷中的凭据；不修改调用方持有的实时事件对象。
func sanitizePayload(payload any) any {
	switch value := payload.(type) {
	case string:
		return redactSensitiveText(value)
	case json.RawMessage:
		decoded, err := decodePayload(value)
		if err != nil {
			return redactSensitiveText(string(value))
		}
		return sanitizePayload(decoded)
	case map[string]any:
		clean := make(map[string]any, len(value))
		for key, item := range value {
			if isSensitiveKey(key) {
				clean[key] = "[redacted]"
				continue
			}
			clean[key] = sanitizePayload(item)
		}
		return clean
	case []any:
		clean := make([]any, len(value))
		for i, item := range value {
			clean[i] = sanitizePayload(item)
		}
		return clean
	default:
		return payload
	}
}

func isSensitiveKey(key string) bool {
	normalized := strings.NewReplacer("-", "", "_", "", " ", "").Replace(strings.ToLower(key))
	switch normalized {
	case "apikey", "accesstoken", "refreshtoken", "authtoken", "token", "authorization", "secret", "clientsecret", "privatekey", "password", "passwd", "cookie", "setcookie", "credential", "credentials":
		return true
	default:
		return false
	}
}

func decodePayload(raw []byte) (any, error) {
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}
