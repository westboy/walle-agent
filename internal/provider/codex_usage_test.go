package provider

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"walle-agent/internal/storage"
)

func TestProviderRouteIdentitySeparatesCodexAccounts(t *testing.T) {
	first := &storage.Provider{ID: "p", Type: ProtocolOpenAICodex, BaseURL: "https://chatgpt.com/backend-api/codex", AccountID: "a", AuthRevision: "r1"}
	second := &storage.Provider{ID: "p", Type: ProtocolOpenAICodex, BaseURL: first.BaseURL, AccountID: "b", AuthRevision: "r2"}
	if ProviderRouteIdentity(first) == ProviderRouteIdentity(second) {
		t.Fatal("different Codex accounts must have different route identities")
	}
	api := &storage.Provider{ID: "api", Type: ProtocolOpenAICompatible, BaseURL: "https://example.com/v1"}
	if got := ProviderRouteIdentity(api); got != "api|https://example.com/v1" {
		t.Fatalf("API route identity = %q", got)
	}
}

func TestCodexUsageTransportRecordsSubscriptionAndResponsesCounters(t *testing.T) {
	store := &usageTransportTestStore{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		writeCodexSSE(t, w,
			`{"type":"response.output_text.delta","delta":"ok"}`,
			`{"type":"response.completed","response":{"usage":{"input_tokens":20,"output_tokens":5,"total_tokens":25,"input_tokens_details":{"cached_tokens":7},"output_tokens_details":{"reasoning_tokens":2}}}}`,
		)
	}))
	defer server.Close()
	ctx := WithUsageObservation(context.Background(), &UsageObservation{Store: store, RunID: "run-codex", ExpectedEndpoint: "p|account-1|auth-1|openai-codex"})
	client := &http.Client{Transport: usageTransport{next: http.DefaultTransport, providerID: "p", modelID: "m", baseURL: server.URL,
		routeIdentity: "p|account-1|auth-1|openai-codex", protocol: ProtocolOpenAICodex, billingKind: storage.UsageBillingSubscription, meta: ModelMeta{ContextWindow: 128000}}}
	body := `{"model":"m","stream":true,"store":false,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]}],"max_output_tokens":32}`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/responses", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if store.started.BillingKind != storage.UsageBillingSubscription || store.started.Context.EstimateSource != "codex-responses-estimate" {
		t.Fatalf("attempt context = %+v", store.started)
	}
	if store.started.Context.ReservedOutput == nil || *store.started.Context.ReservedOutput != 32 {
		t.Fatalf("reserved output = %+v", store.started.Context.ReservedOutput)
	}
	counts := store.receipt.Tokens
	if counts.Input == nil || *counts.Input != 20 || counts.Output == nil || *counts.Output != 5 || counts.Total == nil || *counts.Total != 25 ||
		counts.CacheRead == nil || *counts.CacheRead != 7 || counts.Reasoning == nil || *counts.Reasoning != 2 {
		t.Fatalf("responses usage = %+v", counts)
	}
	if store.receipt.State != storage.UsageAttemptCompleted || store.receipt.FirstOutputAt == nil {
		t.Fatalf("receipt = %+v", store.receipt)
	}
}

func TestCodexUsageRequestRejectsOutputReservationAtWindowLimit(t *testing.T) {
	req, err := http.NewRequest(http.MethodPost, "https://example.com/responses", strings.NewReader(`{"model":"m","input":[],"max_output_tokens":128000}`))
	if err != nil {
		t.Fatal(err)
	}
	_, err = inspectModelRequestProtocol(req, ModelMeta{ContextWindow: 128000}, ProtocolOpenAICodex)
	if err == nil {
		t.Fatal("expected output reservation rejection")
	}
}

func TestCodexSSEWriterFixtureHasTerminalEvent(t *testing.T) {
	// Keep the fixture helper honest: a completed response must be observable by the metered transport.
	store := &usageTransportTestStore{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":0,\"output_tokens\":0,\"total_tokens\":0}}}\n\n")
	}))
	defer server.Close()
	ctx := WithUsageObservation(context.Background(), &UsageObservation{Store: store, RunID: "run"})
	client := &http.Client{Transport: usageTransport{next: http.DefaultTransport, providerID: "p", modelID: "m", baseURL: server.URL,
		protocol: ProtocolOpenAICodex, billingKind: storage.UsageBillingSubscription}}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, strings.NewReader(`{"model":"m","stream":true,"input":[]}`))
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if store.receipt.State != storage.UsageAttemptCompleted || store.receipt.Tokens.Input == nil || *store.receipt.Tokens.Input != 0 {
		t.Fatalf("terminal receipt not recorded: %+v", store.receipt)
	}
}
