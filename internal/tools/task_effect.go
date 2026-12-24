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

// OperationEvidenceError 保留安全的公开阶段、受控操作 ID 和完整底层错误链；公开 Error 不暴露根因文本。
type OperationEvidenceError struct {
	stage       string
	operationID string
	cause       error
}

// NewOperationEvidenceError 构造可诊断的操作证据错误；公开文本只包含固定阶段和受控操作 ID，根因经错误链供本地日志清理后记录。
func NewOperationEvidenceError(stage, operationID string, cause error) error {
	return &OperationEvidenceError{stage: stage, operationID: operationID, cause: cause}
}

func (e *OperationEvidenceError) Error() string {
	if e.operationID != "" {
		return fmt.Sprintf("%v: %s（操作 %s）", ErrOperationEvidence, e.stage, e.operationID)
	}
	return fmt.Sprintf("%v: %s", ErrOperationEvidence, e.stage)
}

func (e *OperationEvidenceError) Unwrap() []error {
	if e.cause == nil {
		return []error{ErrOperationEvidence}
	}
	return []error{ErrOperationEvidence, e.cause}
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

// ErrOperationScope means the workspace or current permission boundary no longer admits this attempt.
var ErrOperationScope = errors.New("对话任务的执行范围已失效，请重新核对后继续")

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
type managedRebaseKey struct{}
type writeConflictKey struct{}

// WriteConflict reports that the operation journal admitted a conflicted target only
// so the tool can prove a no-op or reject before any external effect.
func WriteConflict(ctx context.Context) bool {
	return ctx.Value(writeConflictKey{}) == true
}

// ManagedRebase reports that the operation journal admitted a safe oldText rebase
// after a prior write conflict. The file tool must not reuse the stale WriteHistory baseline.
func ManagedRebase(ctx context.Context) bool {
	return ctx.Value(managedRebaseKey{}) == true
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

func invokeJournaledTool(ctx context.Context, rc *RunContext, entry Entry, args string, validate func(context.Context) error) (string, bool, error) {
	progress := progressCallFrom(ctx)
	if rc.OperationJournal == nil || entry.Effect == EffectNone {
		if err := progress.started(); err != nil {
			return "", false, err
		}
		receipt := &effectReceipt{}
		ctx = context.WithValue(ctx, effectReceiptKey{}, receipt)
		if progress != nil {
			defer func() { progress.recordReceipt(receipt.status, "") }()
		}
		out, err := entry.Tool.InvokableRun(ctx, args)
		if entry.Effect == EffectReported && errors.Is(err, ErrToolRejected) && !receipt.notStarted {
			return "", true, NewOperationEvidenceError(OperationEvidenceMissingReceipt, "", err)
		}
		return out, true, err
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
				ReportToolEffect(callCtx, storage.TaskOperationFailed, EffectEvidence{Summary: "执行范围已变更，操作未启动"})
				return "", fmt.Errorf("%w: %v", ErrOperationScope, err)
			}
		}
		if err := callCtx.Err(); err != nil {
			ReportToolEffect(callCtx, storage.TaskOperationFailed, EffectEvidence{Summary: "操作在启动前已取消"})
			return "", err
		}
		if err := progress.started(); err != nil {
			ReportToolNotStarted(callCtx, EffectEvidence{Summary: "展示状态保存失败，操作未启动"})
			return "", fmt.Errorf("%w: %w", ErrToolNotStarted, err)
		}
		return entry.Tool.InvokableRun(callCtx, args)
	})
}

// ExecuteRecordedHook preserves hook order and records its external boundary before entering the script chain.
func ExecuteRecordedHook(ctx context.Context, event, toolName, input, hookSignature string, invoke func(context.Context) error) error {
	rc, _ := RunContextFrom(ctx)
	if rc == nil || rc.OperationJournal == nil {
		return invoke(ctx)
	}
	entry := Entry{Name: event, Identity: "hook:" + event + ":" + toolName, Effect: EffectReported}
	key := effectKey(rc.Workspace, entry.Identity, hookSignature, input)
	out, executed, err := invokeRecordedEffect(ctx, rc, entry, key, "", 0, "", "", nil, nil, func(callCtx context.Context) (string, error) {
		return "", invoke(callCtx)
	})
	if !executed && err == nil {
		return errors.New(out)
	}
	return err
}

func invokeRecordedEffect(ctx context.Context, rc *RunContext, entry Entry, key, legacyKey string, keyVersion int, retryOf, target string, conflictTargetPaths []string, progress *toolCallProgress, invoke func(context.Context) (string, error)) (string, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	if rc.CheckOperationCircuit != nil {
		message, blocked := rc.CheckOperationCircuit(ctx, key)
		if blocked {
			if progress != nil {
				progress.block("operation_circuit_breaker")
			}
			return message, false, nil
		}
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
	if errors.Is(err, storage.ErrTaskOperationDuplicate) {
		progress.block("blocked")
		return "[操作未重复执行] 已存在对应操作的业务记录。请沿用已保存的结果或在任务中核验。", false, nil
	}
	if errors.Is(err, storage.ErrTaskWriteConflict) {
		progress.block("blocked")
		if entry.Name == "document_render" {
			return "[工具调用已拒绝] 目标文件存在未解决的写冲突，请先读取当前版本并完成原 file_write 冲突恢复或接受失败，再重新生成。", false, nil
		}
		return "[工具调用已拒绝] 目标文件在本轮写入后已变化，本次写入未执行。请先读取当前版本；若可局部修改，使用 oldText 提交新的局部替换，成功回执会自动结算原冲突。全文件覆盖或追加需用户明确授权，或跳过该文件继续其他工作。", false, nil
	}
	if err != nil || operation == nil {
		if err != nil {
			return "", false, NewOperationEvidenceError(OperationEvidenceRegister, "", err)
		}
		return "", false, NewOperationEvidenceError(OperationEvidenceRegister, "", nil)
	}
	if progress != nil {
		progress.operationID = operation.ID
	}
	receipt := effectReceipt{status: storage.TaskOperationUnknown, attemptID: attemptID, retryVersion: operation.RetryVersion, evidence: EffectEvidence{Summary: "尚无可确认的实际操作结果"}}
	var out string
	var callErr error
	if err := ctx.Err(); err != nil {
		receipt = effectReceipt{status: storage.TaskOperationFailed, attemptID: attemptID, evidence: EffectEvidence{Summary: "在调用前取消，操作未启动"}}
		callErr = err
	} else {
		callCtx := context.WithValue(ctx, effectReceiptKey{}, &receipt)
		if operation.AutomaticRebase {
			callCtx = context.WithValue(callCtx, managedRebaseKey{}, true)
		}
		if operation.WriteConflict {
			callCtx = context.WithValue(callCtx, writeConflictKey{}, true)
		}
		out, callErr = invoke(callCtx)
	}
	evidence, err := json.Marshal(receipt.evidence)
	if err != nil {
		return "", true, NewOperationEvidenceError(OperationEvidenceReceipt, operation.ID, err)
	}
	finishCtx := rc.OperationFinishContext
	if finishCtx == nil {
		finishCtx = context.WithoutCancel(ctx)
	}
	targetPath := ""
	if entry.Name == "file_write" || entry.Name == "document_render" {
		candidate := effectTargetPath(receipt.evidence.Path)
		// 完全访问只隐藏宿主绝对路径；主工作区相对路径仍是冲突结算和交付证据所需的安全身份。
		if rc.FullAccess == nil || filepath.IsLocal(filepath.FromSlash(candidate)) {
			targetPath = candidate
		}
	}
	notStarted := receipt.notStarted && (callErr == nil || errors.Is(callErr, ErrToolRejected) || errors.Is(callErr, ErrToolNotStarted) || errors.Is(callErr, ErrOperationEvidence) || errors.Is(callErr, ErrOperationScope))
	var revision int64
	if err := rc.OperationJournal.FinishOperation(finishCtx, storage.FinishTaskOperationInput{
		CommittedRevision: &revision, ConflictVersion: receipt.conflictVersion,
		ConversationID: rc.ConversationID, RunID: rc.RunID, OperationID: operation.ID, AttemptID: receipt.attemptID,
		Status: receipt.status, Evidence: string(evidence), NotStarted: notStarted, TargetPath: targetPath,
	}); err != nil {
		progress.recordReceipt(storage.TaskOperationUnknown, operation.ID)
		return "", true, fmt.Errorf("%w: 操作结果保存失败: %w", ErrOperationOutcome, err)
	}
	progress.recordReceipt(receipt.status, operation.ID)
	progress.recordNotStarted(notStarted)
	if receipt.status == storage.TaskOperationFailed && callErr == nil {
		out = appendOperationFailureCorrectionNotice(out)
	}
	if errors.Is(callErr, ErrToolRejected) {
		if entry.Effect != EffectReported || !notStarted {
			return "", true, NewOperationEvidenceError(OperationEvidenceMissingReceipt, operation.ID, callErr)
		}
		if errors.Is(callErr, gitdiff.ErrWriteConflict) {
			return fmt.Sprintf("[工具调用已拒绝] %s: %v。本次写入未启动，未修改目标。请读取当前版本后用 oldText 重新提交局部修改；成功回执会自动结算原冲突。全文件覆盖或追加需用户明确授权，或跳过该文件并在最终说明中列出。", entry.Name, callErr), true, nil
		}
		return out, true, &OperationRejection{OperationID: operation.ID, ResultRevision: revision, Err: callErr}
	}
	if errors.Is(callErr, ErrToolNotStarted) && !notStarted {
		return "", true, NewOperationEvidenceError(OperationEvidenceMissingReceipt, operation.ID, callErr)
	}
	if receipt.status == storage.TaskOperationUnknown && entry.PostExecutionReview == PostExecutionReviewRequired {
		return "", true, ErrOperationOutcome
	}
	if entry.Name == "file_write" && receipt.status == storage.TaskOperationSucceeded && revision > 0 {
		out += fmt.Sprintf("\n写入回执 replacementOperationId=%s replacementResultRevision=%d", operation.ID, revision)
	}
	if entry.Name == "file_write" && receipt.status == storage.TaskOperationUnknown && callErr != nil &&
		!errors.Is(callErr, ErrOperationOutcome) && !errors.Is(callErr, ErrOperationEvidence) && !errors.Is(callErr, ErrOperationScope) &&
		!errors.Is(callErr, context.Canceled) && !errors.Is(callErr, context.DeadlineExceeded) {
		callErr = fmt.Errorf("%w: %w", ErrOperationOutcome, callErr)
	}
	return out, true, callErr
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
	path := filepath.Clean(filepath.FromSlash(in.Path))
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

func effectTargetPath(path string) string {
	path = filepath.ToSlash(path)
	if runtime.GOOS == "windows" {
		return strings.ToLower(path)
	}
	return path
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
