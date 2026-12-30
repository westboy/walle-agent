package browser

import "testing"

func TestNormalizePageURL(t *testing.T) {
	valid := map[string]string{
		"":                           "about:blank",
		"about:blank":                "about:blank",
		"example.com":                "https://example.com",
		"example.com/a?b=1":          "https://example.com/a?b=1",
		"http://localhost:8080/path": "http://localhost:8080/path",
		"https://example.com":        "https://example.com",
	}
	for input, want := range valid {
		got, err := normalizePageURL(input)
		if err != nil || got != want {
			t.Fatalf("normalizePageURL(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
	invalid := []string{
		"javascript:alert(1)",
		"file:///C:/Windows/win.ini",
		"data:text/html,hello",
		"chrome://settings",
		"https://user:pass@example.com",
		"https://",
		"https://example.com\nbad",
	}
	for _, input := range invalid {
		if _, err := normalizePageURL(input); err == nil {
			t.Fatalf("normalizePageURL(%q) expected error", input)
		}
	}
}
