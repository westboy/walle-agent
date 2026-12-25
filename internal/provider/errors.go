package provider

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"walle-agent/internal/storage"

	"github.com/cloudwego/eino-ext/components/model/openai"
)

var (
	// ErrModelNotChat 表示所选模型明确用于嵌入，不能发送对话请求。
	ErrModelNotChat = errors.New("所选模型是嵌入模型，不能用于对话")
	// ErrModelNotEmbedding 表示所选模型明确用于对话，不能发送嵌入请求。
	ErrModelNotEmbedding = errors.New("所选模型不是嵌入模型，请在供应商设置中调整模型用途")
)

// ErrorCode is a stable machine-readable provider failure category.
type ErrorCode string

const (
	ErrorContextWindow  ErrorCode = "context_window_exceeded"
	ErrorContextSummary ErrorCode = "context_compression_failed"
	ErrorAuth           ErrorCode = "provider_auth"
	ErrorQuota          ErrorCode = "provider_quota"
	ErrorRateLimit      ErrorCode = "provider_rate_limit"
	ErrorTimeout        ErrorCode = "provider_timeout"
	ErrorNetwork        ErrorCode = "provider_network"
	ErrorServer         ErrorCode = "provider_server"
	ErrorInvalidRequest ErrorCode = "provider_invalid_request"
	ErrorModelNotFound  ErrorCode = "model_not_found"
	ErrorInternal       ErrorCode = "internal"
)

// ClassifiedError preserves the cause while exposing safe user-facing recovery metadata.
type ClassifiedError struct {
	Code      ErrorCode
	Message   string
	Retryable bool
	Err       error
}

func (e *ClassifiedError) Error() string { return e.Message }
func (e *ClassifiedError) Unwrap() error { return e.Err }

// ClassifyError converts provider and transport failures into stable recovery categories.
func ClassifyError(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := errors.AsType[*ClassifiedError](err); ok {
		return err
	}
	message := strings.ToLower(err.Error())
	code := ErrorInternal
	text := "模型服务暂时无法完成请求"
	retryable := false
	switch {
	case strings.Contains(message, "context_length_exceeded"), strings.Contains(message, "maximum context length"):
		code, text = ErrorContextWindow, "模型上下文空间不足，请缩小读取范围或精简输入后继续。"
	case strings.Contains(message, "401") || strings.Contains(message, "unauthorized") || strings.Contains(message, "api key"):
		code, text = ErrorAuth, "API Key 无效或未配置，请检查模型 Provider"
	case strings.Contains(message, "402") || strings.Contains(message, "insufficient balance") || strings.Contains(message, "quota"):
		code, text = ErrorQuota, "账户余额或额度不足，请检查 Provider 账户"
	case strings.Contains(message, "429") || strings.Contains(message, "too many requests") || strings.Contains(message, "rate limit"):
		code, text, retryable = ErrorRateLimit, "请求被限流，请稍后重试", true
	case strings.Contains(message, "404") || strings.Contains(message, "model not found"):
		code, text = ErrorModelNotFound, "模型不存在，请检查模型配置"
	case strings.Contains(message, "400") || strings.Contains(message, "invalid request") || strings.Contains(message, "invalid parameter") ||
		strings.Contains(message, "422") || strings.Contains(message, "unprocessable"):
		code, text = ErrorInvalidRequest, "模型请求参数无效，请检查模型配置"
	case strings.Contains(message, "timeout") || strings.Contains(message, "timed out") || strings.Contains(message, "deadline exceeded"):
		code, text, retryable = ErrorTimeout, "模型请求超时，请重试", true
	case strings.Contains(message, "connection") || strings.Contains(message, "network") || strings.Contains(message, "dial") || strings.Contains(message, "eof") || strings.Contains(message, "reset by peer"):
		code, text, retryable = ErrorNetwork, "模型服务连接失败，请检查网络后重试", true
	case strings.Contains(message, "500") || strings.Contains(message, "502") || strings.Contains(message, "503") || strings.Contains(message, "504") ||
		strings.Contains(message, "unavailable") || strings.Contains(message, "bad gateway") || strings.Contains(message, "tls") || strings.Contains(message, "ssl"):
		code, text, retryable = ErrorServer, "模型服务暂时不可用，请稍后重试", true
	}
	return &ClassifiedError{Code: code, Message: text, Retryable: retryable, Err: err}
}

// StatusCode 从错误链提取 HTTP 状态。兼容旧调用方，未知时返回 200，诊断只采纳明确的错误码。
func StatusCode(err error) int {
	var apiErr *openai.APIError
	if storage.DiagnosticErrorAs(err, &apiErr) && apiErr.HTTPStatusCode > 0 {
		return apiErr.HTTPStatusCode
	}
	var status interface{ StatusCode() int }
	if storage.DiagnosticErrorAs(err, &status) {
		return status.StatusCode()
	}
	return http.StatusOK
}

// WrapClassified preserves an existing classified error while adding context.
func WrapClassified(err error, format string, args ...any) error {
	if err == nil {
		return nil
	}
	classified := ClassifyError(err)
	if typed, ok := errors.AsType[*ClassifiedError](classified); ok {
		classifiedError := *typed
		classifiedError.Err = fmt.Errorf(format+": %w", append(args, err)...)
		return &classifiedError
	}
	return fmt.Errorf(format+": %w", append(args, err)...)
}
