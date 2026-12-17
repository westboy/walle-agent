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
			if m.Type != ModelTypeChat && m.Type != ModelTypeEmbedding {
				t.Fatalf("unclassified template model in %s: %+v", tpl.Name, m)
			}
		}
	}
}

func TestNormalizeModelsTypeAndLegacyCompatibility(t *testing.T) {
	models, err := NormalizeModels([]ModelMeta{
		{ID: "chat", Type: " chat "},
		{ID: "embed", Type: " embedding "},
		{ID: "legacy"},
	})
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if models[0].Type != ModelTypeChat || models[1].Type != ModelTypeEmbedding || models[2].Type != "" {
		t.Fatalf("unexpected model types: %#v", models)
	}
	if !models[0].SupportsChat() || models[0].SupportsEmbedding() {
		t.Fatal("chat model capabilities are incorrect")
	}
	if models[1].SupportsChat() || !models[1].SupportsEmbedding() {
		t.Fatal("embedding model capabilities are incorrect")
	}
	if !models[2].SupportsChat() || models[2].SupportsEmbedding() {
		t.Fatal("legacy model must remain chat-compatible but requires explicit embedding classification")
	}
	if _, err := NormalizeModels([]ModelMeta{{ID: "speech", Type: "speech"}}); err == nil {
		t.Fatal("expected unsupported model type to be rejected")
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
