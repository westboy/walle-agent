package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"walle-agent/internal/storage"
)

func TestMeteredTransportDoesNotRetryUsageReceiptPersistence(t *testing.T) {
	var dispatches atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		dispatches.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`)
	}))
	defer server.Close()

	cause := errors.New("receipt storage unavailable")
	store := &usageTransportTestStore{finishErr: cause}
	ctx := WithUsageObservation(context.Background(), &UsageObservation{Store: store, RunID: "run"})
	client := &http.Client{Transport: usageTransport{
		next: http.DefaultTransport, providerID: "p", modelID: "m", baseURL: server.URL,
		meta: ModelMeta{ContextWindow: 100},
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, strings.NewReader(`{"model":"m","max_tokens":32,"messages":[{"role":"user","content":"hello"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, readErr := io.Copy(io.Discard, response.Body)
	closeErr := response.Body.Close()
	if !errors.Is(readErr, ErrUsagePersistence) && !errors.Is(closeErr, ErrUsagePersistence) {
		t.Fatalf("receipt persistence error = read %v / close %v", readErr, closeErr)
	}
	if dispatches.Load() != 1 {
		t.Fatalf("provider dispatches = %d, want 1", dispatches.Load())
	}
	if store.finishes != 1 {
		t.Fatalf("FinishAttempt calls = %d, want 1", store.finishes)
	}
	if store.receipt.State != storage.UsageAttemptCompleted {
		t.Fatalf("receipt state = %q, want completed", store.receipt.State)
	}
}
