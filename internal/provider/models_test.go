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

func TestNormalizeModelsReasoningEffort(t *testing.T) {
	models, err := NormalizeModels([]ModelMeta{{
		ID:               "reasoner",
		ReasoningEfforts: []string{" low ", "medium", "low", "high"},
		ReasoningEffort:  " medium ",
	}})
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	got := models[0]
	if len(got.ReasoningEfforts) != 3 || got.ReasoningEfforts[0] != "low" || got.ReasoningEfforts[1] != "medium" || got.ReasoningEfforts[2] != "high" {
		t.Fatalf("unexpected efforts: %#v", got.ReasoningEfforts)
	}
	if got.ReasoningEffort != "medium" {
		t.Fatalf("default effort = %q, want medium", got.ReasoningEffort)
	}
}

func TestNormalizeModelsRejectsInvalidReasoningEffort(t *testing.T) {
	if _, err := NormalizeModels([]ModelMeta{{ID: "m", ReasoningEfforts: []string{"high extra"}}}); err == nil {
		t.Fatal("expected invalid effort token to be rejected")
	}
	if _, err := NormalizeModels([]ModelMeta{{ID: "m", ReasoningEfforts: []string{"low"}, ReasoningEffort: "high"}}); err == nil {
		t.Fatal("expected default effort outside supported list to be rejected")
	}
}
