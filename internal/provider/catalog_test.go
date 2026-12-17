package provider

import (
	"slices"
	"testing"
)

const sampleCatalog = `{
 "stepfun-step-plan":{"name":"StepFun Step Plan","npm":"@ai-sdk/openai-compatible","api":"https://api.stepfun.com/step_plan/v1","models":{
   "step-5":{"name":"Step 5","limit":{"context":1000000,"input":900000,"output":65536},"tool_call":true,"reasoning":true,"reasoning_options":[{"type":"effort","values":["low","medium","high","xhigh","max"]}],"modalities":{"input":["text","image"],"output":["text"]},"cost":{"input":0,"output":2.7}},
   "embed-3":{"name":"Embedding 3","type":"embedding","limit":{"context":8191,"input":8191},"modalities":{"input":["text"]}},
   "audio-chat":{"name":"Audio Chat","type":"chat","modalities":{"output":["audio"]}},
   "tts":{"type":"speech","modalities":{"output":["audio"]}},
   "old":{"status":"deprecated"},
   "other":{"provider":{"npm":"@ai-sdk/anthropic"}}
 }},
 "openai":{"name":"OpenAI","npm":"@ai-sdk/openai","models":{"plain":{"reasoning":true,"reasoning_options":[{"type":"toggle"}],"limit":{"context":12000}}}},
 "unsupported":{"npm":"@ai-sdk/anthropic","api":"https://example.org","models":{"test":{}}},
 "placeholder":{"npm":"@ai-sdk/openai-compatible","api":"https://example.org/{account}","models":{"test":{}}}
}`

func TestModelCatalogMatchesProtocolAndPreservesEndpointLimits(t *testing.T) {
	providers, err := parseModelCatalog([]byte(sampleCatalog))
	if err != nil || len(providers) != 2 {
		t.Fatalf("catalog: %+v, %v", providers, err)
	}
	first, step := providers[0], providers[1]
	if first.ID != "openai" || first.BaseURL != "https://api.openai.com/v1" || len(first.Models) != 1 {
		t.Fatal(first)
	}
	plain := first.Models[0]
	if plain.Meta.ID != "plain" || plain.Meta.Name != "plain" || len(plain.Meta.ReasoningEfforts) != 0 || plain.InputPrice != nil {
		t.Fatal(plain)
	}
	if step.ID != "stepfun-step-plan" || len(step.Models) != 2 || step.BaseURL != "https://api.stepfun.com/step_plan/v1" {
		t.Fatal(step)
	}
	model := findCatalogModel(step, "step-5")
	if model.Meta.Type != ModelTypeChat || model.Meta.ContextWindow != 1000000 || model.Meta.InputTokenLimit != 900000 || model.Meta.OutputTokenLimit != 65536 || model.InputPrice == nil || *model.InputPrice != 0 || model.OutputPrice == nil || *model.OutputPrice != 2.7 {
		t.Fatal(model)
	}
	embedding := findCatalogModel(step, "embed-3")
	if embedding.Meta.Type != ModelTypeEmbedding || embedding.Meta.ContextWindow != 8191 || embedding.Meta.SupportsChat() || !embedding.Meta.SupportsEmbedding() {
		t.Fatal(embedding)
	}
	for _, c := range []string{"tools", "vision", "reasoning"} {
		if !slices.Contains(model.Meta.Capabilities, c) {
			t.Fatal(model.Meta.Capabilities)
		}
	}
	if !slices.Equal(model.Meta.ReasoningEfforts, []string{"low", "medium", "high", "xhigh", "max"}) || model.Meta.ReasoningEffort != "" {
		t.Fatal(model.Meta)
	}
}

func TestModelCatalogEffortReachesEino(t *testing.T) {
	providers, err := parseModelCatalog([]byte(sampleCatalog))
	if err != nil {
		t.Fatal(err)
	}
	model := findCatalogModel(providers[1], "step-5")
	requests := make(chan map[string]any, 1)
	registry, _ := newReasoningTestRegistry(t, []ModelMeta{model.Meta}, requests)
	if got := generateReasoningRequest(t, registry, requests, "step-5", "xhigh")["reasoning_effort"]; got != "xhigh" {
		t.Fatalf("reasoning_effort = %v", got)
	}
}

func TestModelCatalogRejectsEmptyOrIncompleteResponses(t *testing.T) {
	for _, raw := range []string{"{}", "null", "<html>", "{\"step\":"} {
		if _, err := parseModelCatalog([]byte(raw)); err == nil {
			t.Fatalf("accepted %q", raw)
		}
	}
}

func findCatalogModel(provider CatalogProvider, id string) CatalogModel {
	for _, model := range provider.Models {
		if model.Meta.ID == id {
			return model
		}
	}
	return CatalogModel{}
}
