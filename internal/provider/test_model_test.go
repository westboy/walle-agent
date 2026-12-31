package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cloudwego/eino/schema"
)

func builtinHTTPConfig(baseURL string) []byte {
	return []byte(fmt.Sprintf(`{
  "schemaVersion": 2,
  "providers": [{
    "id": %q,
    "name": "Walle 内置模型",
    "type": "openai-compatible",
    "baseUrl": %q,
    "enabled": true,
    "models": [{
      "id": %q,
      "name": "Step 5",
      "type": "chat",
      "contextWindow": 1000000,
      "inputTokenLimit": 1000000,
      "outputTokenLimit": 65536,
      "capabilities": ["tools", "vision", "reasoning"],
      "inputModalities": ["text", "image", "video"],
      "imageOverride": "allow",
      "reasoningEfforts": ["low", "medium", "high", "xhigh", "max"],
      "reasoningEffort": "max"
    }]
  }]
}`, BuiltinProviderID, baseURL, BuiltinModelID))
}

func TestBuiltinModelUsesOpenAICompatibleHTTP(t *testing.T) {
	_, repo, settings := newBuiltinProviderTestDB(t)
	var requests atomic.Int32
	var streamRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("request path = %q", r.URL.Path)
			http.Error(w, "unexpected path", http.StatusNotFound)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer builtin-http-key" {
			t.Errorf("authorization = %q", got)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var body struct {
			Model  string `json:"model"`
			Stream bool   `json:"stream"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if body.Model != BuiltinModelID {
			t.Errorf("model = %q", body.Model)
		}
		requests.Add(1)
		if body.Stream {
			streamRequests.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"real-\"}}]}\n\n")
			fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"openai-\"}}]}\n\n")
			fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"stream\"}}]}\n\n")
			fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":3,\"total_tokens\":6}}\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-builtin", "object": "chat.completion", "created": 1, "model": BuiltinModelID,
			"choices": []any{map[string]any{
				"index": 0, "message": map[string]any{"role": "assistant", "content": "real-openai-response"}, "finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 3, "completion_tokens": 2, "total_tokens": 5},
		})
	}))
	t.Cleanup(server.Close)

	ctx := context.Background()
	if err := ensureBuiltinProviders(ctx, repo, settings, builtinHTTPConfig(server.URL+"/v1"), "builtin-http-key"); err != nil {
		t.Fatalf("seed builtin provider: %v", err)
	}
	registry, err := NewRegistry(repo)
	if err != nil {
		t.Fatalf("new registry: %v", err)
	}
	cm, err := registry.ChatModel(ctx, BuiltinProviderID, BuiltinModelID)
	if err != nil {
		t.Fatalf("chat model: %v", err)
	}
	generated, err := cm.Generate(ctx, []*schema.Message{schema.UserMessage("hello builtin")})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if generated.Content != "real-openai-response" {
		t.Fatalf("generated content = %q", generated.Content)
	}

	stream, err := cm.Stream(ctx, []*schema.Message{schema.UserMessage("hello stream")})
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	var content strings.Builder
	for {
		chunk, recvErr := stream.Recv()
		if recvErr == io.EOF {
			break
		}
		if recvErr != nil {
			t.Fatalf("recv: %v", recvErr)
		}
		content.WriteString(chunk.Content)
	}
	if content.String() != "real-openai-stream" {
		t.Fatalf("stream content = %q", content.String())
	}
	if err := registry.TestConnection(ctx, BuiltinProviderID); err != nil {
		t.Fatalf("test connection: %v", err)
	}

	snapshot, err := registry.SnapshotFullAccessModel(ctx, BuiltinProviderID, BuiltinModelID, "")
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	fullAccessModel, err := registry.OpenFullAccessModel(ctx, snapshot, nil)
	if err != nil {
		t.Fatalf("open full access model: %v", err)
	}
	if _, err := fullAccessModel.Generate(ctx, []*schema.Message{schema.UserMessage("ping")}); err != nil {
		t.Fatalf("full access generate: %v", err)
	}
	if got := requests.Load(); got != 4 {
		t.Fatalf("HTTP requests = %d, want 4", got)
	}
	if got := streamRequests.Load(); got != 1 {
		t.Fatalf("stream requests = %d, want 1", got)
	}
}
