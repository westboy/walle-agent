package rag

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"walle-agent/internal/provider"
)

// 知识库稳定错误码：前端只消费 code/action，不解析错误英文。
const (
	ErrorCodeSourceMissing      = "source_missing"
	ErrorCodeSourceUnreadable   = "source_unreadable"
	ErrorCodeSourceModified     = "source_modified"
	ErrorCodeUnsupportedType    = "unsupported_type"
	ErrorCodeNoContent          = "no_content"
	ErrorCodeDuplicate          = "duplicate"
	ErrorCodeNoEmbeddingModel   = "no_embedding_model"
	ErrorCodeProviderDisabled   = "provider_disabled"
	ErrorCodeProviderAuth       = "provider_auth"
	ErrorCodeProviderQuota      = "provider_quota"
	ErrorCodeProviderRateLimit  = "provider_rate_limit"
	ErrorCodeProviderTimeout    = "provider_timeout"
	ErrorCodeProviderNetwork    = "provider_network"
	ErrorCodeProviderServer     = "provider_server"
	ErrorCodeProviderInvalid    = "provider_invalid_request"
	ErrorCodeModelNotFound      = "model_not_found"
	ErrorCodeInterrupted        = "interrupted"
	ErrorCodeCancelled          = "cancelled"
	ErrorCodeStorage            = "storage"
	ErrorCodeInternal           = "internal"
	ErrorActionRetry            = "retry"
	ErrorActionSelectModel      = "select_model"
	ErrorActionReplaceSource    = "replace_source"
	ErrorActionReplaceDuplicate = "replace_duplicate"
	ErrorActionNone             = "none"
)

// OperationError 是面向知识库用户与界面的可判定错误，保留底层错误链用于诊断。
type OperationError struct {
	Code      string
	Message   string
	Action    string
	Retryable bool
	Err       error
}

func (e *OperationError) Error() string { return e.Message }
func (e *OperationError) Unwrap() error { return e.Err }

// DuplicateError 表示相同内容已经入库，携带已有文档以便界面确认替换。
type DuplicateError struct {
	DocumentID   string
	DocumentName string
}

func (e *DuplicateError) Error() string {
	return fmt.Sprintf("文档「%s」已存在，无需重复导入", e.DocumentName)
}

// ClassifyError 把解析、嵌入和存储错误转换为稳定恢复元数据。
func ClassifyError(err error) *OperationError {
	if err == nil {
		return nil
	}
	if classified, ok := errors.AsType[*OperationError](err); ok {
		return classified
	}
	if duplicate, ok := errors.AsType[*DuplicateError](err); ok {
		return &OperationError{Code: ErrorCodeDuplicate, Message: duplicate.Error(), Action: ErrorActionReplaceDuplicate, Retryable: false, Err: err}
	}
	if errors.Is(err, context.Canceled) {
		return &OperationError{Code: ErrorCodeCancelled, Message: "导入已取消", Action: ErrorActionRetry, Retryable: true, Err: err}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &OperationError{Code: ErrorCodeProviderTimeout, Message: "处理超时，请稍后重试", Action: ErrorActionRetry, Retryable: true, Err: err}
	}
	if errors.Is(err, os.ErrNotExist) {
		return &OperationError{Code: ErrorCodeSourceMissing, Message: "源文件不存在或已被移动，请重新选择文件", Action: ErrorActionReplaceSource, Retryable: false, Err: err}
	}
	if errors.Is(err, os.ErrPermission) {
		return &OperationError{Code: ErrorCodeSourceUnreadable, Message: "无法读取源文件，请检查文件权限", Action: ErrorActionReplaceSource, Retryable: false, Err: err}
	}
	if errors.Is(err, ErrUnsupportedFileType) {
		return &OperationError{Code: ErrorCodeUnsupportedType, Message: "暂不支持这种文件类型，请转换为 TXT、Markdown、PDF 或支持的代码文件", Action: ErrorActionReplaceSource, Retryable: false, Err: err}
	}
	if errors.Is(err, ErrNoExtractableText) {
		return &OperationError{Code: ErrorCodeNoContent, Message: "文档没有可提取文字，扫描件暂不支持 OCR", Action: ErrorActionReplaceSource, Retryable: false, Err: err}
	}
	if errors.Is(err, ErrNoEmbeddingModel) {
		return &OperationError{Code: ErrorCodeNoEmbeddingModel, Message: "请先选择嵌入模型，再导入文档", Action: ErrorActionSelectModel, Retryable: false, Err: err}
	}
	if errors.Is(err, provider.ErrProviderDisabled) {
		return &OperationError{Code: ErrorCodeProviderDisabled, Message: "嵌入模型所属供应商已停用，请重新选择可用模型", Action: ErrorActionSelectModel, Retryable: false, Err: err}
	}
	var providerErr *provider.ClassifiedError
	if errors.As(err, &providerErr) {
		mapped := map[provider.ErrorCode]struct {
			code      string
			message   string
			action    string
			retryable bool
		}{
			provider.ErrorAuth:           {ErrorCodeProviderAuth, "API Key 无效或未配置，请检查模型供应商", ErrorActionSelectModel, false},
			provider.ErrorQuota:          {ErrorCodeProviderQuota, "账户余额或额度不足，请检查模型供应商", ErrorActionSelectModel, false},
			provider.ErrorRateLimit:      {ErrorCodeProviderRateLimit, "嵌入请求被限流，请稍后重试", ErrorActionRetry, true},
			provider.ErrorTimeout:        {ErrorCodeProviderTimeout, "嵌入请求超时，请稍后重试", ErrorActionRetry, true},
			provider.ErrorNetwork:        {ErrorCodeProviderNetwork, "无法连接嵌入服务，请检查网络后重试", ErrorActionRetry, true},
			provider.ErrorServer:         {ErrorCodeProviderServer, "嵌入服务暂时不可用，请稍后重试", ErrorActionRetry, true},
			provider.ErrorInvalidRequest: {ErrorCodeProviderInvalid, "嵌入服务拒绝了请求，请检查模型是否支持向量化", ErrorActionSelectModel, false},
			provider.ErrorModelNotFound:  {ErrorCodeModelNotFound, "嵌入模型不存在，请重新选择模型", ErrorActionSelectModel, false},
		}
		if item, ok := mapped[providerErr.Code]; ok {
			return &OperationError{Code: item.code, Message: item.message, Action: item.action, Retryable: item.retryable, Err: err}
		}
		return &OperationError{Code: ErrorCodeProviderServer, Message: "嵌入服务处理失败，请稍后重试", Action: ErrorActionRetry, Retryable: true, Err: err}
	}
	message := strings.TrimSpace(err.Error())
	if message == "" {
		message = "操作失败，请重试"
	}
	return &OperationError{Code: ErrorCodeInternal, Message: message, Action: ErrorActionRetry, Retryable: true, Err: err}
}
