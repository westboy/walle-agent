package docgen

import (
	"context"
	"errors"
	"fmt"
)

var (
	// ErrValidation 表示模型可修正的 IR、模板或素材校验失败。
	ErrValidation = errors.New("document validation failed")
	// ErrBackendUnavailable 表示目标格式所需可选后端不可用。
	ErrBackendUnavailable = errors.New("document backend unavailable")
	// ErrTemplateInvalid 表示用户模板包不满足安全或结构约束。
	ErrTemplateInvalid = errors.New("document template invalid")
	// ErrRenderFailed 表示渲染或自验内部失败。
	ErrRenderFailed = errors.New("document render failed")
	// ErrPDFBackendTimeout 表示 PDF 转换超时；具体错误保留底层 cause。
	ErrPDFBackendTimeout = errors.New("pdf backend timeout")
	// ErrPPTXBackendTimeout 表示 PPTX 转换超时；具体错误保留底层 cause。
	ErrPPTXBackendTimeout = errors.New("pptx backend timeout")
	// ErrPDFConvertFailed 表示 PDF 转换失败或产物无效。
	ErrPDFConvertFailed = errors.New("pdf conversion failed")
	// ErrPPTXConvertFailed 表示 PPTX 转换失败或产物无效。
	ErrPPTXConvertFailed = errors.New("pptx conversion failed")
)

// ValidationError 聚合带 JSON 路径的校验问题，便于模型一次修正。
type ValidationError struct {
	Issues []Issue
}

func (e *ValidationError) Error() string {
	if e == nil || len(e.Issues) == 0 {
		return ErrValidation.Error()
	}
	return fmt.Sprintf("%s: %s", ErrValidation, e.Issues[0].Message)
}

// Unwrap 让 errors.Is 同时匹配领域哨兵。
func (e *ValidationError) Unwrap() error { return ErrValidation }

// PDFBackendTimeoutError 保留超时根因，并通过 NonFatalTimeout 避免单次转换超时杀死整轮 Run。
type PDFBackendTimeoutError struct {
	Cause error
}

func (e *PDFBackendTimeoutError) Error() string {
	if e == nil {
		return ErrPDFBackendTimeout.Error()
	}
	if errors.Is(e.Cause, context.DeadlineExceeded) {
		return ErrPDFBackendTimeout.Error() + ": context deadline exceeded"
	}
	return ErrPDFBackendTimeout.Error()
}

func (e *PDFBackendTimeoutError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func (e *PDFBackendTimeoutError) Is(target error) bool { return target == ErrPDFBackendTimeout }

func (e *PDFBackendTimeoutError) NonFatalTimeout() bool { return true }

// PPTXBackendTimeoutError 保留 PPTX 后端超时根因，并避免单次转换超时杀死整轮 Run。
type PPTXBackendTimeoutError struct {
	Cause error
}

func (e *PPTXBackendTimeoutError) Error() string {
	if e == nil {
		return ErrPPTXBackendTimeout.Error()
	}
	if errors.Is(e.Cause, context.DeadlineExceeded) {
		return ErrPPTXBackendTimeout.Error() + ": context deadline exceeded"
	}
	return ErrPPTXBackendTimeout.Error()
}

func (e *PPTXBackendTimeoutError) Unwrap() error { return e.Cause }

func (e *PPTXBackendTimeoutError) Is(target error) bool { return target == ErrPPTXBackendTimeout }

func (e *PPTXBackendTimeoutError) NonFatalTimeout() bool { return true }

func validationError(issues ...Issue) error {
	if len(issues) == 0 {
		return ErrValidation
	}
	return &ValidationError{Issues: issues}
}

func renderError(kind string, cause error) error {
	if cause == nil {
		return fmt.Errorf("%w: %s", ErrRenderFailed, kind)
	}
	return fmt.Errorf("%w: %s: %w", ErrRenderFailed, kind, cause)
}

func checkContext(ctx Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}
