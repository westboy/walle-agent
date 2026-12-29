package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"walle-agent/internal/storage"

	"github.com/cloudwego/eino/schema"
)

func TestRegistryCreatesCodexResponsesModelForOAuthProvider(t *testing.T) {
	repo, _ := newCodexTestRepo(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/responses" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		writeCodexSSE(t, w,
			`{"type":"response.output_text.delta","delta":"registry"}`,
			`{"type":"response.completed","response":{"output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}}`,
		)
	}))
	defer server.Close()
	credentials := NewCredentialManager(repo, WithCodexEndpoints(CodexEndpoints{
		Issuer: server.URL, BackendBaseURL: server.URL, ClientID: "app_EMoamEEZ73f0CkXaXp7hrann",
		ClientVersion: "0.180.0", CallbackPorts: []int{0},
	}))
	credential := testCodexCredential(time.Now().Add(time.Hour))
	if err := credentials.Save(context.Background(), "p", credential); err != nil {
		t.Fatal(err)
	}
	meta := ModelMeta{ID: "gpt-test", Name: "GPT Test", Type: ModelTypeChat, ContextWindow: 128000, Capabilities: []string{"tools"}}
	encoded, _ := json.Marshal([]ModelMeta{meta})
	if err := repo.Create(context.Background(), &storage.Provider{ID: "p", Type: ProtocolOpenAICodex, Name: "ChatGPT", BaseURL: server.URL,
		ModelsJSON: string(encoded), Enabled: true, AuthKind: AuthKindCodexOAuth, AuthStatus: "ready", AccountID: credential.AccountID, AuthRevision: credential.AuthRevision}); err != nil {
		t.Fatal(err)
	}
	registry, err := NewRegistry(repo, WithCredentialManager(credentials))
	if err != nil {
		t.Fatal(err)
	}
	cm, err := registry.ChatModel(context.Background(), "p", "gpt-test")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cm.(*CodexResponsesModel); !ok {
		t.Fatalf("registry model type = %T", cm)
	}
	message, err := cm.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")})
	if err != nil || message.Content != "registry" {
		t.Fatalf("generate = %+v, %v", message, err)
	}
}

func TestCodexResponsesGenerateMapsTextUsageAndHeaders(t *testing.T) {
	requests := make(chan map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/responses" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer access" || r.Header.Get("ChatGPT-Account-Id") != "account-1" || r.Header.Get("originator") != "codex_cli_rs" {
			t.Errorf("missing Codex headers: %v", r.Header)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		requests <- body
		w.Header().Set("Content-Type", "text/event-stream")
		writeCodexSSE(t, w,
			`{"type":"response.output_text.delta","delta":"Hello"}`,
			`{"type":"response.output_text.delta","delta":" Codex"}`,
			`{"type":"response.completed","response":{"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Hello Codex"}]}],"usage":{"input_tokens":12,"output_tokens":3,"total_tokens":15,"input_tokens_details":{"cached_tokens":4},"output_tokens_details":{"reasoning_tokens":1}}}}`,
		)
	}))
	defer server.Close()
	cm := newCodexTestModel(t, server.URL)
	message, err := cm.Generate(context.Background(), []*schema.Message{schema.SystemMessage("rules"), schema.UserMessage("hi")})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if message.Content != "Hello Codex" || message.ResponseMeta == nil || message.ResponseMeta.Usage == nil {
		t.Fatalf("message = %+v", message)
	}
	usage := message.ResponseMeta.Usage
	if usage.PromptTokens != 12 || usage.CompletionTokens != 3 || usage.TotalTokens != 15 || usage.PromptTokenDetails.CachedTokens != 4 || usage.CompletionTokensDetails.ReasoningTokens != 1 {
		t.Fatalf("usage = %+v", usage)
	}
	body := <-requests
	if body["model"] != "gpt-test" || body["stream"] != true || body["store"] != false {
		t.Fatalf("request = %+v", body)
	}
	if _, ok := body["temperature"]; ok {
		t.Fatal("unsupported temperature was sent")
	}
	include, ok := body["include"].([]any)
	if !ok || len(include) != 1 || include[0] != "reasoning.encrypted_content" {
		t.Fatalf("include = %#v", body["include"])
	}
	input, ok := body["input"].([]any)
	if !ok || len(input) != 2 {
		t.Fatalf("input = %#v", body["input"])
	}
}

func TestCodexResponsesToolLoopPreservesNativeReasoningItems(t *testing.T) {
	requests := make(chan map[string]any, 2)
	var requestCount atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		requests <- body
		w.Header().Set("Content-Type", "text/event-stream")
		if requestCount.Add(1) == 1 {
			writeCodexSSE(t, w,
				`{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","id":"item-1","call_id":"call-1","name":"read_file","arguments":""}}`,
				`{"type":"response.function_call_arguments.delta","output_index":1,"item_id":"item-1","call_id":"call-1","delta":"{\"path\":"}`,
				`{"type":"response.function_call_arguments.delta","output_index":1,"item_id":"item-1","call_id":"call-1","delta":"\"README.md\"}"}`,
				`{"type":"response.output_item.done","output_index":1,"item":{"type":"function_call","id":"item-1","call_id":"call-1","name":"read_file","arguments":"{\"path\":\"README.md\"}"}}`,
				`{"type":"response.completed","response":{"output":[{"type":"reasoning","id":"reason-1","encrypted_content":"opaque-reasoning"},{"type":"function_call","id":"item-1","call_id":"call-1","name":"read_file","arguments":"{\"path\":\"README.md\"}"}],"usage":{"input_tokens":8,"output_tokens":2,"total_tokens":10}}}`,
			)
			return
		}
		writeCodexSSE(t, w,
			`{"type":"response.output_text.delta","delta":"done"}`,
			`{"type":"response.completed","response":{"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"done"}]}],"usage":{"input_tokens":9,"output_tokens":1,"total_tokens":10}}}`,
		)
	}))
	defer server.Close()
	cm := newCodexTestModel(t, server.URL)
	withTools, err := cm.WithTools([]*schema.ToolInfo{{Name: "read_file", Desc: "read", ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{"path": {Type: schema.String, Required: true}})}})
	if err != nil {
		t.Fatal(err)
	}
	first, err := withTools.Generate(context.Background(), []*schema.Message{schema.UserMessage("read")})
	if err != nil {
		t.Fatalf("first generate: %v", err)
	}
	if first.ResponseMeta == nil || first.ResponseMeta.FinishReason != "tool_calls" || len(first.ToolCalls) != 1 {
		t.Fatalf("first message = %+v", first)
	}
	call := first.ToolCalls[0]
	if call.ID != "call-1" || call.Function.Name != "read_file" || call.Function.Arguments != `{"path":"README.md"}` {
		t.Fatalf("tool call = %+v", call)
	}
	if _, ok := nativeCodexItems(first.Extra); !ok {
		t.Fatalf("native response items missing: %+v", first.Extra)
	}
	if _, err := withTools.Generate(context.Background(), []*schema.Message{schema.UserMessage("read"), first, schema.ToolMessage("file contents", call.ID)}); err != nil {
		t.Fatalf("second generate: %v", err)
	}
	firstBody := <-requests
	if _, ok := firstBody["tools"]; !ok {
		t.Fatalf("tools missing: %+v", firstBody)
	}
	secondBody := <-requests
	input, ok := secondBody["input"].([]any)
	if !ok || len(input) != 4 {
		t.Fatalf("second input = %#v", secondBody["input"])
	}
	var reasoning, result map[string]any
	for _, raw := range input {
		item, _ := raw.(map[string]any)
		switch item["type"] {
		case "reasoning":
			reasoning = item
		case "function_call_output":
			result = item
		}
	}
	if reasoning["encrypted_content"] != "opaque-reasoning" {
		t.Fatalf("reasoning item not replayed: %#v", reasoning)
	}
	if result["call_id"] != "call-1" || result["output"] != "file contents" {
		t.Fatalf("tool result = %#v", result)
	}
}

func TestCodexResponsesIncompletePreservesPartialOutput(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		writeCodexSSE(t, w,
			`{"type":"response.output_text.delta","delta":"partial"}`,
			`{"type":"response.incomplete","response":{"reason":{"reason":"max_output_tokens"},"usage":{"input_tokens":3,"output_tokens":1,"total_tokens":4}}}`,
		)
	}))
	defer server.Close()
	reader, err := newCodexTestModel(t, server.URL).Stream(context.Background(), []*schema.Message{schema.UserMessage("hi")})
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	var content strings.Builder
	var streamErr error
	for {
		message, recvErr := reader.Recv()
		if recvErr != nil {
			streamErr = recvErr
			break
		}
		content.WriteString(message.Content)
	}
	if content.String() != "partial" {
		t.Fatalf("partial content = %q", content.String())
	}
	var classified *ClassifiedError
	if !errors.As(streamErr, &classified) || classified.Code != ErrorIncomplete {
		t.Fatalf("stream error = %v", streamErr)
	}
}

func TestCodexResponsesUnauthorizedRefreshesAndRetriesOnce(t *testing.T) {
	var backendCalls atomic.Int32
	var refreshCalls atomic.Int32
	newToken := testCodexAccessToken(t, time.Now().Add(time.Hour))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/token":
			refreshCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]string{"access_token": newToken, "refresh_token": "rotated"})
		case "/responses":
			if backendCalls.Add(1) == 1 {
				if r.Header.Get("Authorization") != "Bearer access" {
					t.Errorf("first authorization = %q", r.Header.Get("Authorization"))
				}
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if r.Header.Get("Authorization") != "Bearer "+newToken {
				t.Errorf("retry authorization = %q", r.Header.Get("Authorization"))
			}
			w.Header().Set("Content-Type", "text/event-stream")
			writeCodexSSE(t, w,
				`{"type":"response.output_text.delta","delta":"ok"}`,
				`{"type":"response.completed","response":{"output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}}`,
			)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	message, err := newCodexTestModel(t, server.URL).Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")})
	if err != nil || message.Content != "ok" {
		t.Fatalf("generate = %+v, %v", message, err)
	}
	if backendCalls.Load() != 2 || refreshCalls.Load() != 1 {
		t.Fatalf("backend calls = %d, refresh calls = %d", backendCalls.Load(), refreshCalls.Load())
	}
}

func TestCodexResponsesRejectsRemoteImageBeforeDispatch(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
	}))
	defer server.Close()
	imageURL := "https://example.com/image.png"
	_, err := newCodexTestModel(t, server.URL).Generate(context.Background(), []*schema.Message{{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{URL: &imageURL}}}}}})
	if err == nil || calls.Load() != 0 {
		t.Fatalf("remote image error = %v, calls = %d", err, calls.Load())
	}
}

func newCodexTestModel(t *testing.T, backendURL string) *CodexResponsesModel {
	t.Helper()
	credentials := NewCredentialManager(nil, WithCodexEndpoints(testCodexEndpoints(backendURL)))
	if err := credentials.Save(context.Background(), "p", testCodexCredential(time.Now().Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	provider := &storage.Provider{ID: "p", Type: ProtocolOpenAICodex, Name: "ChatGPT", BaseURL: backendURL,
		AuthKind: AuthKindCodexOAuth, AuthStatus: "ready", AccountID: "account-1", AuthRevision: "auth-1"}
	meta := ModelMeta{ID: "gpt-test", Name: "GPT Test", Type: ModelTypeChat, ContextWindow: 128000, Capabilities: []string{"tools"}}
	return newCodexResponsesModel(provider, meta, "", credentials, serverClient())
}

func serverClient() *http.Client {
	return &http.Client{Timeout: 5 * time.Second}
}

func writeCodexSSE(t *testing.T, w http.ResponseWriter, events ...string) {
	t.Helper()
	for _, event := range events {
		_, _ = fmt.Fprintf(w, "data: %s\n\n", event)
	}
}

func TestCodexResponsesToolDoneWithoutArgumentDeltasDoesNotDuplicateIdentity(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		writeCodexSSE(t, w,
			`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"item-1","call_id":"call-1","name":"read_file","arguments":""}}`,
			`{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"item-1","call_id":"call-1","name":"read_file","arguments":"{}"}}`,
			`{"type":"response.completed","response":{"output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}}`,
		)
	}))
	defer server.Close()
	cm := newCodexTestModel(t, server.URL)
	message, err := cm.Generate(context.Background(), []*schema.Message{schema.UserMessage("read")})
	if err != nil {
		t.Fatal(err)
	}
	if len(message.ToolCalls) != 1 {
		t.Fatalf("tool calls = %+v", message.ToolCalls)
	}
	call := message.ToolCalls[0]
	if call.ID != "call-1" || call.Function.Name != "read_file" || call.Function.Arguments != "{}" {
		t.Fatalf("done event duplicated tool identity: %+v", call)
	}
}
