package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/secret"
	"walle-agent/internal/storage"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

func TestRegistryReasoningEffortRequestAndCache(t *testing.T) {
	requests := make(chan map[string]any, 8)
	registry, repo := newReasoningTestRegistry(t, []ModelMeta{
		{ID: "reasoner", Name: "Reasoner", ContextWindow: 32768, ReasoningEfforts: []string{"low", "medium", "high"}, ReasoningEffort: "medium"},
		{ID: "plain", Name: "Plain", ContextWindow: 32768},
	}, requests)

	for _, tc := range []struct {
		name    string
		modelID string
		effort  string
		want    string
	}{
		{name: "override", modelID: "reasoner", effort: "high", want: "high"},
		{name: "default", modelID: "reasoner", want: "medium"},
		{name: "isolated cache", modelID: "reasoner", effort: "low", want: "low"},
		{name: "unsupported model default", modelID: "plain"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := generateReasoningRequest(t, registry, requests, tc.modelID, tc.effort)
			got, ok := req["reasoning_effort"]
			if tc.want == "" {
				if ok {
					t.Fatalf("reasoning_effort should be omitted, got %#v", got)
				}
				return
			}
			if !ok || got != tc.want {
				t.Fatalf("reasoning_effort = %#v, want %q", got, tc.want)
			}
		})
	}

	if _, err := registry.ChatModelWithEffort(context.Background(), "p", "plain", "high"); err == nil {
		t.Fatal("expected unsupported reasoning effort to be rejected")
	}

	provider, err := repo.Get(context.Background(), "p")
	if err != nil {
		t.Fatal(err)
	}
	var models []ModelMeta
	if err := json.Unmarshal([]byte(provider.ModelsJSON), &models); err != nil {
		t.Fatal(err)
	}
	models[0].ReasoningEffort = "high"
	encoded, _ := json.Marshal(models)
	provider.ModelsJSON = string(encoded)
	if err := repo.Update(context.Background(), provider); err != nil {
		t.Fatal(err)
	}
	if err := registry.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	req := generateReasoningRequest(t, registry, requests, "reasoner", "")
	if got := req["reasoning_effort"]; got != "high" {
		t.Fatalf("reasoning_effort after reload = %#v, want high", got)
	}
}

func TestRegistryRejectsEmbeddingModelForChat(t *testing.T) {
	registry, _ := newReasoningTestRegistry(t, []ModelMeta{{ID: "embed", Type: ModelTypeEmbedding}}, make(chan map[string]any, 1))
	if _, err := registry.ChatModel(context.Background(), "p", "embed"); !errors.Is(err, ErrModelNotChat) {
		t.Fatalf("expected ErrModelNotChat, got %v", err)
	}
	if _, err := registry.AttachmentTarget("p", "embed", false); !errors.Is(err, ErrModelNotChat) {
		t.Fatalf("expected attachment target to reject embedding model, got %v", err)
	}
}

func TestRegistryChatSelectionSkipsEmbeddingModels(t *testing.T) {
	requests := make(chan map[string]any, 2)
	registry, _ := newReasoningTestRegistry(t, []ModelMeta{
		{ID: "embed", Type: ModelTypeEmbedding},
		{ID: "chat", Type: ModelTypeChat},
	}, requests)
	if err := registry.TestConnection(context.Background(), "p"); err != nil {
		t.Fatalf("test connection: %v", err)
	}
	if req := <-requests; req["model"] != "chat" {
		t.Fatalf("connection test model = %v, want chat", req["model"])
	}
	chat, err := registry.FirstChatModel(context.Background())
	if err != nil {
		t.Fatalf("first chat model: %v", err)
	}
	if _, err := chat.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")}); err != nil {
		t.Fatalf("generate: %v", err)
	}
	if req := <-requests; req["model"] != "chat" {
		t.Fatalf("first chat model request = %v, want chat", req["model"])
	}
}

func TestRegistryTestConnectionRejectsEmbeddingOnlyProvider(t *testing.T) {
	requests := make(chan map[string]any, 1)
	registry, _ := newReasoningTestRegistry(t, []ModelMeta{{ID: "embed", Type: ModelTypeEmbedding}}, requests)
	if err := registry.TestConnection(context.Background(), "p"); err == nil || !strings.Contains(err.Error(), "no chat models") {
		t.Fatalf("expected embedding-only provider to be rejected, got %v", err)
	}
	select {
	case <-requests:
		t.Fatal("embedding model must not receive a chat connectivity request")
	default:
	}
}

func newReasoningTestRegistry(t *testing.T, models []ModelMeta, requests chan<- map[string]any) (*Registry, *storage.ProviderRepo) {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	t.Setenv("WALLE_INSECURE_MEM_KEYRING", "1")

	db, err := storage.Open()
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := map[string]any{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		requests <- body
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": "ok"}}},
		})
	}))
	t.Cleanup(server.Close)

	encoded, _ := json.Marshal(models)
	repo := storage.NewProviderRepo(db)
	if err := repo.Create(context.Background(), &storage.Provider{
		ID: "p", Type: "openai-compatible", Name: "Mock", BaseURL: server.URL,
		ModelsJSON: string(encoded), Enabled: true,
	}); err != nil {
		t.Fatalf("create provider: %v", err)
	}
	if err := secret.SetProviderKey("p", "sk-test"); err != nil {
		t.Fatalf("set provider key: %v", err)
	}
	registry, err := NewRegistry(repo)
	if err != nil {
		t.Fatalf("new registry: %v", err)
	}
	return registry, repo
}

func generateReasoningRequest(t *testing.T, registry *Registry, requests <-chan map[string]any, modelID, effort string) map[string]any {
	t.Helper()
	cm, err := registry.ChatModelWithEffort(context.Background(), "p", modelID, effort)
	if err != nil {
		t.Fatalf("chat model: %v", err)
	}
	if _, err := cm.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")}); err != nil {
		t.Fatalf("generate: %v", err)
	}
	select {
	case req := <-requests:
		return req
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for mocked request")
		return nil
	}
}

func TestInvalidateOnlyTargetProvider(t *testing.T) {
	registry := &Registry{
		cache: map[string]model.ToolCallingChatModel{
			"p1|m|": nil,
			"p2|m|": nil,
		},
		models: map[string]*storage.Provider{
			"p1": {ID: "p1"},
			"p2": {ID: "p2"},
		},
	}
	registry.Invalidate("p1")
	if _, ok := registry.models["p1"]; ok {
		t.Fatal("target provider was not invalidated")
	}
	if _, ok := registry.models["p2"]; !ok {
		t.Fatal("unrelated provider was invalidated")
	}
	if _, ok := registry.cache["p1|m|"]; ok {
		t.Fatal("target model cache was not invalidated")
	}
	if _, ok := registry.cache["p2|m|"]; !ok {
		t.Fatal("unrelated model cache was invalidated")
	}
}
