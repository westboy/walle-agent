package provider

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/cloudwego/eino-ext/components/model/openai"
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

func TestClassifyErrorUsageRouteSurvivesTransportWrapping(t *testing.T) {
	// 模拟 usageTransport.check 的 errors.Join + http.Client(*url.Error) + Eino 节点包装链。
	joined := errors.Join(ErrUsageRoute, errors.New("usage receipt not sent"))
	urlErr := &url.Error{Op: "Post", URL: "http://127.0.0.1:8080/v1/chat/completions", Err: joined}
	wrapped := fmt.Errorf("[NodeRunError] node path: [node_1, ChatModel]: %w", urlErr)
	if !errors.Is(wrapped, ErrUsageRoute) {
		t.Fatalf("test wrapper chain must preserve errors.Is(ErrUsageRoute): %v", wrapped)
	}
	classified := ClassifyError(wrapped)
	var typed *ClassifiedError
	if !errors.As(classified, &typed) {
		t.Fatalf("classified error = %T, want *ClassifiedError", classified)
	}
	if typed.Code != ErrorRouteChanged || typed.Retryable || typed.Message != UsageRouteChangedNotice {
		t.Fatalf("usage route error misclassified: %+v", typed)
	}
	if strings.Contains(typed.Message, "模型服务暂时无法完成") || !errors.Is(classified, ErrUsageRoute) {
		t.Fatalf("usage route classification lost accurate message or cause: %+v", typed)
	}
}

type statusOnlyError struct {
	status int
	text   string
}

func (e *statusOnlyError) Error() string   { return e.text }
func (e *statusOnlyError) StatusCode() int { return e.status }

func TestClassifyErrorPrioritizesHTTPStatusCodes(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		message   string
		code      ErrorCode
		retryable bool
	}{
		{name: "401 auth", status: 401, message: "bad credential", code: ErrorAuth},
		{name: "403 auth", status: 403, message: "forbidden", code: ErrorAuth},
		{name: "402 quota", status: 402, message: "payment required", code: ErrorQuota},
		{name: "408 timeout", status: 408, message: "request timeout", code: ErrorTimeout, retryable: true},
		{name: "429 rate limit", status: 429, message: "slow down", code: ErrorRateLimit, retryable: true},
		{name: "404 model", status: 404, message: "no such route", code: ErrorModelNotFound},
		{name: "422 invalid", status: 422, message: "schema mismatch", code: ErrorInvalidRequest},
		{name: "500 server", status: 500, message: "boom", code: ErrorServer, retryable: true},
		{name: "520 cloudflare unknown", status: 520, message: "web server returns an unknown error", code: ErrorServer, retryable: true},
		{name: "521 cloudflare down", status: 521, message: "web server is down", code: ErrorServer, retryable: true},
		{name: "522 cloudflare timeout", status: 522, message: "connection timed out", code: ErrorServer, retryable: true},
		{name: "523 cloudflare origin unreachable", status: 523, message: "origin is unreachable", code: ErrorServer, retryable: true},
		{name: "524 cloudflare response timeout", status: 524, message: "a timeout occurred", code: ErrorServer, retryable: true},
		{name: "400 with context_length_exceeded stays context window", status: 400, message: "context_length_exceeded: too many tokens", code: ErrorContextWindow},
		{name: "400 with maximum context length stays context window", status: 400, message: "maximum context length is 8192 tokens", code: ErrorContextWindow},
		{name: "520 must not fall into string timeout match", status: 520, message: "origin timeout", code: ErrorServer, retryable: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			for _, cause := range []error{
				&statusOnlyError{status: test.status, text: test.message},
				&openai.APIError{HTTPStatusCode: test.status, Message: test.message},
			} {
				wrapped := fmt.Errorf("upstream call failed: %w", cause)
				classified := ClassifyError(wrapped)
				var typed *ClassifiedError
				if !errors.As(classified, &typed) {
					t.Fatalf("classified error = %T, want *ClassifiedError", classified)
				}
				if typed.Code != test.code || typed.Retryable != test.retryable {
					t.Fatalf("status %d (%T) classified = %+v, want code=%s retryable=%v", test.status, cause, typed, test.code, test.retryable)
				}
				if !strings.HasSuffix(typed.Message, "。") || strings.Contains(typed.Message, "Provider") || strings.Contains(typed.Message, "API Key") {
					t.Fatalf("message not aligned with standard Chinese copy: %q", typed.Message)
				}
			}
		})
	}
}

func TestClassifyErrorDoesNotMatchDigitsInsideIDsOrPorts(t *testing.T) {
	for _, message := range []string{
		`Post "https://api.example.com/v1/chat/completions": dial tcp 10.0.0.2:4012: connect: connection refused`,
		"request failed for resource id 4001 in shard 14012",
		"document 401204 failed validation rule 14001",
	} {
		classified := ClassifyError(errors.New(message))
		var typed *ClassifiedError
		if !errors.As(classified, &typed) {
			t.Fatalf("classified error = %T", classified)
		}
		if typed.Code == ErrorAuth || typed.Code == ErrorInvalidRequest {
			t.Fatalf("numeric ID/port substring misclassified %q as %s", message, typed.Code)
		}
	}
	// 真实独立状态码文本仍须被识别。
	got := ClassifyError(errors.New("upstream status code: 401, request rejected"))
	var typed *ClassifiedError
	if !errors.As(got, &typed) || typed.Code != ErrorAuth {
		t.Fatalf("standalone 401 code not recognized as auth: %+v", got)
	}
}

func TestClassifyErrorTLSIsNonRetryableAndSpecific(t *testing.T) {
	cause := &url.Error{Op: "Post", URL: "https://api.example.com/v1/chat/completions",
		Err: errors.New("tls: failed to verify certificate: x509: certificate signed by unknown authority")}
	classified := ClassifyError(fmt.Errorf("model call: %w", cause))
	var typed *ClassifiedError
	if !errors.As(classified, &typed) {
		t.Fatalf("classified error = %T, want *ClassifiedError", classified)
	}
	if typed.Code != ErrorTLS || string(typed.Code) != "provider_tls" || typed.Retryable {
		t.Fatalf("TLS classification = %+v, want provider_tls retryable=false", typed)
	}
	if typed.Message != "模型接口证书校验失败，请检查证书配置或系统时间。" || !errors.Is(classified, cause) {
		t.Fatalf("TLS message or cause mismatch: %+v", typed)
	}
	// tls handshake 不得被 connection 关键词抢成可重试的网络错误。
	if handshake := ClassifyError(errors.New("dial tcp: tls handshake: x509 certificate expired")); func() bool {
		var c *ClassifiedError
		errors.As(handshake, &c)
		return c == nil || c.Code != ErrorTLS || c.Retryable
	}() {
		t.Fatalf("tls handshake error misclassified: %v", handshake)
	}
}

func TestClassifyErrorUsageRouteBeatsStatusAndTLS(t *testing.T) {
	cause := &openai.APIError{HTTPStatusCode: 401, Message: "tls certificate unauthorized"}
	joined := errors.Join(ErrUsageRoute, cause)
	classified := ClassifyError(joined)
	var typed *ClassifiedError
	if !errors.As(classified, &typed) {
		t.Fatalf("classified error = %T", classified)
	}
	if typed.Code != ErrorRouteChanged || typed.Message != UsageRouteChangedNotice || typed.Retryable {
		t.Fatalf("ErrUsageRoute must win first: %+v", typed)
	}
}
