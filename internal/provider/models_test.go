package provider

import (
	"testing"
)

func TestTemplatesWellFormed(t *testing.T) {
	templates := Templates()
	if len(templates) < 5 {
		t.Fatalf("expected at least 5 templates, got %d", len(templates))
	}
	for _, tpl := range templates {
		if tpl.Name == "" || tpl.BaseURL == "" {
			t.Fatalf("template missing name or baseUrl: %+v", tpl)
		}
		if !tpl.NeedKey && tpl.Name != "Ollama (本地)" {
			t.Fatalf("only Ollama should be keyless, got %s", tpl.Name)
		}
		for _, m := range tpl.Models {
			if m.ID == "" || m.ContextWindow <= 0 {
				t.Fatalf("bad model meta in %s: %+v", tpl.Name, m)
			}
		}
	}
}
