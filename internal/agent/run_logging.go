package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"strings"
	"time"

	"walle-agent/internal/provider"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/callbacks"
	"github.com/cloudwego/eino/components"
	"go.uber.org/zap"
)

// 配置中允许自定义名称，只输出来自程序内置目录的模型 ID。
var builtinModelIDs = func() map[string]bool {
	ids := make(map[string]bool)
	for _, p := range provider.Templates() {
		for _, m := range p.Models {
			ids[m.ID] = true
		}
	}
	return ids
}()

func logModel(modelID string) string {
	if builtinModelIDs[modelID] {
		return modelID
	}
	return "custom"
}

func (e *Engine) logPrepareFailure(err error, runID string) {
	if errors.Is(err, context.Canceled) {
		return
	}
	fields := diagnosticFields(err)
	if runID != "" {
		fields = append(fields, zap.String("run_id", runID))
	}
	e.logger.Warn("run.prepare_failed", fields...)
}

// 每轮独立构造，不在异步回调中从“当前会话”反查身份。
// 完全访问终态保留脱敏诊断；下游 detail 不具备记录能力，避免组件和工具明细旁路。
type runLog struct {
	terminal, detail *zap.Logger
	started          time.Time
	restricted       bool
	availability     *toolAvailability
}

func (e *Engine) newRunLog(runID, conversationID, messageID, source string, opts RunOptions, started time.Time) runLog {
	l := e.logger.With(zap.String("run_id", runID))
	availability := newToolAvailability(e.toolReg, opts.WorkspaceBound)
	if opts.fullAccess != nil {
		return runLog{terminal: l.WithOptions(zap.AddCallerSkip(1)), detail: zap.NewNop(), started: started, restricted: true, availability: availability}
	}
	fields := []zap.Field{
		zap.String("conversation_id", conversationID), zap.String("message_id", messageID), zap.String("source", source),
	}
	if opts.ParentRunID != "" {
		fields = append(fields, zap.String("parent_run_id", opts.ParentRunID))
	}
	if opts.previousTaskRunID != "" {
		fields = append(fields, zap.String("continuation_of_run_id", opts.previousTaskRunID))
	}
	if opts.conversationTaskID != "" {
		fields = append(fields, zap.String("conversation_task_id", opts.conversationTaskID))
	}
	if opts.PlanID != "" {
		fields = append(fields, zap.String("plan_id", opts.PlanID), zap.Int("plan_version", opts.PlanVersion))
	}
	if opts.GoalID != "" {
		fields = append(fields, zap.String("goal_id", opts.GoalID))
	}
	if opts.ScheduleTaskID != "" {
		fields = append(fields, zap.String("schedule_task_id", opts.ScheduleTaskID))
	}
	l = l.With(fields...)
	// 终态统一经过 finish，源码位置指向调用它的收尾分支。
	return runLog{terminal: l.WithOptions(zap.AddCallerSkip(1)), detail: l, started: started, availability: availability}
}

// 只观察组件级失败。Graph/Chain 会再次上报同一错误，流中断由消费方处理。
func (r runLog) callbacks() []adk.AgentRunOption {
	if r.restricted {
		return nil
	}
	handler := callbacks.NewHandlerBuilder().OnErrorFn(func(ctx context.Context, info *callbacks.RunInfo, err error) context.Context {
		if info != nil && (info.Component == components.ComponentOfChatModel || info.Component == components.ComponentOfTool) {
			// 长任务运行期间也可以打开 DEBUG，按错误发生时的级别决定是否记录。
			if entry := r.detail.Check(zap.DebugLevel, "eino.component_error"); entry != nil {
				fields := []zap.Field{zap.String("component", string(info.Component))}
				entry.Write(append(fields, diagnosticFields(err)...)...)
			}
		}
		return ctx
	}).Build()
	return []adk.AgentRunOption{adk.WithCallbacks(handler)}
}

func (r runLog) finish(event, phase, at string, result RunResult, cause error, extra ...zap.Field) {
	level := zap.InfoLevel
	switch event {
	case "run.persistence_failed":
		level = zap.ErrorLevel
	case "run.failed":
		level = zap.WarnLevel
		if result.FailureCode == storage.RunFailureInternal || result.FailureCode == storage.RunFailureOperationUnknown ||
			result.FailureCode == storage.RunFailureUsagePersistence || result.FailureCode == storage.RunFailureToolBatchFailed ||
			result.FailureCode == storage.RunFailureOperationEvidence || result.FailureCode == storage.RunFailureTerminalPersistence ||
			result.FailureCode == storage.RunFailureTaskStateConflict {
			level = zap.ErrorLevel
		}
	}
	entry := r.terminal.Check(level, event)
	if entry == nil {
		return
	}
	fields := []zap.Field{zap.Int64("elapsed_ms", time.Since(r.started).Milliseconds())}
	if result.StopReason != "" {
		fields = append(fields, zap.String("stop_reason", string(result.StopReason)))
	}
	if result.FailureCode != "" {
		fields = append(fields, zap.String("failure_code", string(result.FailureCode)), zap.String("code", string(result.FailureCode)))
	}
	if phase != "" {
		fields = append(fields, zap.String("failure_phase", phase))
	}
	if cause != nil {
		fields = append(fields, zap.String("observed_at", at))
		fields = append(fields, diagnosticFields(cause)...)
		if level == zap.ErrorLevel {
			fields = append(fields, zap.String("stack_kind", "observer"), zap.Strings("stack", observationStackForError(cause)))
		}
	}
	fields = append(fields, extra...)
	entry.Write(fields...)
}

// diagnosticKinds 分离外层执行停因与底层根因，避免工具批次包装遮住网络、文件或数据库异常。
func diagnosticKinds(err error) (kind, rootKind string) {
	kind, rootKind = "unknown", "unknown"
	status := provider.StatusCode(err)
	_, hasDBCode := storage.DatabaseErrorCode(err)
	var syntax *json.SyntaxError
	var network net.Error
	switch {
	case errors.Is(err, provider.ErrUsagePersistence):
		kind = "usage_persistence"
	case errors.Is(err, provider.ErrUsageRoute):
		kind = "model_route_changed"
	case errors.Is(err, tools.ErrConversationProgress):
		kind = "conversation_progress"
	case errors.Is(err, tools.ErrProgressDisplay):
		kind = "conversation_progress_display"
	case errors.Is(err, tools.ErrProgressCallUnavailable):
		kind = "progress_call_unavailable"
	case errors.Is(err, tools.ErrOperationEvidence):
		kind = "operation_evidence"
	case errors.Is(err, storage.ErrTaskConflict):
		kind = "task_state_conflict"
	case errors.Is(err, storage.ErrFinalizationConflict):
		kind = "finalization_conflict"
	case errors.Is(err, tools.ErrOperationOutcome):
		kind = "operation_outcome"
	case errors.Is(err, errToolBatchFailed):
		kind = "tool_batch_failed"
	case errors.Is(err, context.DeadlineExceeded):
		kind = "deadline"
	case errors.Is(err, context.Canceled):
		kind = "cancelled"
	case errors.Is(err, io.ErrUnexpectedEOF):
		kind = "unexpected_eof"
	case storage.DiagnosticErrorAs(err, &syntax):
		kind = "json_syntax"
	case status >= 400 && status < 600:
		kind = "http"
	case hasDBCode:
		kind = "database_error"
	case errors.Is(err, os.ErrNotExist):
		kind = "not_found"
	case errors.Is(err, os.ErrPermission):
		kind = "permission"
	case storage.DiagnosticErrorAs(err, &network):
		kind = "network"
	}
	switch {
	case errors.Is(err, provider.ErrUsageRoute):
		rootKind = "model_route_changed"
	case storage.DiagnosticErrorIs(err, storage.ErrTaskConflict):
		rootKind = "task_state_conflict"
	case storage.DiagnosticErrorIs(err, storage.ErrFinalizationConflict):
		rootKind = "finalization_conflict"
	case storage.DiagnosticErrorIs(err, storage.ErrProgressConflict):
		rootKind = "progress_conflict"
	case hasDBCode:
		rootKind = "database_error"
	case storage.DiagnosticErrorIs(err, context.DeadlineExceeded):
		rootKind = "deadline"
	case storage.DiagnosticErrorIs(err, context.Canceled):
		rootKind = "cancelled"
	case storage.DiagnosticErrorIs(err, io.ErrUnexpectedEOF):
		rootKind = "unexpected_eof"
	case storage.DiagnosticErrorAs(err, &syntax):
		rootKind = "json_syntax"
	case status >= 400 && status < 600:
		rootKind = "http"
	case storage.DiagnosticErrorIs(err, os.ErrNotExist):
		rootKind = "not_found"
	case storage.DiagnosticErrorIs(err, os.ErrPermission):
		rootKind = "permission"
	case storage.DiagnosticErrorAs(err, &network):
		rootKind = "network"
	case storage.DiagnosticErrorIs(err, tools.ErrOperationOutcome):
		rootKind = "operation_outcome"
	}
	return kind, rootKind
}

// 记录清理后的根因文本、错误链和确定数值；错误对象仍保留给业务分类使用。
func diagnosticFields(err error) []zap.Field {
	fields := []zap.Field{zap.String("error_type", fmt.Sprintf("%T", err))}
	if text := storage.DiagnosticErrorText(err); text != "" {
		fields = append(fields, zap.String("error", text))
	}
	var syntax *json.SyntaxError
	status := provider.StatusCode(err)
	dbCode, hasDBCode := storage.DatabaseErrorCode(err)
	kind, rootKind := diagnosticKinds(err)
	if storage.DiagnosticErrorAs(err, &syntax) {
		fields = append(fields, zap.Int64("offset", syntax.Offset))
	}
	if status >= 400 && status < 600 {
		fields = append(fields, zap.Int("http_status", status))
	}
	var batch interface {
		UnfinishedToolNames() []string
		UnfinishedToolCount() int
	}
	if errors.As(err, &batch) {
		fields = append(fields, zap.Int("unfinished_tool_count", batch.UnfinishedToolCount()))
		if names := batch.UnfinishedToolNames(); len(names) > 0 {
			fields = append(fields, zap.Strings("unfinished_tools", names))
		}
	}
	if stage, operationID, ok := tools.OperationEvidenceDetails(err); ok {
		fields = append(fields, zap.String("operation_stage", stage))
		if operationID != "" {
			fields = append(fields, zap.String("operation_id", operationID))
		}
	}
	if expected, actual, ok := storage.TaskConflictDetails(err); ok {
		fields = append(fields, zap.Int64("task_expected_revision", expected), zap.Int64("task_actual_revision", actual))
	}
	if conflict, ok := storage.ProgressConflictInfo(err); ok {
		fields = append(fields,
			zap.String("progress_conflict_kind", string(conflict.Kind)),
			zap.String("progress_stage", conflict.Stage),
			zap.Int64("progress_expected_revision", conflict.ExpectedRevision),
			zap.Int64("progress_actual_revision", conflict.ActualRevision),
			zap.Int64("progress_expected_length", conflict.ExpectedLength),
			zap.Int64("progress_actual_length", conflict.ActualLength),
		)
		if conflict.PartID != "" {
			fields = append(fields, zap.String("progress_part_id", conflict.PartID))
		}
		if conflict.BatchID != "" {
			fields = append(fields, zap.String("progress_batch_id", conflict.BatchID))
		}
		if conflict.CallID != "" {
			fields = append(fields, zap.String("progress_call_id", conflict.CallID))
		}
	}
	if errors.Is(err, tools.ErrProgressDisplay) || errors.Is(err, tools.ErrConversationProgress) {
		fields = append(fields, zap.Bool("progress_degraded", errors.Is(err, tools.ErrProgressDisplay) && !structuralProgressError(err)))
	}
	if hasDBCode {
		fields = append(fields, zap.Int("sqlite_code", dbCode), zap.String("sqlite_kind", storage.DatabaseErrorKind(dbCode)))
	}
	return append(fields, zap.Strings("error_chain", storage.DiagnosticErrorChain(err, 6)), zap.String("cause_kind", kind), zap.String("root_cause_kind", rootKind))
}

type observedRunFailure struct {
	cause error
	stack []string
}

func (f *observedRunFailure) Error() string              { return f.cause.Error() }
func (f *observedRunFailure) Unwrap() error              { return f.cause }
func (f *observedRunFailure) ObservationStack() []string { return f.stack }

func observationStackForError(err error) []string {
	var observed interface{ ObservationStack() []string }
	if errors.As(err, &observed) {
		return observed.ObservationStack()
	}
	return observationStack()
}

// 记录接收异常的调用栈，不能据此还原模型 SDK 其他 goroutine 的栈。
func observationStack() []string {
	var pcs [16]uintptr
	n := runtime.Callers(3, pcs[:])
	frames := runtime.CallersFrames(pcs[:n])
	var lines []string
	for {
		frame, more := frames.Next()
		if frame.Function != "" {
			fn := strings.TrimPrefix(frame.Function, "walle-agent/internal/")
			lines = append(lines, fmt.Sprintf("%s %s:%d", fn, frame.File[strings.LastIndexAny(frame.File, "/\\")+1:], frame.Line))
		}
		if !more {
			break
		}
	}
	return lines
}

// PublicError 对外提供安全描述，内部仍能通过错误链判断执行失败的原因。
func (r RunResult) PublicError() error {
	if r.Err == nil {
		return nil
	}
	if r.Status == storage.StatusCancelled {
		return &runFailure{"执行已停止", r.Err}
	}
	if r.notice == "" {
		return &runFailure{"本轮执行失败", r.Err}
	}
	return &runFailure{r.notice, r.Err}
}

type runFailure struct {
	notice string
	cause  error
}

func (f *runFailure) Error() string { return f.notice }
func (f *runFailure) Unwrap() error { return f.cause }

// secondaryDiagnosticError 保留主失败的分类链，并把次级记账/展示失败放入独立诊断链。
// 上层 errors.Is/errors.As 只看到主失败，日志仍可通过 DiagnosticCause 定位次级根因。
type secondaryDiagnosticError struct {
	primary   error
	secondary error
}

func (e *secondaryDiagnosticError) Error() string { return e.primary.Error() }
func (e *secondaryDiagnosticError) Unwrap() error { return e.primary }
func (e *secondaryDiagnosticError) DiagnosticCause() error {
	return e.secondary
}

func withSecondaryDiagnostic(primary, secondary error) error {
	if primary == nil {
		return secondary
	}
	if secondary == nil {
		return primary
	}
	return &secondaryDiagnosticError{primary: primary, secondary: secondary}
}
