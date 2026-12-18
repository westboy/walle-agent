package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"walle-agent/internal/storage"
)

type usageTransportTestStore struct {
	mu          sync.Mutex
	started     storage.BeginUsageAttemptInput
	dispatched  bool
	receipt     storage.FinishUsageAttemptInput
	finishes    int
	beginErr    error
	dispatchErr error
	finishErr   error
}

func (s *usageTransportTestStore) BeginAttempt(_ context.Context, input storage.BeginUsageAttemptInput) (*storage.UsageAttempt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.beginErr != nil {
		return nil, s.beginErr
	}
	s.started = input
	return &storage.UsageAttempt{ID: input.ID}, nil
}

func (s *usageTransportTestStore) MarkAttemptDispatched(_ context.Context, id string, _ time.Time) (*storage.UsageAttempt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dispatched = true
	if s.dispatchErr != nil {
		return nil, s.dispatchErr
	}
	return &storage.UsageAttempt{ID: id}, nil
}

func (s *usageTransportTestStore) FinishAttempt(_ context.Context, input storage.FinishUsageAttemptInput) (*storage.UsageAttempt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.receipt = input
	s.finishes++
	if s.finishErr != nil {
		return nil, s.finishErr
	}
	return &storage.UsageAttempt{ID: input.ID}, nil
}

func TestMeteredTransportPreservesExplicitZeroAndMissingCounters(t *testing.T) {
	store := &usageTransportTestStore{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		store.mu.Lock()
		registered := store.started.ID != "" && store.dispatched
		store.mu.Unlock()
		if !registered {
			t.Error("provider received request before durable admission")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":17,"completion_tokens":0,"prompt_tokens_details":{"cached_tokens":0}}}`)
	}))
	defer server.Close()
	ctx := WithUsageObservation(context.Background(), &UsageObservation{Store: store, RunID: "run-sample"})
	client := &http.Client{Transport: usageTransport{
		next: http.DefaultTransport, providerID: "provider", modelID: "model", baseURL: server.URL,
		meta: ModelMeta{ContextWindow: 16384, InputTokenLimit: 8192},
	}}
	const body = `{"model":"model","max_completion_tokens":32,"messages":[{"role":"user","content":"question"},{"role":"tool","content":"tool observation"}],"tools":[{"function":{"name":"read"}}]}`
	req, err := http.NewRequestWithContext(ctx, "POST", server.URL+"/chat/completions?fixture-test=data-not-recorded", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, readErr := io.Copy(io.Discard, resp.Body)
	if closeErr := resp.Body.Close(); readErr != nil || closeErr != nil {
		t.Fatalf("read response: %v / %v", readErr, closeErr)
	}
	got := store.receipt
	if store.finishes != 1 || got.State != storage.UsageAttemptCompleted || got.RespondedAt == nil || got.FirstOutputAt == nil || got.Speed != nil {
		t.Fatalf("receipt = %+v; finishes %d", got, store.finishes)
	}
	counts := got.Tokens
	if counts.Input == nil || *counts.Input != 17 || counts.Output == nil || *counts.Output != 0 || counts.CacheRead == nil || *counts.CacheRead != 0 ||
		counts.Total != nil || counts.CacheWrite != nil || counts.Reasoning != nil {
		t.Fatalf("lost presence semantics: %+v", counts)
	}
	initial := store.started
	if initial.Context.EstimatedInput == nil || *initial.Context.EstimatedInput < 30 || initial.Context.Window == nil || *initial.Context.Window != 16384 ||
		initial.Context.InputLimit == nil || *initial.Context.InputLimit != 8192 || initial.Context.ReservedOutput == nil || *initial.Context.ReservedOutput != 32 || len(initial.EndpointID) != 64 {
		t.Fatalf("request context = %+v", initial)
	}
}

func TestMeteredTransportFailsClosedBeforeProvider(t *testing.T) {
	var dispatches atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		dispatches.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	for _, tc := range []struct {
		name     string
		modelRef string
		window   int
		beginErr error
		wantErr  error
	}{
		{name: "known_window", window: 32, wantErr: errOutputReservation},
		{name: "different_authorized_model", modelRef: "p::other", window: 100, wantErr: ErrUsageRoute},
		{name: "ledger_unavailable", window: 100, beginErr: errors.New("storage unavailable"), wantErr: ErrUsagePersistence},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &usageTransportTestStore{beginErr: tc.beginErr}
			ctx := WithUsageObservation(context.Background(), &UsageObservation{Store: store, RunID: "run", ExpectedModelRef: tc.modelRef})
			client := &http.Client{Transport: usageTransport{
				next: http.DefaultTransport, providerID: "p", modelID: "m", baseURL: server.URL,
				meta: ModelMeta{ContextWindow: tc.window},
			}}
			req, err := http.NewRequestWithContext(ctx, "POST", server.URL, strings.NewReader(`{"model":"m","max_tokens":32,"messages":[{"role":"user","content":"hello"}]}`))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := client.Do(req); !errors.Is(err, tc.wantErr) {
				t.Fatalf("preflight error = %v", err)
			}
			if dispatches.Load() != 0 || store.dispatched || tc.beginErr == nil && store.receipt.State != storage.UsageAttemptNotSent {
				t.Fatalf("preflight reached provider or returned the wrong receipt: %+v", store.receipt)
			}
		})
	}
}

func TestMeteredTransportPreservesPersistenceCause(t *testing.T) {
	var dispatches atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		dispatches.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	for _, stage := range []string{"begin", "dispatch", "finish"} {
		t.Run(stage, func(t *testing.T) {
			cause := errors.New("private-storage-" + stage)
			store := &usageTransportTestStore{}
			switch stage {
			case "begin":
				store.beginErr = cause
			case "dispatch":
				store.dispatchErr = cause
			case "finish":
				store.finishErr = cause
			}
			var reported error
			ctx := WithUsageObservation(context.Background(), &UsageObservation{
				Store: store, RunID: "run", PersistenceError: func(err error) { reported = err },
			})
			client := &http.Client{Transport: usageTransport{
				next: http.DefaultTransport, providerID: "p", modelID: "m", baseURL: server.URL,
				meta: ModelMeta{ContextWindow: 100},
			}}
			maxTokens := 32
			if stage == "finish" {
				maxTokens = 200
			}
			body := fmt.Sprintf(`{"model":"m","max_tokens":%d,"messages":[{"role":"user","content":"hello"}]}`, maxTokens)
			req, err := http.NewRequestWithContext(ctx, "POST", server.URL, strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			_, err = client.Do(req)
			if !errors.Is(err, ErrUsagePersistence) || !errors.Is(err, cause) {
				t.Fatalf("persistence error lost its cause: %v", err)
			}
			if !errors.Is(reported, ErrUsagePersistence) || !errors.Is(reported, cause) {
				t.Fatalf("observer received an incomplete error: %v", reported)
			}
			if dispatches.Load() != 0 {
				t.Fatal("provider received a request after failed metering admission")
			}
		})
	}
}

func TestMeteredTransportKeepsCancellationAndProviderDecodeSamplesDistinct(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flush := w.(http.Flusher)
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"first"}}]}`+"\n\n")
		flush.Flush()
		if req.URL.Path == "/cancel" {
			<-req.Context().Done()
			return
		}
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"last"},"finish_reason":"stop"}],"usage":{"completion_tokens":600,"completion_tokens_details":{"reasoning_tokens":4}},"timings":{"predicted_n":600,"predicted_ms":6000}}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
		flush.Flush()
	}))
	defer server.Close()
	for _, path := range []string{"/complete", "/cancel"} {
		store := &usageTransportTestStore{}
		ctx, cancel := context.WithCancel(WithUsageObservation(context.Background(), &UsageObservation{Store: store, RunID: "run"}))
		client := &http.Client{Transport: usageTransport{next: http.DefaultTransport, providerID: "p", modelID: "m", baseURL: server.URL}}
		req, err := http.NewRequestWithContext(ctx, "POST", server.URL+path, strings.NewReader(`{"model":"m","stream":true,"messages":[{"role":"user","content":"hello"}]}`))
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		response, err := client.Do(req)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		if path == "/cancel" {
			if _, err := response.Body.Read(make([]byte, 4096)); err != nil {
				cancel()
				t.Fatal(err)
			}
			cancel()
		}
		_, _ = io.Copy(io.Discard, response.Body)
		_ = response.Body.Close()
		cancel()
		got := store.receipt
		if store.finishes != 1 || got.FirstOutputAt == nil {
			t.Fatalf("%s missing actual output receipt: %+v", path, got)
		}
		if path == "/cancel" {
			if got.State != storage.UsageAttemptCancelled || got.Speed != nil || got.Tokens.Output != nil {
				t.Fatalf("fabricated a completion after stream cancellation: %+v", got)
			}
		} else if got.State != storage.UsageAttemptCompleted || got.Speed == nil || got.Speed.Source != "provider" ||
			got.Speed.Scope != "output" || got.Speed.OutputTokens != 600 || got.Speed.DurationMS != 6000 {
			t.Fatalf("lost the paired provider decode sample: %+v", got)
		}
	}
}
