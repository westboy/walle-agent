package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/compose"
)

func TestClassifyTaskFailureUsesEinoSentinels(t *testing.T) {
	for _, limit := range []error{adk.ErrExceedMaxIterations, compose.ErrExceedMaxSteps} {
		stop, code := classifyTaskFailure("run_error", fmt.Errorf("agent: %w", limit), false)
		if stop != storage.RunStopIterationLimit || code != storage.RunFailureIterationLimit {
			t.Fatalf("classify %v = %s/%s", limit, stop, code)
		}
		if stop, _ := classifyTaskFailure("run_error", errors.New(limit.Error()), false); stop == storage.RunStopIterationLimit {
			t.Fatalf("classified by text alone: %s", limit)
		}
	}
}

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

func TestClassifyTaskFailureTreatsWorkspaceInspectionTimeoutAsTemporary(t *testing.T) {
	err := fmt.Errorf("%w: %w", errTaskWorkspaceInspection, context.DeadlineExceeded)
	stop, code := classifyTaskFailure("task_context", err, false)
	if stop != storage.RunStopTemporaryFailure || code != storage.RunFailureWorkspaceInspection || code == storage.RunFailureWorkspaceChanged {
		t.Fatalf("workspace inspection timeout = %s/%s", stop, code)
	}
}

func TestTaskBaselineCaptureErrorSeparatesPermissionFromTransientFailures(t *testing.T) {
	ctx := context.Background()
	if err := taskBaselineCaptureError(ctx, os.ErrPermission); !errors.Is(err, errTaskScopeChanged) {
		t.Fatalf("permission capture error = %v", err)
	}
	if err := taskBaselineCaptureError(ctx, context.DeadlineExceeded); !errors.Is(err, errTaskWorkspaceInspection) {
		t.Fatalf("timeout capture error = %v", err)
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
