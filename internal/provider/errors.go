package provider

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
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
	// ErrorIncomplete 表示上游已结束但回复未完整完成，保留已输出内容且不自动重放。
	ErrorIncomplete ErrorCode = "provider_incomplete"
	// ErrorRouteChanged 表示本地路由校验拒绝（供应商停用、模型或端点配置已变化），请求未发出。
	ErrorRouteChanged ErrorCode = "model_route_changed"
	// ErrorTLS 表示 TLS/证书校验失败：配置或证书链问题不会因自动重试自愈，必须禁止盲目重试。
	ErrorTLS      ErrorCode = "provider_tls"
	ErrorInternal ErrorCode = "internal"
)

// UsageRouteChangedNotice 是模型路由拒绝的统一用户/模型可读说明（ClassifyError 与 Run 终态 notice 共用，避免文案漂移）。
const UsageRouteChangedNotice = "模型或供应商配置已变化（可能已停用），本次未发送模型请求。可检查模型配置，或切换模型后继续。"

// ClassifiedError preserves the cause while exposing safe user-facing recovery metadata.
type ClassifiedError struct {
	Code      ErrorCode
	Message   string
	Retryable bool
	Err       error
}

func (e *ClassifiedError) Error() string { return e.Message }
func (e *ClassifiedError) Unwrap() error { return e.Err }

// httpCodePatterns 仅在无有效 HTTP 状态码时按非数字边界兜底匹配文本状态码，避免误命中 4012/4001 等端口或业务 ID。
var httpCodePatterns = func() map[string]*regexp.Regexp {
	patterns := make(map[string]*regexp.Regexp)
	for _, code := range []string{"401", "403", "402", "408", "429", "404", "400", "422", "500", "502", "503", "504", "520", "521", "522", "523", "524"} {
		patterns[code] = regexp.MustCompile(`(?:^|[^0-9])` + code + `(?:$|[^0-9])`)
	}
	return patterns
}()

func containsHTTPCode(message string, codes ...string) bool {
	for _, code := range codes {
		if pattern, ok := httpCodePatterns[code]; ok && pattern.MatchString(message) {
			return true
		}
	}
	return false
}

// ClassifyError converts provider and transport failures into stable recovery categories.
// 文案与 docs/ui-copywriting.md 及前端 taskPresentation.ts 保持同一口径；优先采纳真实 HTTP 状态码，再回退语义关键词。
func ClassifyError(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := errors.AsType[*ClassifiedError](err); ok {
		return err
	}
	message := strings.ToLower(err.Error())
	code := ErrorInternal
	text := "本轮执行遇到未预期的错误，已停止。可查看执行记录了解详情。"
	retryable := false
	// StatusCode 在未知时返回 200，只有 >= 400 才视为上游真实 HTTP 状态。
	status := StatusCode(err)
	hasStatus := status >= 400
	switch {
	case errors.Is(err, ErrUsageRoute):
		// 路由拒绝经 errors.Join、http.Client(*url.Error) 与 Eino 包装后不含 HTTP 状态特征，
		// 必须按领域哨兵识别，避免落入 internal 兜底并谎称模型服务故障引发盲目重派/重试。
		code, text = ErrorRouteChanged, UsageRouteChangedNotice
	case strings.Contains(message, "response.incomplete") || strings.Contains(message, "provider_incomplete"):
		code, text = ErrorIncomplete, "模型回复未完整完成，已保留当前内容。"
	case strings.Contains(message, "context_length_exceeded"), strings.Contains(message, "maximum context length"):
		// 上下文超长常由上游以 HTTP 400 返回，必须先于 400/参数无效判定。
		code, text = ErrorContextWindow, "内容超出模型的上下文限制，请精简输入或缩小读取范围。"
	case hasStatus && (status == http.StatusUnauthorized || status == http.StatusForbidden):
		code, text = ErrorAuth, "无法验证 API 密钥，请检查模型配置。"
	case hasStatus && status == http.StatusPaymentRequired:
		code, text = ErrorQuota, "模型账户余额或可用额度不足，请检查账户。"
	case hasStatus && status == http.StatusRequestTimeout:
		code, text, retryable = ErrorTimeout, "等待模型回复超时，请重试。", true
	case hasStatus && status == http.StatusTooManyRequests:
		code, text, retryable = ErrorRateLimit, "请求过于频繁，请稍后重试。", true
	case hasStatus && status == http.StatusNotFound:
		code, text = ErrorModelNotFound, "模型不存在，请检查模型配置。"
	case hasStatus && (status == http.StatusBadRequest || status == http.StatusUnprocessableEntity):
		code, text = ErrorInvalidRequest, "模型请求参数无效，请检查模型配置。"
	case hasStatus && isServerStatus(status):
		code, text, retryable = ErrorServer, "模型服务暂时不可用，请稍后重试。", true
	case containsHTTPCode(message, "401", "403") || strings.Contains(message, "unauthorized") ||
		strings.Contains(message, "invalid api key") || strings.Contains(message, "api key"):
		code, text = ErrorAuth, "无法验证 API 密钥，请检查模型配置。"
	case containsHTTPCode(message, "402") || strings.Contains(message, "insufficient balance") ||
		strings.Contains(message, "insufficient_quota") || strings.Contains(message, "quota"):
		code, text = ErrorQuota, "模型账户余额或可用额度不足，请检查账户。"
	case containsHTTPCode(message, "429") || strings.Contains(message, "too many requests") || strings.Contains(message, "rate limit"):
		code, text, retryable = ErrorRateLimit, "请求过于频繁，请稍后重试。", true
	case containsHTTPCode(message, "404") || strings.Contains(message, "model not found") || strings.Contains(message, "model_not_found"):
		code, text = ErrorModelNotFound, "模型不存在，请检查模型配置。"
	case containsHTTPCode(message, "400", "422") || strings.Contains(message, "invalid request") || strings.Contains(message, "invalid parameter") ||
		strings.Contains(message, "invalid_request_error") || strings.Contains(message, "unprocessable"):
		code, text = ErrorInvalidRequest, "模型请求参数无效，请检查模型配置。"
	case strings.Contains(message, "tls") || strings.Contains(message, "ssl") || strings.Contains(message, "certificate") || strings.Contains(message, "x509"):
		// TLS/证书关键词必须先于 connection/timeout，避免 tls handshake 被泛网络文案抢走并触发自动重试。
		code, text, retryable = ErrorTLS, "模型接口证书校验失败，请检查证书配置或系统时间。", false
	case containsHTTPCode(message, "408") || strings.Contains(message, "timeout") || strings.Contains(message, "timed out") || strings.Contains(message, "deadline exceeded"):
		code, text, retryable = ErrorTimeout, "等待模型回复超时，请重试。", true
	case strings.Contains(message, "connection") || strings.Contains(message, "network") || strings.Contains(message, "dial") || strings.Contains(message, "eof") || strings.Contains(message, "reset by peer"):
		code, text, retryable = ErrorNetwork, "模型服务连接失败，请检查网络后重试。", true
	case containsHTTPCode(message, "500", "502", "503", "504", "520", "521", "522", "523", "524") ||
		strings.Contains(message, "unavailable") || strings.Contains(message, "bad gateway"):
		code, text, retryable = ErrorServer, "模型服务暂时不可用，请稍后重试。", true
	}
	return &ClassifiedError{Code: code, Message: text, Retryable: retryable, Err: err}
}

func isServerStatus(status int) bool {
	switch status {
	case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout,
		520, 521, 522, 523, 524:
		return true
	default:
		return false
	}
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
