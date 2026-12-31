package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"walle-agent/internal/gitdiff"
	"walle-agent/internal/storage"

	"github.com/google/uuid"
)

// ToolEffectMode defines where the runtime can establish a trustworthy operation receipt.
type ToolEffectMode uint8

const (
	EffectOpaque   ToolEffectMode = iota // Assume that an extension can change external state.
	EffectNone                           // Read-only, or already covered by its own durable domain transaction.
	EffectReported                       // Trusted builtin reports the actual outcome through its invocation context.
)

// ErrToolRejected 表示尚未产生副作用、模型可以修正输入后重试的工具拒绝。
var ErrToolRejected = errors.New("工具调用已拒绝")

// ErrToolNotStarted 表示工具已准入，但有可信回执证明目标副作用尚未开始。
var ErrToolNotStarted = errors.New("工具调用未启动")

// operationFailureCorrectionNotice 让模型在首次业务失败后立即看到可执行的修正要求。
const operationFailureCorrectionNotice = "工具执行失败：请根据失败原因核对并修正参数后重试；若失败不可修正，请说明原因并请求用户核对，不要原样重复调用。"

func appendOperationFailureCorrectionNotice(output string) string {
	if output == "" {
		return operationFailureCorrectionNotice
	}
	return output + "\n" + operationFailureCorrectionNotice
}

// ErrToolInput 表示工具在产生任何副作用前判定参数无效；即使工具效果为 opaque，也应返回模型修正。
var ErrToolInput = errors.New("工具参数无效")

// OperationRejection 保留可信写前拒绝及其任务操作 ID。
type OperationRejection struct {
	OperationID    string
	ResultRevision int64
	Err            error
}

func (e *OperationRejection) Error() string { return e.Err.Error() }
func (e *OperationRejection) Unwrap() error { return e.Err }

// ErrOperationEvidence stops the Run when effect evidence could not be committed.
var ErrOperationEvidence = errors.New("无法保存操作证据，已停止本轮")

// Operation evidence stages are fixed diagnostics values and never contain tool input or storage error text.
const (
	OperationEvidenceRegister       = "operation_register"
	OperationEvidenceReceipt        = "operation_receipt"
	OperationEvidenceFinish         = "operation_finish"
	OperationEvidenceMissingReceipt = "missing_receipt"
	OperationEvidenceFileSnapshot   = "file_snapshot"
	OperationEvidenceFileReceipt    = "file_receipt"
	OperationEvidenceApprovalEnter  = "approval_enter"
	OperationEvidenceApprovalLeave  = "approval_leave"
)

// OperationEvidenceError 保留安全的公开阶段、受控操作 ID 与独立诊断 cause。
// 业务分类链只认 ErrOperationEvidence（Is），不通过 Unwrap 暴露 cause，避免底层超时/取消被外层误分类；
// 日志根因链经 DiagnosticCause() 由 storage.DiagnosticError* 双通道遍历完整提取（§4.1、§4.3）。
type OperationEvidenceError struct {
	stage       string
	operationID string
	cause       error
}

// NewOperationEvidenceError 构造可诊断的操作证据错误；公开文本只包含固定阶段和受控操作 ID，根因经 DiagnosticCause 供本地日志清理后记录。
func NewOperationEvidenceError(stage, operationID string, cause error) error {
	return &OperationEvidenceError{stage: stage, operationID: operationID, cause: cause}
}

func (e *OperationEvidenceError) Error() string {
	if e.operationID != "" {
		return fmt.Sprintf("%v: %s（操作 %s）", ErrOperationEvidence, e.stage, e.operationID)
	}
	return fmt.Sprintf("%v: %s", ErrOperationEvidence, e.stage)
}

// Is 精确匹配证据持久化哨兵，禁止 errors.Is 穿透到内层超时、取消或数据库哨兵。
func (e *OperationEvidenceError) Is(target error) bool {
	return target == ErrOperationEvidence
}

// DiagnosticCause 返回底层原始错误，仅供诊断日志与 sqlite_code 等安全字段提取使用。
func (e *OperationEvidenceError) DiagnosticCause() error {
	if e == nil {
		return nil
	}
	return e.cause
}

// OperationEvidenceDetails 返回安全的失败阶段与操作标识，供日志关联底层存储异常。
func OperationEvidenceDetails(err error) (stage, operationID string, ok bool) {
	var evidence *OperationEvidenceError
	if !errors.As(err, &evidence) {
		return "", "", false
	}
	return evidence.stage, evidence.operationID, true
}

// ErrOperationOutcome means a call may have taken effect and needs a receipt before continuing.
var ErrOperationOutcome = errors.New("操作结果待核验，已停止本轮")

// ErrOperationScope 历史遗留执行范围哨兵（逐步退役）；新的真工作区身份/权限失效统一使用 ErrWorkspaceIdentity。
var ErrOperationScope = errors.New("对话任务的执行范围已失效，请重新核对后继续")

// ErrWorkspaceIdentity 仅表示主工作区目录身份、有效根或当前权限边界真实失效（工具路径越界/链接拒绝不使用此哨兵）。
var ErrWorkspaceIdentity = errors.New("工作区目录身份或执行权限已变化")

type OperationJournal interface {
	BeginOperation(context.Context, storage.TaskOperationInput) (*storage.TaskOperation, error)
	FinishOperation(context.Context, storage.FinishTaskOperationInput) error
}

// EffectEvidence is an operation receipt, without raw arguments, credentials, or tool output.
type EffectEvidence struct {
	Summary    string `json:"summary"`
	Path       string `json:"path,omitempty"`
	Reason     string `json:"reason,omitempty"`
	SHA256     string `json:"sha256,omitempty"`
	ExitCode   *int   `json:"exitCode,omitempty"`
	HTTPStatus int    `json:"httpStatus,omitempty"`
	NoOp       bool   `json:"noOp,omitempty"`
}

type effectReceipt struct {
	status          storage.TaskOperationStatus
	notStarted      bool
	attemptID       string
	retryVersion    string
	conflictVersion string
	evidence        EffectEvidence
}

type effectReceiptKey struct{}
type writeConflictKey struct{}

type detachedToolScopeContext struct{ context.Context }

// Value 屏蔽父工具的回执记录器、重放标记与展示槽绑定，避免子 Run / Hook 覆写外层业务工具的 receipt 或展示状态。
func (c detachedToolScopeContext) Value(key any) any {
	switch key.(type) {
	case effectReceiptKey, writeConflictKey, progressCallKey, nestedProgressKey, fullAccessCallKey, noApprovalPromptsKey:
		return nil
	}
	return c.Context.Value(key)
}

// DetachToolInvocationScope 派生剥离了当前工具回执与展示槽的上下文，供子代理启动独立子 Run 前调用。
func DetachToolInvocationScope(ctx context.Context) context.Context {
	return detachedToolScopeContext{Context: ctx}
}

// WriteConflict 标记本次全量写入是在目标已有未决冲突的前提下被准入：
// 工具必须证明内容一致（no-op）或在写前拒绝，不能直接覆盖外部改动。
func WriteConflict(ctx context.Context) bool {
	return ctx.Value(writeConflictKey{}) == true
}

// WriteRetryVersion 仅由本轮已登记的冲突重试携带用户核对过的版本。
func WriteRetryVersion(ctx context.Context) string {
	if result, ok := ctx.Value(effectReceiptKey{}).(*effectReceipt); ok {
		return result.retryVersion
	}
	return ""
}

// ReportWriteConflict 保留独立冲突边界，不允许按一般输入错误直接重试。
func ReportWriteConflict(ctx context.Context, path, version string) {
	ReportToolRejected(ctx, "write_conflict", path)
	if result, ok := ctx.Value(effectReceiptKey{}).(*effectReceipt); ok {
		result.conflictVersion = version
	}
}

// ReportToolEffect is called by native code after observing what happened, never by model arguments.
func ReportToolEffect(ctx context.Context, status storage.TaskOperationStatus, evidence EffectEvidence) {
	if result, ok := ctx.Value(effectReceiptKey{}).(*effectReceipt); ok {
		result.status = status
		result.notStarted = false
		result.evidence = evidence
	}
}

// ReportToolRejected 记录可信的写前拒绝及安全工作区路径。
func ReportToolRejected(ctx context.Context, reason, path string) {
	ReportToolNotStarted(ctx, EffectEvidence{Summary: "写入未启动", Reason: reason, Path: path})
}

// ReportToolNotStarted 记录命令或其他工具在启动前的可信拒绝，供任务证据判定未执行。
func ReportToolNotStarted(ctx context.Context, evidence EffectEvidence) {
	if result, ok := ctx.Value(effectReceiptKey{}).(*effectReceipt); ok {
		result.status = storage.TaskOperationFailed
		result.notStarted = true
		result.evidence = evidence
	}
}

func invokeUnrecordedTool(ctx context.Context, entry Entry, args string, progress *toolCallProgress) (string, bool, error) {
	_ = progress.started()
	receipt := &effectReceipt{status: storage.TaskOperationUnknown}
	ctx = context.WithValue(ctx, effectReceiptKey{}, receipt)
	if progress != nil {
		defer func() {
			// EffectNone 工具不主动上报回执时保持 receipt 为空，由 progress.finish 按 resultErr 如实推导 succeeded/failed，
			// 不能用默认占位值 Unknown 覆盖成展示 unknown。
			if receipt.status != storage.TaskOperationUnknown {
				progress.recordReceipt(receipt.status, "")
			}
		}()
	}
	out, err := entry.Tool.InvokableRun(ctx, args)
	if entry.Effect == EffectReported && errors.Is(err, ErrToolRejected) && !receipt.notStarted {
		// 未记账环境下拒绝回执不完整时不杀 Run，直接交模型修正。
		return fmt.Sprintf("[工具调用已拒绝] %s: %v。本次未执行，请修正参数后重试。", entry.Name, err), true, nil
	}
	return out, true, err
}

func invokeJournaledTool(ctx context.Context, rc *RunContext, entry Entry, args string, validate func(context.Context) error) (string, bool, error) {
	progress := progressCallFrom(ctx)
	if rc.OperationJournal == nil || entry.Effect == EffectNone {
		return invokeUnrecordedTool(ctx, entry, args, progress)
	}
	key := taskOperationKey(rc.Workspace, entry, args)
	legacyKey, keyVersion := "", 0
	if entry.Name == "shell_exec" {
		keyVersion = 1
	}
	var target string
	if entry.Name == "file_write" {
		legacyKey = legacyTaskOperationKey(rc.Workspace, entry, args)
		var in struct {
			OldText *string
			Path    string
		}
		if json.Unmarshal([]byte(args), &in) == nil {
			if in.OldText != nil {
				keyVersion = 2
			}
			if abs, err := ResolvePath(rc.Workspace, in.Path); err == nil {
				if rel, err := filepath.Rel(rc.Workspace, abs); err == nil {
					target = effectTargetPath(rel)
				}
			}
		}
	}
	conflictTargetPaths := documentRenderConflictTargetPaths(entry.Name, args)
	if binding := recordedValidationScope(rc.Verification, entry, args); binding != "" {
		key = effectKey(key, binding)
	}
	retryOf := rc.AuthorizedOperationRetries[key]
	if retryOf == "" {
		retryOf = rc.AuthorizedOperationRetries[legacyKey]
	}
	return invokeRecordedEffect(ctx, rc, entry, key, legacyKey, keyVersion, retryOf, target, conflictTargetPaths, progress, func(callCtx context.Context) (string, error) {
		if validate != nil {
			if err := validate(callCtx); err != nil {
				ReportToolNotStarted(callCtx, EffectEvidence{Summary: "执行前检查未通过，工具未启动"})
				if ctxErr := callCtx.Err(); ctxErr != nil {
					return "", ctxErr
				}
				if errors.Is(err, ErrWorkspaceIdentity) {
					return "", fmt.Errorf("%w: %w", ErrWorkspaceIdentity, err)
				}
				// 临时校验/权限/环境检查未通过属于单次未执行结果，交模型调整，不伪装工作区身份失效。
				return "", fmt.Errorf("%w: 执行环境或权限检查暂时未通过，本次工具未执行，请稍后重试或调整目标", ErrToolNotStarted)
			}
		}
		if err := callCtx.Err(); err != nil {
			ReportToolNotStarted(callCtx, EffectEvidence{Summary: "操作在启动前已取消"})
			return "", err
		}
		// 展示进度由工具收尾或终态 ProgressTail 补齐，starting 展示写失败不得阻止工具启动。
		_ = progress.started()
		return entry.Tool.InvokableRun(callCtx, args)
	})
}

// ExecuteRecordedHook preserves hook order and records its external boundary before entering the script chain.
func ExecuteRecordedHook(ctx context.Context, event, toolName, input, hookSignature string, invoke func(context.Context) error) error {
	rc, _ := RunContextFrom(ctx)
	if rc != nil {
		release, err := rc.admitEffect()
		if err != nil {
			return err
		}
		defer release()
	}
	if rc == nil || rc.OperationJournal == nil {
		// 无账本时也使用独立回执槽，绝不复用外层业务工具的 effectReceipt。
		hookReceipt := &effectReceipt{status: storage.TaskOperationUnknown}
		return invoke(context.WithValue(ctx, effectReceiptKey{}, hookReceipt))
	}
	entry := Entry{Name: event, Identity: "hook:" + event + ":" + toolName, Effect: EffectReported}
	key := effectKey(rc.Workspace, entry.Identity, hookSignature, input)
	var hookErr error
	out, executed, err := invokeRecordedEffect(ctx, rc, entry, key, "", 0, "", "", nil, nil, func(callCtx context.Context) (string, error) {
		hookErr = invoke(callCtx)
		return "", hookErr
	})
	if err != nil {
		return err
	}
	// Hook 脚本自身的非零退出/拦截必须交还调用方（preHook 据此拦截单次工具调用），
	// 不能被 invokeRecordedEffect 的普通 unknown 非致命转换吞成 err=nil。
	if hookErr != nil {
		return hookErr
	}
	if !executed {
		return errors.New(out)
	}
	return nil
}

func invokeRecordedEffect(ctx context.Context, rc *RunContext, entry Entry, key, legacyKey string, keyVersion int, retryOf, target string, conflictTargetPaths []string, progress *toolCallProgress, invoke func(context.Context) (string, error)) (string, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	attemptID := uuid.NewString()
	operation, err := rc.OperationJournal.BeginOperation(ctx, storage.TaskOperationInput{
		TargetPath:          target,
		ConflictTargetPaths: conflictTargetPaths,
		ConversationID:      rc.ConversationID, RunID: rc.RunID, OperationKey: key,
		ToolName: entry.Name, ToolIdentity: entry.Identity, ToolVersion: entry.Version, Scope: rc.Workspace,
		RetryOf: retryOf, LegacyOperationKey: legacyKey, AttemptID: attemptID, KeyVersion: keyVersion,
		ReviewRequired: entry.PostExecutionReview == PostExecutionReviewRequired,
	})
	if err == nil && operation == nil {
		return "", false, NewOperationEvidenceError(OperationEvidenceRegister, "", errors.New("操作登记未返回记录"))
	}
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", false, ctxErr
		}
		if errors.Is(err, storage.ErrTaskNotApplicable) {
			// 当前消息不适用操作账本（如无文本纯附件之外不满足建任务条件的来源）：不记账直接执行工具，不算错误。
			_ = progress.started()
			r := &effectReceipt{status: storage.TaskOperationUnknown}
			out, callErr := invoke(context.WithValue(ctx, effectReceiptKey{}, r))
			if r.status != storage.TaskOperationUnknown {
				progress.recordReceipt(r.status, "")
			}
			return out, true, callErr
		}
		progress.block("blocked")
		switch {
		case errors.Is(err, storage.ErrTaskOperationInFlight):
			return "[操作未执行] 相同操作正在执行中，请勿并发重复提交相同调用。请等待其完成或先做其它工作，稍后再核对结果。", false, nil
		case errors.Is(err, storage.ErrTaskOperationDuplicate):
			return "[操作未执行] 本次调用与已有登记或重试授权状态冲突（可能是重复提交，或所携带的重试授权已被消费/失效），本次未执行且未改变任何文件。请勿假定此前操作已成功；请先核对当前任务与文件状态，再决定是否发起新调用。", false, nil
		case errors.Is(err, storage.ErrTaskWriteConflict):
			if entry.Name == "document_render" {
				return "[工具调用已拒绝] 目标文件存在未解决的写冲突，请先读取当前版本并完成原 file_write 冲突恢复或接受失败，再重新生成。", false, nil
			}
			return "[工具调用已拒绝] 目标文件存在未解决的写冲突（可能已有待用户授权消费的重试项，或目标路径版本未核验），本次写入未执行且未修改目标。请查看任务中的写冲突项：若已有用户授权的重试，须按授权的原操作发起以消费授权；否则先读取目标文件核对当前内容，或跳过该目标继续其他不受影响的工作。", false, nil
		case errors.Is(err, storage.ErrTaskRetryInvalid):
			return "[工具调用未执行] 写冲突重试前提已变化（目标文件版本、路径、键或工作区已不同），本次未执行。请重新读取目标文件当前内容，基于最新版本重新提交修改。", false, nil
		case errors.Is(err, storage.ErrTaskNeedsReview):
			return "[工具调用已拒绝] 当前任务存在待核验的高风险未知结果或处于待核验状态，本次工具未执行。请核对任务中的待核验项，或继续其它不受影响的工作。", false, nil
		case errors.Is(err, storage.ErrTaskInvalidInput):
			return "[工具调用未执行] 操作参数校验未通过（如指定的工作项不存在、标识过长或格式无效），本次未执行。请检查参数后重试。", false, nil
		case errors.Is(err, storage.ErrTaskPolicyRequired):
			return "[工具调用已拒绝] 当前任务缺少必要的状态策略，本次工具未执行。请检查应用配置后重试。", false, nil
		case errors.Is(err, storage.ErrTaskConflict), errors.Is(err, storage.ErrNotFound):
			return "[工具调用已拒绝] 任务状态或执行归属已变化，本次工具未执行。请读取当前任务状态并调整后续动作，不要原样重复。", false, nil
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			// 外层 ctx 未取消时的本地存储等待超时/取消：不伪装 operation_evidence，交守卫按非致命本地失败处理。
			return "", false, err
		default:
			return "", false, NewOperationEvidenceError(OperationEvidenceRegister, "", err)
		}
	}
	if progress != nil {
		progress.operationID = operation.ID
	}
	receipt := effectReceipt{status: storage.TaskOperationUnknown, attemptID: attemptID, retryVersion: operation.RetryVersion, evidence: EffectEvidence{Summary: "尚无可确认的实际操作结果"}}
	var out string
	var callErr error
	if err := ctx.Err(); err != nil {
		receipt = effectReceipt{status: storage.TaskOperationFailed, notStarted: true, attemptID: attemptID, evidence: EffectEvidence{Summary: "在调用前取消，操作未启动"}}
		callErr = err
	} else {
		callCtx := context.WithValue(ctx, effectReceiptKey{}, &receipt)
		if operation.WriteConflict {
			callCtx = context.WithValue(callCtx, writeConflictKey{}, true)
		}
		out, callErr = invoke(callCtx)
	}
	rawEvidence := receipt.evidence
	if rc.FullAccess != nil {
		// 完全访问下 evidence JSON 与 target_path 列同样不得持久化宿主绝对路径；仅保留工作区内安全相对路径。
		if normalized := effectTargetPath(rawEvidence.Path); filepath.IsLocal(filepath.FromSlash(normalized)) {
			rawEvidence.Path = normalized
		} else {
			rawEvidence.Path = ""
		}
	}
	safeEvidence := boundedEffectEvidence(rawEvidence)
	evidence, err := json.Marshal(safeEvidence)
	if err != nil {
		return "", true, NewOperationEvidenceError(OperationEvidenceFinish, operation.ID, err)
	}
	baseFinishCtx := rc.OperationFinishContext
	if baseFinishCtx == nil {
		baseFinishCtx = ctx
	}
	// 工具调用结束后的回执提交独立于已可能取消的工具 ctx，但保留有界超时，避免卡死停机流程。
	finishCtx, cancelFinish := context.WithTimeout(context.WithoutCancel(baseFinishCtx), 15*time.Second)
	defer cancelFinish()
	targetPath := ""
	if entry.Name == "file_write" || entry.Name == "document_render" {
		candidate := effectTargetPath(rawEvidence.Path)
		// 完全访问只隐藏宿主绝对路径；主工作区相对路径仍是冲突结算和交付证据所需的安全身份。
		if rc.FullAccess == nil || filepath.IsLocal(filepath.FromSlash(candidate)) {
			targetPath = candidate
		}
	}
	conflictVersion := receipt.conflictVersion
	if utf8.RuneCountInString(targetPath) > 590 {
		targetPath = ""
	}
	if targetPath == "" {
		// FinishOperation 仅在 target_path 非空时接受 conflict_version。
		conflictVersion = ""
	}
	// notStarted 允许两种一致信号：显式 ReportToolNotStarted 后正常返回未执行说明文本（callErr==nil，如 document_render 预检失败），
	// 或返回未执行类哨兵错误；若显式上报后又返回普通业务错误（信号冲突），不标记 not_started，避免把结果未知的调用伪装成写前拒绝。
	notStarted := receipt.notStarted && receipt.status != storage.TaskOperationSucceeded &&
		(callErr == nil || errors.Is(callErr, ErrToolNotStarted) || errors.Is(callErr, ErrToolRejected) || errors.Is(callErr, ErrToolInput))
	var revision int64
	if err := rc.OperationJournal.FinishOperation(finishCtx, storage.FinishTaskOperationInput{
		CommittedRevision: &revision, ConflictVersion: conflictVersion,
		ConversationID: rc.ConversationID, RunID: rc.RunID, OperationID: operation.ID, AttemptID: receipt.attemptID,
		Status: receipt.status, Evidence: string(evidence), NotStarted: notStarted, TargetPath: targetPath,
	}); err != nil {
		// 展示侧按已知回执如实收尾（工具已执行则展示已知状态，未执行则展示未执行）。
		progress.recordReceipt(receipt.status, operation.ID)
		progress.recordNotStarted(notStarted)
		if errors.Is(err, storage.ErrTaskConflict) || errors.Is(err, storage.ErrNotFound) || errors.Is(err, storage.ErrTaskPolicyRequired) {
			// 任务归属/状态冲突归 task_state_conflict（不冒充 operation_unknown 或 operation_evidence），保留底层 cause 供诊断。
			return out, true, &operationConflictError{cause: err}
		}
		if errors.Is(err, storage.ErrTaskInvalidInput) {
			// 回执行未更新（终态将按 unknown 审计收尾），但工具已执行：把业务输出与未完全确认提示交模型，不杀 Run。
			return withUnconfirmedReceiptNotice(out, fmt.Errorf("%w", err)), true, nil
		}
		return "", true, NewOperationEvidenceError(OperationEvidenceFinish, operation.ID, err)
	}
	progress.recordReceipt(receipt.status, operation.ID)
	progress.recordNotStarted(notStarted)
	// 外层 Run 上下文已取消/超时时优先上抛原始 ctx.Err()，保证用户停止立即生效，不被吞成非致命工具结果文本。
	if ctxErr := ctx.Err(); ctxErr != nil {
		return out, true, ctxErr
	}
	if receipt.status == storage.TaskOperationFailed && callErr == nil && !notStarted {
		// 已自带「未执行+修正指引」文本的前置失败（notStarted）不重复追加通用修正后缀；业务执行失败（fail_probe 等）正常追加。
		out = appendOperationFailureCorrectionNotice(out)
	}
	if errors.Is(callErr, ErrToolRejected) && entry.Effect == EffectReported {
		if !notStarted {
			// 未提供可信未执行回执的拒绝：回执在库中保持原样（不伪造 not_started），作为非致命核对提示交模型（§5.7）。
			return incompletePreStartReceiptNotice(out, "拒绝"), true, nil
		}
		if errors.Is(callErr, gitdiff.ErrWriteConflict) {
			return fmt.Sprintf("[工具调用已拒绝] %s: %v。本次写入未启动，未修改目标。请读取当前版本后用 oldText 提交局部修改（将基于当前文本唯一匹配执行并保留外部改动，成功后自动结算同路径冲突）。不要用旧内容全量覆盖或追加；确需全量覆盖须用户明确授权，或跳过该文件并在最终说明中列出。", entry.Name, callErr), true, nil
		}
		return out, true, &OperationRejection{OperationID: operation.ID, ResultRevision: revision, Err: callErr}
	}
	if errors.Is(callErr, ErrToolNotStarted) && !notStarted && entry.Effect == EffectReported {
		return incompletePreStartReceiptNotice(out, "未启动"), true, nil
	}
	if receipt.status == storage.TaskOperationUnknown && entry.PostExecutionReview == PostExecutionReviewRequired {
		return "", true, ErrOperationOutcome
	}
	if entry.Name == "file_write" && receipt.status == storage.TaskOperationSucceeded && revision > 0 {
		out += fmt.Sprintf("\n写入回执 replacementOperationId=%s replacementResultRevision=%d", operation.ID, revision)
	}
	// 普通工具（含 file_write）非高风险 unknown 仅为审计事实：不包 ErrOperationOutcome 停轮，连同「先核对现场」提示交模型。
	if receipt.status == storage.TaskOperationUnknown && callErr != nil && !isReceiptBoundaryError(callErr) &&
		!errors.Is(callErr, ErrToolInput) && !errors.Is(callErr, ErrToolRejected) && !errors.Is(callErr, ErrToolNotStarted) {
		return withUnconfirmedReceiptNotice(out, callErr), true, nil
	}
	return out, true, callErr
}

// operationConflictError 归一为 task_state_conflict 分类链（不暴露内层 ErrNotFound 给 errors.Is），同时经 DiagnosticCause 保留根因。
type operationConflictError struct{ cause error }

func (e *operationConflictError) Error() string {
	return fmt.Sprintf("%v: %v", storage.ErrTaskConflict, e.cause)
}

func (e *operationConflictError) Is(target error) bool { return target == storage.ErrTaskConflict }

func (e *operationConflictError) DiagnosticCause() error { return e.cause }

// fatalReceiptConflict 只标记副作用已发生后的回执提交冲突；执行前领域拒绝不使用该类型。
func (e *operationConflictError) fatalReceiptConflict() {}

func isReceiptBoundaryError(err error) bool {
	return errors.Is(err, ErrOperationEvidence) || errors.Is(err, ErrOperationOutcome) || errors.Is(err, ErrWorkspaceIdentity)
}

// incompletePreStartReceiptNotice 处理工具声称拒绝/未启动却缺少可信未执行回执的情况：不冒充 operation_evidence 停轮，也不伪造已执行。
func incompletePreStartReceiptNotice(out, kind string) string {
	notice := fmt.Sprintf("[工具回执待核对] 本次调用报告了%s结果，但未提供可信的未执行回执，系统未将其标记为已确认的未启动（按审计事实记录，不阻塞任务完成）。请先核对目标现场实际状态，再决定是否重试；切勿盲目假定已执行或未执行。", kind)
	if strings.TrimSpace(out) == "" {
		return notice
	}
	return out + "\n" + notice
}

func withUnconfirmedReceiptNotice(out string, cause error) string {
	notice := fmt.Sprintf("[执行结果未完全确认] %s：本次操作已执行但未能完全确认最终效果（审计已记录，不阻塞任务核验）。请先读取目标文件或核对现场实际状态，再决定是否重试；切勿在未核对前盲目原样重放。", cause)
	if strings.TrimSpace(out) == "" {
		return notice
	}
	return out + "\n" + notice
}

func boundedEffectEvidence(in EffectEvidence) EffectEvidence {
	out := in
	out.Summary = truncateUTF8Runes(out.Summary, 600)
	out.Reason = truncateUTF8Runes(out.Reason, 120)
	out.Path = truncateUTF8Runes(out.Path, 900)
	out.SHA256 = truncateUTF8Runes(out.SHA256, 128)
	return out
}

func truncateUTF8Runes(value string, maxRunes int) string {
	value = strings.ToValidUTF8(value, "")
	if utf8.RuneCountInString(value) <= maxRunes {
		return value
	}
	runes := []rune(value)
	return string(runes[:maxRunes])
}

func taskOperationKey(workspace string, entry Entry, args string) string {
	return fileOperationKey(workspace, entry, args, false)
}

func legacyTaskOperationKey(workspace string, entry Entry, args string) string {
	return fileOperationKey(workspace, entry, args, true)
}

func fileOperationKey(workspace string, entry Entry, args string, legacy bool) string {
	// Native tools omit options that only affect timeouts or evidence attribution. Equivalent JSON object key order
	// cannot turn a replay into a different operation. Extension input is hashed without being retained.
	if entry.Effect == EffectReported {
		switch entry.Name {
		case "shell_exec":
			var in struct{ Command, CWD string }
			if json.Unmarshal([]byte(args), &in) == nil && in.Command != "" {
				cwd := strings.TrimSpace(in.CWD)
				if cwd == "" {
					cwd = "."
				}
				cwd = filepath.ToSlash(filepath.Clean(cwd))
				if runtime.GOOS == "windows" {
					cwd = strings.ToLower(cwd)
				}
				return effectKey(workspace, entry.Identity, entry.Version, cwd, in.Command)
			}
		case "file_write":
			var in struct {
				Path, Content string
				Append        bool
				OldText       *string
			}
			if json.Unmarshal([]byte(args), &in) == nil && in.Path != "" {
				path := in.Path
				if !filepath.IsAbs(path) {
					path = filepath.Join(workspace, path)
				}
				path = filepath.Clean(path)
				if runtime.GOOS == "windows" {
					path = strings.ToLower(path)
				}
				if in.OldText != nil {
					oldText, content := *in.OldText, in.Content
					if legacy {
						return effectKey(workspace, entry.Identity, path, "replace", oldText, content)
					}
					return effectKey(workspace, entry.Identity, path, "replace", normalizeEffectLineEndings(oldText), normalizeEffectLineEndings(content), fmt.Sprint(in.Append))
				}
				return effectKey(workspace, entry.Identity, path, in.Content, fmt.Sprint(in.Append))
			}
		}
	}
	var input any
	decoder := json.NewDecoder(strings.NewReader(args))
	decoder.UseNumber()
	if json.Valid([]byte(args)) && decoder.Decode(&input) == nil {
		if canonical, err := json.Marshal(input); err == nil {
			args = string(canonical)
		}
	}
	return effectKey(workspace, entry.Identity, args)
}

// documentRenderConflictTargetPaths 只从原始参数计算写冲突候选；PDF 降级也必须覆盖实际 .docx 目标。
func documentRenderConflictTargetPaths(toolName, args string) []string {
	if toolName != "document_render" {
		return nil
	}
	var in struct {
		Path, Format, FallbackFormat string
	}
	if json.Unmarshal([]byte(args), &in) != nil || in.Path == "" {
		return nil
	}
	path := filepath.Clean(filepath.FromSlash(strings.ReplaceAll(in.Path, "\\", "/")))
	if !filepath.IsLocal(path) || filepath.IsAbs(path) || path == "." {
		return nil
	}
	paths := []string{effectTargetPath(path)}
	if strings.EqualFold(in.Format, "pdf") && strings.EqualFold(in.FallbackFormat, "docx") && strings.EqualFold(filepath.Ext(path), ".pdf") {
		fallback := effectTargetPath(strings.TrimSuffix(path, filepath.Ext(path)) + ".docx")
		if fallback != paths[0] {
			paths = append(paths, fallback)
		}
	}
	return paths
}

func normalizeEffectLineEndings(text string) string {
	return strings.ReplaceAll(text, "\r\n", "\n")
}

func effectTargetPath(value string) string {
	normalized := strings.ReplaceAll(value, "\\", "/")
	if normalized != "" {
		normalized = filepath.ToSlash(filepath.Clean(filepath.FromSlash(normalized)))
	}
	if runtime.GOOS == "windows" {
		return strings.ToLower(normalized)
	}
	return normalized
}

func recordedValidationScope(verification *RunVerification, entry Entry, args string) string {
	if verification == nil || entry.Effect != EffectReported || entry.Name != "shell_exec" {
		return ""
	}
	var in struct {
		Command          string `json:"command"`
		ValidationItemID string `json:"validationItemId"`
	}
	if json.Unmarshal([]byte(args), &in) != nil || in.Command == "" {
		return ""
	}
	itemID := strings.TrimSpace(in.ValidationItemID)
	if itemID != "" {
		if verification.Commands[itemID] != in.Command {
			return ""
		}
	} else {
		for id, command := range verification.Commands {
			if command != in.Command {
				continue
			}
			if itemID != "" {
				return ""
			}
			itemID = id
		}
	}
	if itemID == "" {
		return ""
	}
	return effectKey(verification.PlanID, strconv.Itoa(verification.Version), itemID)
}

func effectKey(parts ...string) string {
	encoded, _ := json.Marshal(parts)
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}
