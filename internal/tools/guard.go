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
	FullAccessModelRef         string
	FullAccessEndpoint         string
	FullAccessModelRevision    string
	FullAccessReasoningEffort  string
	OperationJournal           OperationJournal
	OperationFinishContext     context.Context
	AuthorizedOperationRetries map[string]string
	RequireFreshApproval       bool
	ApprovalWaiting            *ApprovalWaitState
	Progress                   ProgressObserver
	// NotifyRunFileChanged 只通知界面刷新文件变更，不参与准入、审批、任务状态或撤销判定。
	NotifyRunFileChanged func(RunFileChange)
	// MarkFullAccessUnverified records admitted operations whose external effects cannot be fully observed.
	MarkFullAccessUnverified func(context.Context) error
	VerifyTaskCompletion     func(context.Context, string, string, *storage.TaskCompletionInput) error
	ObserveTaskFileRead      func(string, []byte)
	// ObserveTaskFileWrite 记录本 Run 一次真实文件写入完成的路径，用于给写后读取核验提供单调写序号；
	// 只保存在 Run 内存，不落库，不参与工具准入判定。
	ObserveTaskFileWrite func(string)
	// ObserveToolCall 记录已执行工具的安全计数和项目地图输出估算，不保存参数或路径。
	ObserveToolCall func(name, output string, err error)
	// completion 是当前 Run 的完成封口门控，只保存在内存，由 WithRunContext 初始化。
	completion *completionGate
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
	if rc != nil && rc.completion == nil {
		rc.completion = &completionGate{}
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
			if errors.Is(err, ErrFullAccessScopeChanged) {
				rc.FullAccess.Revoke()
			}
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
	out, _, resultErr, releaseEffect, progressErr, _ := executeGuardedWithRelease(ctx, e, argsJSON, preHook, nil, nil)
	if releaseEffect != nil {
		defer releaseEffect()
	}
	return out, mergeToolProgressError(resultErr, progressErr)
}

func executeGuarded(ctx context.Context, e Entry, argsJSON string, preHook PreToolHook, validate func(context.Context) error, registry *Registry) (output string, executed bool, resultErr error, progressErr error) {
	out, executed, resultErr, releaseEffect, progressErr, _ := executeGuardedWithRelease(ctx, e, argsJSON, preHook, validate, registry)
	if releaseEffect != nil {
		defer releaseEffect()
	}
	return out, executed, resultErr, progressErr
}

func executeGuardedWithRelease(ctx context.Context, e Entry, argsJSON string, preHook PreToolHook, validate func(context.Context) error, registry *Registry) (output string, executed bool, resultErr error, releaseEffect func(), progressErr error, toolCtx context.Context) {
	var release func()
	out, executed, resultErr := executeGuardedBusiness(ctx, e, argsJSON, preHook, validate, registry, &progressErr, &release, &toolCtx)
	return out, executed, resultErr, release, progressErr, toolCtx
}

func executeGuardedBusiness(ctx context.Context, e Entry, argsJSON string, preHook PreToolHook, validate func(context.Context) error, registry *Registry, progressErr *error, releaseHolder *func(), toolCtxHolder *context.Context) (output string, executed bool, resultErr error) {
	*toolCtxHolder = ctx
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	rc, ok := RunContextFrom(ctx)
	if !ok || rc == nil {
		return "", false, fmt.Errorf("tool %s called without run context", e.Name)
	}
	ctx, progress, err := attachToolCallProgress(ctx, rc, e)
	if err != nil {
		progress.block(storage.ProgressReasonNotStarted)
		if ctx.Err() != nil {
			return "", false, ctx.Err()
		}
		if errors.Is(err, ErrToolInput) {
			return "[工具调用未执行] 模型生成的工具参数 JSON 无效，本次未执行且未产生副作用。请检查参数引号、转义与括号配对，修正为合法 JSON 后重新发起调用。", false, nil
		}
		// 批次归属无法核实的单次调用不执行，但交模型重发，绝不以 tool_batch_failed/operation_evidence 杀掉整轮。
		return "[工具调用未执行] 工具调用标识未通过批次归属核验，本次未执行且未产生副作用。请重新发起该工具调用。", false, nil
	}
	defer func() {
		*progressErr = progress.finish(ctx, e.Effect, resultErr)
	}()

	reject := func(err error) (string, bool, error) {
		progress.block("blocked")
		if errors.Is(err, ErrWorkspaceIdentity) {
			return "", false, err
		}
		return fmt.Sprintf("[工具调用已拒绝] %v", err), false, nil
	}
	if !json.Valid([]byte(argsJSON)) {
		progress.block(storage.ProgressReasonNotStarted)
		return "[工具调用未执行] 参数 JSON 格式无效，本次工具未执行，也未产生任何副作用。请检查参数引号、转义与括号配对后重新发起合法 JSON 调用。", false, nil
	}
	if !completionReadOnlyTool(e) {
		release, err := rc.admitEffect()
		if err != nil {
			progress.block("blocked")
			return fmt.Sprintf("[工具调用已拒绝] %v", err), false, nil
		}
		*releaseHolder = release
	}
	fullAccess := rc.FullAccess != nil
	if fullAccess {
		if !rc.FullAccess.matches(rc) {
			return reject(errFullAccessScope)
		}
		if rc.Approval == nil || registry == nil {
			progress.block("unavailable")
			return "[工具调用已拒绝] 完全访问准入服务不可用", false, nil
		}
		callCtx, finish, err := rc.Approval.admitFullAccess(ctx, rc, registry, e)
		if err != nil {
			return reject(err)
		}
		ctx = callCtx
		*toolCtxHolder = callCtx
		previousRelease := *releaseHolder
		*releaseHolder = func() {
			if previousRelease != nil {
				previousRelease()
			}
			finish()
		}
		if IsHostAccessToolName(e.Name) {
			if _, err := FullAccessInvocation(ctx, e.Name); err != nil {
				return reject(err)
			}
		}
		if rc.MarkFullAccessUnverified != nil && (e.Name == "shell_exec" || e.Name == "web_fetch") {
			if err := rc.MarkFullAccessUnverified(ctx); err != nil {
				return reject(fmt.Errorf("无法保存完全访问的操作结果"))
			}
		}
	}

	if e.Name == "document_render" || (e.Name == "file_write" && !fullAccess) {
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

	if preHook != nil && !rc.completionBlocksEffects() {
		if err := preHook(ctx, e.Name, json.RawMessage(argsJSON)); err != nil {
			if fatalToolErrorForContext(ctx, err) {
				progress.block(storage.ProgressReasonRunFailed)
				return "", false, err
			}
			progress.block("blocked")
			return fmt.Sprintf("[被 Hook 拦截] %v", err), false, nil
		}
	}
	if validate != nil {
		if err := validate(ctx); err != nil {
			return reject(err)
		}
	}

	approvalRisk := effectiveCallRisk(ctx, rc, e, argsJSON)
	if !fullAccess && NeedsApproval(rc.PermissionMode, approvalRisk) {
		if rc.Approval == nil {
			progress.block("unavailable")
			return "[工具调用已拒绝] 审批服务不可用", false, nil
		}
		source := ApprovalSource{
			ProjectID: rc.ProjectID, ConversationID: rc.ConversationID, RunID: rc.RunID, MessageID: rc.MessageID,
			Workspace: rc.Workspace, WorkspaceMode: rc.WorkspaceMode,
			ToolIdentity: e.Identity, ToolVersion: e.Version, ToolRevision: e.Revision,
		}
		decision, err := rc.Approval.RequestWithSource(ctx, source, e.Name, json.RawMessage(argsJSON), approvalRisk)
		if err != nil {
			if errors.Is(err, ErrOperationEvidence) || fatalToolErrorForContext(ctx, err) {
				progress.block(storage.ProgressReasonRunFailed)
				return "", false, err
			}
			progress.block("blocked")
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

// effectiveCallRisk 返回本次调用的审批风险：仅可信内置工具的调用级分类可以在非 strict 档位降档。
// 未注册分类器、strict 档位、空风险或高于静态风险的结果一律回退静态风险。
func effectiveCallRisk(ctx context.Context, rc *RunContext, e Entry, argsJSON string) RiskLevel {
	if e.Admission == nil || rc == nil || rc.PermissionMode == PermStrict {
		return e.Risk
	}
	admission := e.Admission(ctx, json.RawMessage(argsJSON))
	if admission.Risk == "" || riskRank(admission.Risk) >= riskRank(e.Risk) {
		return e.Risk
	}
	return admission.Risk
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
	started := time.Now()
	out, executed, err, releaseEffect, progressErr, toolCtx := executeGuardedWithRelease(ctx, g.Entry, argumentsInJSON, g.preHook, g.validate, g.registry)
	if releaseEffect != nil {
		defer releaseEffect()
	}
	hookCtx := ctx
	if toolCtx != nil {
		hookCtx = toolCtx
	}
	businessErr := err
	if executed && rc != nil && rc.ObserveToolCall != nil {
		rc.ObserveToolCall(g.Name, out, businessErr)
	}
	if rc != nil && rc.Logger != nil && rc.FullAccess == nil {
		defer func() { logToolResult(ctx, rc.Logger, g.Entry, executed, businessErr, started) }()
		if progressErr != nil {
			logToolProgressFailure(rc.Logger, progressErr)
		}
	}
	notice := ""
	if executed && g.postHook != nil && !rc.completionBlocksEffects() && hookCtx.Err() == nil && !errors.Is(businessErr, ErrToolRejected) && !errors.Is(businessErr, ErrToolNotStarted) && !errors.Is(businessErr, ErrOperationOutcome) && !errors.Is(businessErr, ErrOperationEvidence) && !errors.Is(businessErr, ErrWorkspaceIdentity) && g.validate(hookCtx) == nil {
		if hookErr := g.postHook(hookCtx, g.Name, json.RawMessage(argumentsInJSON), out, businessErr); hookErr != nil {
			switch {
			case errors.Is(hookErr, errToolResultNotice):
				notice = hookErr.Error()
			case fatalToolErrorForContext(hookCtx, hookErr):
				// 真致命错误仍附带已产生的业务 out，绝不静默丢弃已执行结果。
				return out, mergeToolProgressError(hookErr, progressErr)
			default:
				// 非致命 PostToolUse 反馈作为结果附注交模型，保留业务输出且不杀 Run。
				notice = "[Hook 附加反馈] " + hookErr.Error()
			}
		}
	}
	err = mergeToolProgressError(err, progressErr)
	if err != nil && !fatalToolErrorForContext(ctx, err) {
		appendNotice := func(text string) {
			if strings.TrimSpace(out) == "" {
				out = text
			} else {
				out += "\n" + text
			}
		}
		switch {
		case errors.Is(err, ErrToolInput):
			out = fmt.Sprintf("[工具参数无效] %s: %v。本次调用未执行，请修正参数后重试。", g.Name, err)
		case errors.Is(err, storage.ErrTaskConflict):
			out = "[工具状态冲突] 当前任务状态、归属或版本前提已变化，本次调用未能按原前提完成登记。这不等同于操作证据损坏；请先核对任务与现场实际状态，再决定是否继续。"
		case errors.Is(err, context.DeadlineExceeded):
			// 保留工具已收集的部分输出（如 shell stdout/stderr），追加本地超时说明而非整段覆盖。
			appendNotice(fmt.Sprintf("[工具执行超时] %s: 本次操作在本地执行超时（不是模型服务超时），最终效果可能未完全确认。请先核对目标现场实际状态，再决定是否调整参数或重试。", g.Name))
		case errors.Is(err, context.Canceled):
			appendNotice(fmt.Sprintf("[工具执行中断] %s: 本次操作被局部子步骤取消（外层任务未取消），最终效果可能未完全确认。请先核对目标现场状态后再决定是否继续。", g.Name))
		default:
			var rejection *OperationRejection
			if errors.As(err, &rejection) && rejection.OperationID != "" && g.Name == "file_write" {
				// 只对 file_write 说明可选的写前拒绝回执关联；明确不阻塞 TaskComplete，避免模型误当必填项死循环。
				out = fmt.Sprintf("[工具调用未执行] %s: %v。目标文件未改变（回执 rejectedOperationId=%s rejectedResultRevision=%d）。该已知未执行事实不单独阻塞 TaskComplete，也无需用户裁决；请根据原因修正参数后用新参数重试（若愿意整理记录，可在 TaskComplete 的 supersededOperationIds 或 correctedOperations 中可选关联 %s，非必填）。", g.Name, err, rejection.OperationID, rejection.ResultRevision, rejection.OperationID)
			} else if errors.As(err, &rejection) && rejection.OperationID != "" {
				out = fmt.Sprintf("[工具调用已拒绝] %s: %v。本次操作未执行且未产生副作用，无需在 TaskComplete 中填写任何操作结算参数。请根据原因修正参数或执行环境后重试。", g.Name, err)
			} else if errors.Is(err, ErrToolRejected) {
				out = fmt.Sprintf("[工具调用已拒绝] %s: %v。本次调用未执行且未产生副作用，请根据原因修正参数或目标路径后重试。", g.Name, err)
			} else if errors.Is(err, ErrToolNotStarted) {
				out = fmt.Sprintf("[工具调用未执行] %s: %v。本次调用未启动且未产生副作用，请根据原因调整后重试。", g.Name, err)
			} else {
				out = fmt.Sprintf("[工具调用失败] %s: %v", g.Name, err)
			}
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

func mergeToolProgressError(resultErr, _ error) error {
	// 进度/展示错误只降级记录日志，永不通过 Join 混入业务错误链影响分类或停轮（§4.1、§5.8）。
	return resultErr
}

func degradableToolProgressError(err error) bool {
	return errors.Is(err, ErrProgressDisplay) || errors.Is(err, ErrConversationProgress) || errors.Is(err, storage.ErrProgressConflict)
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
	case errors.Is(err, ErrWorkspaceIdentity):
		kind = "workspace_identity"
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
	case storage.DiagnosticErrorAs(err, &network):
		kind = "network"
	}
	switch {
	case errors.Is(err, storage.ErrTaskConflict):
		rootKind = "task_state_conflict"
	case errors.Is(err, ErrWorkspaceIdentity):
		rootKind = "workspace_identity"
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
	case storage.DiagnosticErrorAs(err, &network):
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
	// 守卫致命白名单严格收敛（§5.7）：证据持久化失败、高风险结果未知待核验、真工作区身份/权限失效、执行后回执提交冲突与 ADK 中断重跑。
	// 进度冲突、ErrConversationProgress、ErrProgressCallUnavailable、ErrOperationScope 与裸超时/取消不在此列。
	var receiptConflict interface{ fatalReceiptConflict() }
	return errors.Is(err, ErrOperationOutcome) || errors.Is(err, ErrOperationEvidence) || errors.Is(err, ErrWorkspaceIdentity) ||
		errors.As(err, &receiptConflict)
}

// fatalToolErrorForContext 结合外层 Run 上下文判断取消/超时是否致命：仅外层 Run ctx 自身结束时才上抛为整轮取消/超时。
func fatalToolErrorForContext(ctx context.Context, err error) bool {
	if err == nil {
		return false
	}
	if ctx != nil && ctx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), err)) {
		return true
	}
	return fatalToolError(err)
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
