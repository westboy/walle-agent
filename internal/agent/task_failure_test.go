package agent

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"testing"

	"walle-agent/internal/gitdiff"
	"walle-agent/internal/provider"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino-ext/components/model/openai"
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

func TestClassifyTaskFailureRecognizesWrappedUsagePersistence(t *testing.T) {
	cause := errors.New("private sqlite cause")
	err := fmt.Errorf("metered transport: %w", errors.Join(provider.ErrUsagePersistence, cause))
	stop, code := classifyTaskFailure("run_error", err, false)
	if stop != storage.RunStopTemporaryFailure || code != storage.RunFailureUsagePersistence {
		t.Fatalf("usage persistence classification = %s/%s", stop, code)
	}
}

func TestClassifyTaskFailureRecognizesWrappedUsageRoute(t *testing.T) {
	// *url.Error 会让 isProviderOriginError 为真并误入 ClassifyError 字符串兜底，必须优先由哨兵接住。
	urlErr := &url.Error{Op: "Post", URL: "http://127.0.0.1/v1/chat/completions",
		Err: errors.Join(provider.ErrUsageRoute, errors.New("usage receipt not sent"))}
	for _, tc := range []struct {
		code string
		at   string
		err  error
	}{
		{code: "provider_error", at: "model.open", err: fmt.Errorf("model open: %w", urlErr)},
		{code: "run_error", at: "adk.event", err: fmt.Errorf("[NodeRunError] node path: [node_1, ChatModel]: %w", urlErr)},
		{code: "run_error", at: "model.stream.recv", err: fmt.Errorf("stream recv: %w", urlErr)},
	} {
		stop, code := classifyTaskFailureAt(tc.code, tc.at, tc.err, false)
		if stop != storage.RunStopTemporaryFailure || code != storage.RunFailureModelRouteChanged {
			t.Fatalf("usage route classification (%s/%s) = %s/%s, want temporary_failure/model_route_changed", tc.code, tc.at, stop, code)
		}
	}
	if got := providerFailureCode(provider.ErrorRouteChanged); got != storage.RunFailureModelRouteChanged {
		t.Fatalf("providerFailureCode(ErrorRouteChanged) = %s", got)
	}
	if kind, rootKind := diagnosticKinds(fmt.Errorf("[NodeRunError] node path: [node_1, ChatModel]: %w", urlErr)); kind != "model_route_changed" || rootKind != "model_route_changed" {
		t.Fatalf("diagnosticKinds = %s/%s, want model_route_changed/model_route_changed", kind, rootKind)
	}
}

func TestClassifyTaskFailureRecognizesWrappedOperationEvidence(t *testing.T) {
	cause := errors.New("private sqlite cause")
	err := fmt.Errorf("adk event: %w", errors.Join(errToolBatchFailed, fmt.Errorf("%w: %w", tools.ErrOperationEvidence, cause)))
	stop, code := classifyTaskFailure("tool_batch_error", err, false)
	if stop != storage.RunStopTemporaryFailure || code != storage.RunFailureOperationEvidence {
		t.Fatalf("operation evidence classification = %s/%s", stop, code)
	}
	if !errors.Is(err, cause) {
		t.Fatalf("operation evidence lost its cause: %v", err)
	}
}

func TestClassifyTaskFailureClassifiesLegacyToolBatchMarkerAsToolFailed(t *testing.T) {
	cause := errors.New("private tool node cause")
	err := fmt.Errorf("adk event: %w", errors.Join(errToolBatchFailed, cause))
	stop, code := classifyTaskFailure("tool_batch_error", err, false)
	if stop != storage.RunStopTemporaryFailure || code != storage.RunFailureToolFailed {
		t.Fatalf("legacy tool batch classification = %s/%s, want temporary_failure/tool_failed", stop, code)
	}
}

func TestClassifyTaskFailurePreservesDomainStopsInsideToolBatchFailure(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cause error
		stop  storage.RunStopReason
		code  storage.RunFailureCode
	}{
		{name: "write conflict", cause: gitdiff.ErrWriteConflict, stop: storage.RunStopWriteConflict, code: storage.RunFailureWriteConflict},
		{name: "unknown effect", cause: tools.ErrOperationOutcome, stop: storage.RunStopUnknownEffect, code: storage.RunFailureOperationUnknown},
		{name: "workspace changed", cause: errTaskScopeChanged, stop: storage.RunStopScopeChanged, code: storage.RunFailureWorkspaceChanged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := fmt.Errorf("adk event: %w", errors.Join(errToolBatchFailed, tc.cause))
			stop, code := classifyTaskFailure("tool_batch_error", err, false)
			if stop != tc.stop || code != tc.code {
				t.Fatalf("classification = %s/%s, want %s/%s", stop, code, tc.stop, tc.code)
			}
		})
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

func TestTaskBaselineCaptureErrorKeepsPermissionAndTimeoutAsInspection(t *testing.T) {
	ctx := context.Background()
	permission := taskBaselineCaptureError(ctx, os.ErrPermission)
	if !errors.Is(permission, errTaskWorkspaceInspection) || errors.Is(permission, errTaskScopeChanged) {
		t.Fatalf("permission capture error must be inspection failure without scope change: %v", permission)
	}
	if err := taskBaselineCaptureError(ctx, context.DeadlineExceeded); !errors.Is(err, errTaskWorkspaceInspection) {
		t.Fatalf("timeout capture error = %v", err)
	}
	if err := taskBaselineCaptureError(ctx, errTaskScopeChanged); !errors.Is(err, errTaskScopeChanged) {
		t.Fatalf("real scope change lost: %v", err)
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

func TestClassifyTaskFailureNeverMapsDisplayOrProgressToEvidenceOrToolBatch(t *testing.T) {
	for _, tc := range []struct {
		name     string
		err      error
		wantCode storage.RunFailureCode
		forbid   storage.RunFailureCode
	}{
		{name: "conversation progress direct", err: tools.ErrConversationProgress, wantCode: storage.RunFailureInternal, forbid: storage.RunFailureOperationEvidence},
		{name: "conversation progress joined", err: errors.Join(errToolBatchFailed, tools.ErrConversationProgress), wantCode: storage.RunFailureInternal, forbid: storage.RunFailureOperationEvidence},
		{name: "progress call unavailable", err: tools.ErrProgressCallUnavailable, wantCode: storage.RunFailureToolFailed, forbid: storage.RunFailureToolBatchFailed},
		{name: "progress call unavailable joined", err: fmt.Errorf("adk event: %w", errors.Join(errToolBatchFailed, tools.ErrProgressCallUnavailable)), wantCode: storage.RunFailureToolFailed, forbid: storage.RunFailureToolBatchFailed},
		{name: "tool input invalid joined", err: fmt.Errorf("adk event: %w", errors.Join(errToolBatchFailed, tools.ErrToolInput)), wantCode: storage.RunFailureToolFailed, forbid: storage.RunFailureToolBatchFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stop, code := classifyTaskFailure("tool_batch_error", tc.err, false)
			if stop != storage.RunStopTemporaryFailure || code != tc.wantCode || code == tc.forbid {
				t.Fatalf("classification = %s/%s, want temporary_failure/%s (never %s)", stop, code, tc.wantCode, tc.forbid)
			}
		})
	}
}

func TestClassifyTaskFailureMapsPlanHookAndContextLoadFailures(t *testing.T) {
	for _, tc := range []struct {
		code     string
		err      error
		wantStop storage.RunStopReason
		wantCode storage.RunFailureCode
	}{
		{code: "plan_read_only", err: errors.New("plan mode blocks executable PreToolUse hook"), wantStop: storage.RunStopTemporaryFailure, wantCode: storage.RunFailurePlanReadOnly},
		{code: "history_error", err: errors.New("database locked while loading history"), wantStop: storage.RunStopTemporaryFailure, wantCode: storage.RunFailureContextLoadFailed},
		{code: "task_context", err: errors.New("checkpoint decode failed"), wantStop: storage.RunStopTemporaryFailure, wantCode: storage.RunFailureContextLoadFailed},
		// 领域哨兵优先于 code 兜底，不能被洗成 context_load_failed。
		{code: "task_context", err: fmt.Errorf("%w: wrapped", errTaskScopeChanged), wantStop: storage.RunStopScopeChanged, wantCode: storage.RunFailureWorkspaceChanged},
		{code: "task_context", err: fmt.Errorf("%w: wrapped", errTaskWorkspaceInspection), wantStop: storage.RunStopTemporaryFailure, wantCode: storage.RunFailureWorkspaceInspection},
		{code: "task_context", err: fmt.Errorf("%w: wrapped", storage.ErrTaskConflict), wantStop: storage.RunStopTemporaryFailure, wantCode: storage.RunFailureTaskStateConflict},
	} {
		stop, code := classifyTaskFailureAt(tc.code, "task.resume", tc.err, false)
		if stop != tc.wantStop || code != tc.wantCode {
			t.Fatalf("classifyTaskFailureAt(%s, %v) = %s/%s, want %s/%s", tc.code, tc.err, stop, code, tc.wantStop, tc.wantCode)
		}
	}
}

func TestClassifyTaskFailureSplitsOperationEvidenceByStage(t *testing.T) {
	cause := errors.New("injected sqlite failure")
	for _, tc := range []struct {
		stage string
		want  storage.RunFailureCode
	}{
		{stage: tools.OperationEvidenceRegister, want: storage.RunFailureOperationEvidenceNotStarted},
		{stage: tools.OperationEvidenceFileSnapshot, want: storage.RunFailureOperationEvidenceNotStarted},
		{stage: tools.OperationEvidenceFinish, want: storage.RunFailureOperationEvidenceUnconfirmed},
		{stage: tools.OperationEvidenceFileReceipt, want: storage.RunFailureOperationEvidenceUnconfirmed},
		{stage: tools.OperationEvidenceMissingReceipt, want: storage.RunFailureOperationEvidence},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			raw := tools.NewOperationEvidenceError(tc.stage, "op-1", cause)
			// 外层批次包装不得改变证据失败子码分类。
			wrapped := fmt.Errorf("adk event: %w", errors.Join(errToolBatchFailed, raw))
			stop, code := classifyTaskFailure("tool_batch_error", wrapped, false)
			if stop != storage.RunStopTemporaryFailure || code != tc.want {
				t.Fatalf("stage %s classification = %s/%s, want temporary_failure/%s", tc.stage, stop, code, tc.want)
			}
		})
	}
}

func TestClassifyTaskFailureMapsProviderTLSAndEdgeHTTPStatuses(t *testing.T) {
	if got := providerFailureCode(provider.ErrorTLS); got != storage.RunFailureProviderTLS {
		t.Fatalf("providerFailureCode(ErrorTLS) = %s, want %s", got, storage.RunFailureProviderTLS)
	}
	for _, err := range []error{
		errors.New(`Post "https://api.example.com/v1": tls: failed to verify certificate: x509: certificate signed by unknown authority`),
		&provider.ClassifiedError{Code: provider.ErrorTLS, Message: "模型接口证书校验失败，请检查证书配置或系统时间。"},
	} {
		stop, code := classifyTaskFailure("provider_error", err, false)
		if stop != storage.RunStopTemporaryFailure || code != storage.RunFailureProviderTLS {
			t.Fatalf("TLS classification = %s/%s, want temporary_failure/provider_tls", stop, code)
		}
	}
	for _, status := range []int{520, 521, 522, 523, 524} {
		err := &openai.APIError{HTTPStatusCode: status, Message: "edge error"}
		stop, code := classifyTaskFailure("provider_error", err, false)
		if stop != storage.RunStopTemporaryFailure || code != storage.RunFailureProviderServer {
			t.Fatalf("HTTP %d classification = %s/%s, want provider_server", status, stop, code)
		}
	}
	stop, code := classifyTaskFailure("provider_error", &openai.APIError{HTTPStatusCode: 408, Message: "timeout"}, false)
	if stop != storage.RunStopTemporaryFailure || code != storage.RunFailureProviderTimeout {
		t.Fatalf("HTTP 408 classification = %s/%s, want provider_timeout", stop, code)
	}
}
