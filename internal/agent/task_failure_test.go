package agent

import (
	"context"
	"errors"
	"testing"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

func TestClassifyTaskFailureSeparatesGoalBudgetFromProviderTimeout(t *testing.T) {
	stop, code := classifyTaskFailure("provider_error", context.DeadlineExceeded, true)
	if stop != storage.RunStopBudgetExhausted || code != storage.RunFailureBudgetExhausted {
		t.Fatalf("goal deadline = %s/%s", stop, code)
	}
	stop, code = classifyTaskFailure("provider_error", context.DeadlineExceeded, false)
	if stop != storage.RunStopTemporaryFailure || code != storage.RunFailureProviderTimeout {
		t.Fatalf("provider timeout = %s/%s", stop, code)
	}
}

func TestClassifyTaskFailureUsesProviderCategories(t *testing.T) {
	tests := []struct {
		message string
		code    storage.RunFailureCode
	}{
		{message: "HTTP 400 context_length_exceeded", code: "context_window_exceeded"},
		{message: "HTTP 401 Unauthorized", code: storage.RunFailureProviderAuth},
		{message: "HTTP 402 Insufficient Balance", code: storage.RunFailureProviderQuota},
		{message: "HTTP 429 Too Many Requests", code: storage.RunFailureProviderRateLimit},
		{message: "HTTP 503 Service Unavailable", code: storage.RunFailureProviderServer},
		{message: "HTTP 404 model not found", code: storage.RunFailureModelNotFound},
	}
	for _, test := range tests {
		t.Run(test.message, func(t *testing.T) {
			stop, code := classifyTaskFailure("provider_error", errors.New(test.message), false)
			if stop != storage.RunStopTemporaryFailure || code != test.code {
				t.Fatalf("classification = %s/%s, want temporary_failure/%s", stop, code, test.code)
			}
		})
	}
}

func TestClassifyTaskFailurePreservesDomainStops(t *testing.T) {
	stop, code := classifyTaskFailure("task_context", errTaskScopeChanged, false)
	if stop != storage.RunStopScopeChanged || code != storage.RunFailureWorkspaceChanged {
		t.Fatalf("scope classification = %s/%s", stop, code)
	}
	stop, code = classifyTaskFailure("run_error", tools.ErrOperationOutcome, false)
	if stop != storage.RunStopUnknownEffect || code != storage.RunFailureOperationUnknown {
		t.Fatalf("unknown effect classification = %s/%s", stop, code)
	}
	stop, code = classifyTaskFailure("tools_error", errors.New("tool failed"), false)
	if stop != storage.RunStopTemporaryFailure || code != storage.RunFailureToolFailed {
		t.Fatalf("tool classification = %s/%s", stop, code)
	}
}
