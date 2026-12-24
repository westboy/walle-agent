package tools

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"walle-agent/internal/gitdiff"
	"walle-agent/internal/storage"
	workspacepkg "walle-agent/internal/workspace"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"
	"go.uber.org/zap"
)

// AdditionalRootResolver 在普通聊天中解析用户显式授权的只读附加根。
type AdditionalRootResolver interface {
	ResolveAbsolutePath(context.Context, string, string) (workspacepkg.ResolvedRoot, string, error)
	OpenRoot(context.Context, string, string) (*os.Root, workspacepkg.ResolvedRoot, error)
}

// RunContext 携带一次 Run 的上下文，供守卫工具做审批判定。
type RunContext struct {
	Writes *gitdiff.WriteHistory
	// Logger 已绑定本次执行身份，完全访问不记录工具细节。
	Logger                     *zap.Logger
	ConversationID             string
	Source                     string
	ProjectID                  string
	RunID                      string
	MessageID                  string
	PermissionMode             PermissionMode
	Approval                   *ApprovalManager
	Workspace                  string
	WorkspaceMode              string
	WorkspaceBound             bool
	AdditionalRoots            AdditionalRootResolver
	ToolCeilings               map[string]ToolCeiling
	ValidateWorkspace          func(context.Context) error
	InvokeTool                 func(context.Context, string, string) (string, error)
	Verification               *RunVerification
	FullAccess                 *FullAccessGrant
	ValidateFullAccessSession  func(context.Context) error
	OperationJournal           OperationJournal
	OperationFinishContext     context.Context
	AuthorizedOperationRetries map[string]string
	RequireFreshApproval       bool
	ApprovalWaiting            *ApprovalWaitState
	Progress                   ProgressObserver
	// MarkFullAccessUnverified records admitted operations whose external effects cannot be fully observed.
	MarkFullAccessUnverified func(context.Context) error
	VerifyTaskCompletion     func(context.Context, string, string, *storage.TaskCompletionInput) error
	ObserveTaskFileRead      func(string, []byte)
	// CheckOperationCircuit 在工具实际执行前核验同键失败历史。返回 blocked=true 时，
	// 守卫必须把 message 作为工具结果交给模型，而不是终止整个 Run。
	CheckOperationCircuit func(context.Context, string) (message string, blocked bool)
}

// RunVerification 只携带本实施 Run 已获确认的验证身份和命令。
type RunVerification struct {
	PlanID        string
	Version       int
	Commands      map[string]string
	FinishContext context.Context
}

type runContextKey struct{}

// WithRunContext 把 RunContext 注入 ctx。
func WithRunContext(ctx context.Context, rc *RunContext) context.Context {
	if rc != nil && rc.Writes == nil {
		rc.Writes = &gitdiff.WriteHistory{}
	}
	return context.WithValue(ctx, runContextKey{}, rc)
}

// RunContextFrom 从 ctx 取 RunContext。
func RunContextFrom(ctx context.Context) (*RunContext, bool) {
	rc, ok := ctx.Value(runContextKey{}).(*RunContext)
	return rc, ok
}

// WorkspaceFrom 返回当前 Run 的有效工作区与是否存在有效根。
// 未绑定会话不会回退到应用目录；无 RunContext 时才兼容显式构造值。
func WorkspaceFrom(ctx context.Context, fallback string) (string, bool) {
	if rc, ok := RunContextFrom(ctx); ok && rc != nil {
		if rc.WorkspaceMode == "unbound" {
			return "", false
		}
		bound := rc.WorkspaceBound || rc.WorkspaceMode == "bound" || rc.WorkspaceMode == "legacy" || (rc.WorkspaceMode == "" && rc.Workspace != "")
		if !bound || rc.Workspace == "" {
			return "", false
		}
		return rc.Workspace, true
	}
	if fallback == "" {
		return "", false
	}
	return fallback, true
}

// PreToolHook 是工具执行前的钩子（T7 Hooks 接入点）。
// 返回 error 非 nil 表示拦截，工具不执行。
type PreToolHook func(ctx context.Context, name string, input json.RawMessage) error

// PostToolHook 在调用后执行，操作证据无法持久化时可中止后续执行。
type PostToolHook func(ctx context.Context, name string, input json.RawMessage, output string, execErr error) error

// GuardedTool 包装 InvokableTool，加入审批与 Hook 链。
type GuardedTool struct {
	Entry
	registry *Registry
	preHook  PreToolHook
	postHook PostToolHook
}

// WrapWhitelist 按白名单过滤并用审批链包装，返回 ADK 可用工具集。
// 白名单支持 "*"（全部）与后缀通配（如 "mcp__*"）。
func (r *Registry) WrapWhitelist(whitelist []string, preHook PreToolHook, postHook PostToolHook) ([]tool.BaseTool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	selected := make(map[string]Entry)
	for _, pattern := range whitelist {
		switch {
		case pattern == "*":
			for n, e := range r.entries {
				if !e.Disabled {
					selected[n] = e
				}
			}
		case strings.HasSuffix(pattern, "*"):
			prefix := strings.TrimSuffix(pattern, "*")
			for n, e := range r.entries {
				if !e.Disabled && strings.HasPrefix(n, prefix) {
					selected[n] = e
				}
			}
		default:
			e, ok := r.entries[pattern]
			if !ok {
				return nil, fmt.Errorf("tool %q not registered", pattern)
			}
			if e.Disabled {
				return nil, fmt.Errorf("tool %q is disabled", pattern)
			}
			selected[pattern] = e
		}
	}

	out := make([]tool.BaseTool, 0, len(selected))
	for _, e := range selected {
		out = append(out, &GuardedTool{Entry: e, registry: r, preHook: preHook, postHook: postHook})
	}
	return out, nil
}

var _ tool.InvokableTool = (*GuardedTool)(nil)

func (g *GuardedTool) Info(ctx context.Context) (*schema.ToolInfo, error) {
	return g.Entry.Tool.Info(ctx)
}

func (g *GuardedTool) validate(ctx context.Context) error {
	rc, _ := RunContextFrom(ctx)
	if rc != nil && rc.FullAccess != nil {
		if rc.ValidateWorkspace == nil {
			return errFullAccessScope
		}
		if err := rc.ValidateWorkspace(ctx); err != nil {
			rc.FullAccess.Revoke()
			return err
		}
	}
	if g.registry != nil {
		if err := g.registry.ValidateEntry(g.Entry); err != nil {
			if rc != nil && rc.FullAccess != nil {
				rc.FullAccess.Revoke()
			}
			return err
		}
	}
	if rc != nil && rc.FullAccess == nil && rc.ValidateWorkspace != nil {
		return rc.ValidateWorkspace(ctx)
	}
	return nil
}

// ExecuteGuarded 执行链：PreToolHook → 审批 → 原工具。
// GuardedTool 与 PTC 桥共用此逻辑（单一事实来源）。
func ExecuteGuarded(ctx context.Context, e Entry, argsJSON string, preHook PreToolHook) (string, error) {
	out, _, resultErr, progressErr := executeGuarded(ctx, e, argsJSON, preHook, nil, nil)
	return out, mergeToolProgressError(resultErr, progressErr)
}

func executeGuarded(ctx context.Context, e Entry, argsJSON string, preHook PreToolHook, validate func(context.Context) error, registry *Registry) (output string, executed bool, resultErr error, progressErr error) {
	out, executed, resultErr := executeGuardedBusiness(ctx, e, argsJSON, preHook, validate, registry, &progressErr)
	return out, executed, resultErr, progressErr
}

func executeGuardedBusiness(ctx context.Context, e Entry, argsJSON string, preHook PreToolHook, validate func(context.Context) error, registry *Registry, progressErr *error) (output string, executed bool, resultErr error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	rc, ok := RunContextFrom(ctx)
	if !ok || rc == nil {
		return "", false, fmt.Errorf("tool %s called without run context", e.Name)
	}
	ctx, progress, err := attachToolCallProgress(ctx, rc, e)
	if err != nil {
		return "", false, err
	}
	defer func() {
		*progressErr = progress.finish(ctx, e.Effect, resultErr)
	}()

	reject := func(err error) (string, bool, error) {
		progress.block("blocked")
		if errors.Is(err, ErrOperationScope) {
			return "", false, err
		}
		return fmt.Sprintf("[工具调用已拒绝] %v", err), false, nil
	}
	if rc.FullAccess != nil && !rc.FullAccess.matches(rc) {
		return reject(errFullAccessScope)
	}
	if validate != nil {
		if err := validate(ctx); err != nil {
			return reject(err)
		}
	}
	if rc.FullAccess != nil && IsRestrictedTaskToolName(e.Name) {
		if rc.ValidateFullAccessSession == nil {
			return reject(errFullAccessScope)
		}
		if err := rc.ValidateFullAccessSession(ctx); err != nil {
			return reject(err)
		}
	} else if rc.FullAccess != nil {
		if preHook != nil {
			return reject(fmt.Errorf("完全访问不允许运行 Hook"))
		}
		callCtx, finish, err := rc.Approval.admitFullAccess(ctx, rc, registry, e)
		if err != nil {
			return reject(err)
		}
		defer finish()
		if _, err := FullAccessInvocation(callCtx, e.Name); err != nil {
			return reject(err)
		}
		if rc.MarkFullAccessUnverified != nil && (e.Name == "shell_exec" || e.Name == "web_fetch") {
			if err := rc.MarkFullAccessUnverified(callCtx); err != nil {
				return reject(fmt.Errorf("无法保存完全访问的操作结果"))
			}
		}
		return invokeJournaledTool(callCtx, rc, e, argsJSON, validate)
	}

	if e.Name == "file_write" || e.Name == "document_render" {
		var in struct{ Path string }
		if json.Unmarshal([]byte(argsJSON), &in) == nil {
			if e.Name == "document_render" && filepath.IsAbs(in.Path) {
				return reject(errors.New("document_render 的 path 必须是工作区内相对路径，不支持绝对路径"))
			}
			if err := ValidateFileWriteTarget(ctx, rc.Workspace, in.Path); err != nil {
				return reject(err)
			}
		}
	}

	if e.ValidateInput != nil {
		if err := e.ValidateInput(ctx, argsJSON); err != nil {
			return reject(err)
		}
	}

	if preHook != nil {
		if err := preHook(ctx, e.Name, json.RawMessage(argsJSON)); err != nil {
			if errors.Is(err, ErrOperationEvidence) || errors.Is(err, ErrOperationOutcome) {
				progress.block(storage.ProgressReasonRunFailed)
			} else {
				progress.block("blocked")
			}
			if errors.Is(err, ErrOperationEvidence) || errors.Is(err, ErrOperationOutcome) {
				return "", false, err
			}
			return fmt.Sprintf("[被 Hook 拦截] %v", err), false, nil
		}
	}
	if validate != nil {
		if err := validate(ctx); err != nil {
			return reject(err)
		}
	}

	if NeedsApproval(rc.PermissionMode, e.Risk) {
		if rc.Approval == nil {
			progress.block("unavailable")
			return "[工具调用已拒绝] 审批服务不可用", false, nil
		}
		source := ApprovalSource{
			ProjectID: rc.ProjectID, ConversationID: rc.ConversationID, RunID: rc.RunID, MessageID: rc.MessageID,
			Workspace: rc.Workspace, WorkspaceMode: rc.WorkspaceMode,
			ToolIdentity: e.Identity, ToolVersion: e.Version, ToolRevision: e.Revision,
		}
		decision, err := rc.Approval.RequestWithSource(ctx, source, e.Name, json.RawMessage(argsJSON), e.Risk)
		if err != nil {
			if errors.Is(err, ErrOperationEvidence) || errors.Is(err, ErrConversationProgress) {
				progress.block(storage.ProgressReasonRunFailed)
				return "", false, err
			}
			return fmt.Sprintf("[审批未完成] %v", err), false, nil
		}
		if !decision.Allow {
			progress.block("denied")
			return "[用户拒绝了此次工具调用]", false, nil
		}
	}
	if validate != nil {
		if err := validate(ctx); err != nil {
			return reject(err)
		}
	}

	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	return invokeJournaledTool(ctx, rc, e, argsJSON, validate)
}

var errToolResultNotice = errors.New("工具结果补充提示")

// ToolResultNotice 追加模型可见提示，不改变已经产生的工具业务结果。
type ToolResultNotice struct{ Message string }

// NewToolResultNotice 构造非致命的工具结果补充提示。
func NewToolResultNotice(message string) error {
	return &ToolResultNotice{Message: message}
}

func (e *ToolResultNotice) Error() string { return e.Message }
func (e *ToolResultNotice) Unwrap() error { return errToolResultNotice }

// IsFatalToolError 暴露守卫的致命错误判定，供 Hook 等上层边界复用。
func IsFatalToolError(err error) bool { return fatalToolError(err) }

// InvokableRun 执行链：ExecuteGuarded（Hook→审批→执行）→ PostToolHook。
func (g *GuardedTool) InvokableRun(ctx context.Context, argumentsInJSON string, _ ...tool.Option) (string, error) {
	rc, _ := RunContextFrom(ctx)
	if rc != nil && rc.FullAccess != nil && g.postHook != nil {
		return "[工具调用已拒绝] 完全访问不允许运行 Hook", nil
	}
	started := time.Now()
	out, executed, err, progressErr := executeGuarded(ctx, g.Entry, argumentsInJSON, g.preHook, g.validate, g.registry)
	businessErr := err
	if rc != nil && rc.Logger != nil && rc.FullAccess == nil {
		defer func() { logToolResult(ctx, rc.Logger, g.Entry, executed, businessErr, started) }()
		if progressErr != nil {
			logToolProgressFailure(rc.Logger, progressErr)
		}
	}
	notice := ""
	if executed && g.postHook != nil && ctx.Err() == nil && !errors.Is(businessErr, ErrToolRejected) && !errors.Is(businessErr, ErrToolNotStarted) && !errors.Is(businessErr, ErrOperationOutcome) && !errors.Is(businessErr, ErrOperationEvidence) && !errors.Is(businessErr, ErrConversationProgress) && g.validate(ctx) == nil {
		if hookErr := g.postHook(ctx, g.Name, json.RawMessage(argumentsInJSON), out, businessErr); hookErr != nil {
			if !errors.Is(hookErr, errToolResultNotice) {
				return "", mergeToolProgressError(hookErr, progressErr)
			}
			notice = hookErr.Error()
		}
	}
	err = mergeToolProgressError(err, progressErr)
	if err != nil && !fatalToolError(err) && (g.Effect != EffectOpaque || errors.Is(err, ErrToolInput) || errors.Is(err, ErrToolNotStarted)) {
		var rejection *OperationRejection
		if errors.As(err, &rejection) && rejection.OperationID != "" {
			out = fmt.Sprintf("[工具调用失败] %s: %v。未启动回执 rejectedOperationId=%s rejectedResultRevision=%d。同工作项改到正确路径后用 correctedOperations 关联成功回执；若明确放弃本次未执行写入，可在 acceptedFailureOperationIds 中列出 %s 并在 evidence 说明理由。同路径纠正时 TaskComplete 需在 supersededOperationIds 中包含 %s", g.Name, err, rejection.OperationID, rejection.ResultRevision, rejection.OperationID, rejection.OperationID)
		} else {
			out = fmt.Sprintf("[工具调用失败] %s: %v", g.Name, err)
		}
		err = nil
	}
	if notice != "" {
		if out != "" {
			out += "\n"
		}
		out += notice
	}
	return out, err
}

func mergeToolProgressError(resultErr, progressErr error) error {
	if progressErr == nil || degradableToolProgressError(progressErr) {
		return resultErr
	}
	return errors.Join(resultErr, progressErr)
}

func degradableToolProgressError(err error) bool {
	return errors.Is(err, ErrProgressDisplay) && !fatalToolError(err)
}

func logToolProgressFailure(logger *zap.Logger, err error) {
	if entry := logger.Check(zap.WarnLevel, "tool.progress_failed"); entry != nil {
		entry.Write(toolErrorDiagnosticFields(err)...)
	}
}

// 外部调用标识和动态工具名均可能包含用户数据。
func logToolResult(ctx context.Context, logger *zap.Logger, tool Entry, executed bool, err error, started time.Time) {
	outcome, level := "completed", zap.DebugLevel
	switch {
	case errors.Is(err, context.Canceled):
		outcome = "cancelled"
	case errors.Is(err, ErrOperationOutcome):
		outcome, level = "unknown", zap.WarnLevel
	case err != nil && fatalToolError(err):
		outcome, level = "failed", zap.WarnLevel
	case errors.Is(err, ErrToolRejected):
		outcome, level = "rejected", zap.DebugLevel
	case err != nil:
		outcome, level = "failed", zap.WarnLevel
	case !executed:
		outcome = "not_executed"
	}
	if entry := logger.Check(level, "tool.finished"); entry != nil {
		fields := []zap.Field{zap.String("effect", toolEffectName(tool.Effect)), zap.String("outcome", outcome), zap.Int64("elapsed_ms", time.Since(started).Milliseconds())}
		if tool.fullAccessBuiltin {
			fields = append(fields, zap.String("tool", tool.Name))
		}
		if id := compose.GetToolCallID(ctx); id != "" {
			sum := sha256.Sum256([]byte(id))
			fields = append(fields, zap.String("call_hash", fmt.Sprintf("%x", sum[:8])))
		}
		if err != nil {
			fields = append(fields, toolErrorDiagnosticFields(err)...)
		}
		entry.Write(fields...)
	}
}

// toolErrorDiagnosticFields 保留经敏感信息清理后的根因文本、错误链和固定诊断字段，供本地日志定位工具失败。
func toolErrorDiagnosticFields(err error) []zap.Field {
	fields := []zap.Field{zap.String("error_type", fmt.Sprintf("%T", err))}
	if text := storage.DiagnosticErrorText(err); text != "" {
		fields = append(fields, zap.String("error", text))
	}
	code, hasDBCode := storage.DatabaseErrorCode(err)
	kind, rootKind := "unknown", "unknown"
	var network net.Error
	switch {
	case errors.Is(err, ErrOperationEvidence):
		kind = "operation_evidence"
	case errors.Is(err, ErrOperationOutcome):
		kind = "operation_outcome"
	case errors.Is(err, ErrConversationProgress):
		kind = "conversation_progress"
	case errors.Is(err, ErrProgressDisplay):
		kind = "conversation_progress_display"
	case errors.Is(err, ErrProgressCallUnavailable):
		kind = "progress_call_unavailable"
	case errors.Is(err, storage.ErrTaskConflict):
		kind = "task_state_conflict"
	case errors.Is(err, context.Canceled):
		kind = "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		kind = "deadline"
	case hasDBCode:
		kind = "database_error"
	case errors.Is(err, os.ErrNotExist):
		kind = "not_found"
	case errors.Is(err, os.ErrPermission):
		kind = "permission"
	case errors.As(err, &network):
		kind = "network"
	}
	switch {
	case errors.Is(err, storage.ErrTaskConflict):
		rootKind = "task_state_conflict"
	case errors.Is(err, storage.ErrProgressConflict):
		rootKind = "progress_conflict"
	case hasDBCode:
		rootKind = "database_error"
	case errors.Is(err, context.Canceled):
		rootKind = "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		rootKind = "deadline"
	case errors.Is(err, os.ErrNotExist):
		rootKind = "not_found"
	case errors.Is(err, os.ErrPermission):
		rootKind = "permission"
	case errors.As(err, &network):
		rootKind = "network"
	case errors.Is(err, ErrOperationOutcome):
		rootKind = "operation_outcome"
	}
	if stage, operationID, ok := OperationEvidenceDetails(err); ok {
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
	if errors.Is(err, ErrProgressDisplay) || errors.Is(err, ErrConversationProgress) {
		fields = append(fields, zap.Bool("progress_degraded", degradableToolProgressError(err)))
	}
	if hasDBCode {
		fields = append(fields, zap.Int("sqlite_code", code), zap.String("sqlite_kind", storage.DatabaseErrorKind(code)))
	}
	return append(fields, zap.Strings("error_chain", storage.DiagnosticErrorChain(err, 6)), zap.String("cause_kind", kind), zap.String("root_cause_kind", rootKind))
}

func fatalToolError(err error) bool {
	if _, ok := compose.IsInterruptRerunError(err); ok {
		return true
	}
	var nonFatalTimeout interface{ NonFatalTimeout() bool }
	if errors.As(err, &nonFatalTimeout) && nonFatalTimeout.NonFatalTimeout() {
		return false
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, ErrOperationOutcome) || errors.Is(err, ErrOperationEvidence) ||
		errors.Is(err, ErrOperationScope) || errors.Is(err, ErrConversationProgress) ||
		errors.Is(err, ErrProgressCallUnavailable) || errors.Is(err, storage.ErrProgressConflict) ||
		errors.Is(err, ErrProgressDisplay) && errors.Is(err, storage.ErrNotFound)
}

func toolEffectName(effect ToolEffectMode) string {
	switch effect {
	case EffectNone:
		return "none"
	case EffectReported:
		return "reported"
	default:
		return "opaque"
	}
}
