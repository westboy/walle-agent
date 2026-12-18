package provider

import (
	"errors"
	"testing"
)

func TestClassifyErrorUsesStableRecoveryCategories(t *testing.T) {
	tests := []struct {
		name      string
		message   string
		code      ErrorCode
		retryable bool
	}{
		{name: "unauthorized", message: "HTTP 401 Unauthorized", code: ErrorAuth},
		{name: "quota", message: "HTTP 402 Insufficient Balance", code: ErrorQuota},
		{name: "rate limit", message: "HTTP 429 Too Many Requests", code: ErrorRateLimit, retryable: true},
		{name: "timeout", message: "context deadline exceeded", code: ErrorTimeout, retryable: true},
		{name: "network", message: "dial tcp connection reset by peer", code: ErrorNetwork, retryable: true},
		{name: "server", message: "HTTP 503 Service Unavailable", code: ErrorServer, retryable: true},
		{name: "invalid request", message: "HTTP 400 invalid parameter", code: ErrorInvalidRequest},
		{name: "unprocessable entity", message: "HTTP 422 Unprocessable Entity", code: ErrorInvalidRequest},
		{name: "missing model", message: "HTTP 404 model not found", code: ErrorModelNotFound},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cause := errors.New(test.message)
			classified := ClassifyError(cause)
			var typed *ClassifiedError
			if !errors.As(classified, &typed) {
				t.Fatalf("classified error = %T, want *ClassifiedError", classified)
			}
			if typed.Code != test.code || typed.Retryable != test.retryable {
				t.Fatalf("classified = %+v, want code=%s retryable=%v", typed, test.code, test.retryable)
			}
			if !errors.Is(classified, cause) || typed.Message == "" {
				t.Fatalf("classified error lost cause or message: %+v", typed)
			}
		})
	}
}

func TestClassifyErrorPreservesExistingClassification(t *testing.T) {
	original := &ClassifiedError{Code: ErrorQuota, Message: "quota", Err: errors.New("cause")}
	if got := ClassifyError(original); got != original {
		t.Fatalf("existing classification was replaced: %+v", got)
	}
}
