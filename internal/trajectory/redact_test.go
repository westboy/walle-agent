package trajectory

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRedactSensitiveTextPreservesCommandDiagnostics(t *testing.T) {
	input := `git diff --check failed: src/main.go:12: trailing whitespace; API_KEY=sk-123456789abcdef; ` +
		`curl -H "Authorization: Bearer abcdef123456" -H "Authorization: Basic basic-secret" "https://example.com/v1?token=query-secret&mode=full"`
	got := redactSensitiveText(input)
	for _, unwanted := range []string{"sk-123456789abcdef", "abcdef123456", "basic-secret", "query-secret"} {
		if strings.Contains(got, unwanted) {
			t.Fatalf("credential %q leaked: %q", unwanted, got)
		}
	}
	for _, want := range []string{"git diff --check", "src/main.go:12", "trailing whitespace", "https://example.com/v1", "mode=full", "[redacted]"} {
		if !strings.Contains(got, want) {
			t.Fatalf("diagnostic context %q missing: %q", want, got)
		}
	}
}

func TestSanitizePayloadRedactsNestedCredentialsWithoutMutatingSource(t *testing.T) {
	source := map[string]any{
		"input":      json.RawMessage(`{"command":"git status","api_key":"json-secret","nested":{"password":"nested-secret"}}`),
		"output":     "exit_code=1\npassword=output-secret\nfatal: not a git repository",
		"durationMs": 12,
	}
	got, ok := sanitizePayload(source).(map[string]any)
	if !ok {
		t.Fatalf("sanitized payload type = %T", sanitizePayload(source))
	}
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	text := string(encoded)
	for _, unwanted := range []string{"json-secret", "nested-secret", "output-secret"} {
		if strings.Contains(text, unwanted) {
			t.Fatalf("credential %q leaked: %s", unwanted, text)
		}
	}
	for _, want := range []string{"git status", "exit_code=1", "fatal: not a git repository", "[redacted]"} {
		if !strings.Contains(text, want) {
			t.Fatalf("diagnostic context %q missing: %s", want, text)
		}
	}
	if !strings.Contains(source["output"].(string), "output-secret") {
		t.Fatal("sanitizer mutated the source payload")
	}
}

func TestRedactSensitiveTextHandlesURLUsersAndPrivateKeys(t *testing.T) {
	input := "postgres://alice:db-password@localhost:5432/app\n-----BEGIN PRIVATE KEY-----\nprivate-body\n-----END PRIVATE KEY-----"
	got := redactSensitiveText(input)
	for _, unwanted := range []string{"alice:db-password", "private-body"} {
		if strings.Contains(got, unwanted) {
			t.Fatalf("sensitive value %q leaked: %q", unwanted, got)
		}
	}
	if !strings.Contains(got, "postgres://[redacted]@localhost:5432/app") || !strings.Contains(got, "[redacted private key]") {
		t.Fatalf("unexpected redaction: %q", got)
	}
}

func TestSanitizePayloadHandlesTypedEventPayloads(t *testing.T) {
	type typedPayload struct {
		Text string `json:"text"`
	}
	got := SanitizePayload(typedPayload{Text: "token=typed-secret\nkeep this diagnostic line"})
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	text := string(encoded)
	if strings.Contains(text, "typed-secret") || !strings.Contains(text, "keep this diagnostic line") || !strings.Contains(text, "[redacted]") {
		t.Fatalf("typed payload was not safely sanitized: %s", text)
	}
}
