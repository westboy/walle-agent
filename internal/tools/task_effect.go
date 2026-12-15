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

	"walle-agent/internal/storage"
)

// ToolEffectMode defines where the runtime can establish a trustworthy operation receipt.
type ToolEffectMode uint8

const (
	EffectOpaque   ToolEffectMode = iota // Assume that an extension can change external state.
	EffectNone                           // Read-only, or already covered by its own durable domain transaction.
	EffectReported                       // Trusted builtin reports the actual outcome through its invocation context.
)

// ErrOperationEvidence stops the Run when effect evidence could not be committed.
var ErrOperationEvidence = errors.New("无法保存操作证据，已停止本轮")

// ErrOperationOutcome means a call may have taken effect and needs a receipt before continuing.
var ErrOperationOutcome = errors.New("操作结果待核验，已停止本轮")

// ErrOperationScope means the workspace or current permission boundary no longer admits this attempt.
var ErrOperationScope = errors.New("对话任务的执行范围已失效，请重新核对后继续")

// ErrToolRejected marks a known pre-execution rejection that the model can recover from.
var ErrToolRejected = errors.New("工具调用已拒绝")

type OperationJournal interface {
	BeginOperation(context.Context, storage.TaskOperationInput) (*storage.TaskOperation, error)
	FinishOperation(context.Context, storage.FinishTaskOperationInput) error
}

// EffectEvidence is an operation receipt, without raw arguments, credentials, or tool output.
type EffectEvidence struct {
	Summary    string `json:"summary"`
	Path       string `json:"path,omitempty"`
	SHA256     string `json:"sha256,omitempty"`
	ExitCode   *int   `json:"exitCode,omitempty"`
	HTTPStatus int    `json:"httpStatus,omitempty"`
}

type effectReceipt struct {
	status   storage.TaskOperationStatus
	evidence EffectEvidence
}

type effectReceiptKey struct{}

// ReportToolEffect is called by native code after observing what happened, never by model arguments.
func ReportToolEffect(ctx context.Context, status storage.TaskOperationStatus, evidence EffectEvidence) {
	if result, ok := ctx.Value(effectReceiptKey{}).(*effectReceipt); ok {
		result.status = status
		result.evidence = evidence
	}
}

func invokeJournaledTool(ctx context.Context, rc *RunContext, entry Entry, args string, validate func(context.Context) error) (string, bool, error) {
	progress := progressCallFrom(ctx)
	if rc.OperationJournal == nil || entry.Effect == EffectNone {
		if err := progress.started(); err != nil {
			return "", false, err
		}
		if progress != nil {
			receipt := &effectReceipt{}
			ctx = context.WithValue(ctx, effectReceiptKey{}, receipt)
			defer func() { progress.recordReceipt(receipt.status, "") }()
		}
		out, err := entry.Tool.InvokableRun(ctx, args)
		return out, true, err
	}
	key := taskOperationKey(rc.Workspace, entry, args)
	if binding := recordedValidationScope(rc.Verification, entry, args); binding != "" {
		key = effectKey(key, binding)
	}
	return invokeRecordedEffect(ctx, rc, entry, key, progress, func(callCtx context.Context) (string, error) {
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
			ReportToolEffect(callCtx, storage.TaskOperationFailed, EffectEvidence{Summary: "展示状态保存失败，操作未启动"})
			return "", err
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
	out, executed, err := invokeRecordedEffect(ctx, rc, entry, key, nil, func(callCtx context.Context) (string, error) {
		return "", invoke(callCtx)
	})
	if !executed && err == nil {
		return errors.New(out)
	}
	return err
}

func invokeRecordedEffect(ctx context.Context, rc *RunContext, entry Entry, key string, progress *toolCallProgress, invoke func(context.Context) (string, error)) (string, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	operation, err := rc.OperationJournal.BeginOperation(ctx, storage.TaskOperationInput{
		ConversationID: rc.ConversationID, RunID: rc.RunID, OperationKey: key,
		ToolName: entry.Name, ToolIdentity: entry.Identity, ToolVersion: entry.Version, Scope: rc.Workspace,
		RetryOf: rc.AuthorizedOperationRetries[key],
	})
	if errors.Is(err, storage.ErrTaskOperationDuplicate) {
		progress.block("blocked")
		return "[操作未重复执行] 已存在对应操作的业务记录。请沿用已保存的结果或在任务中核验。", false, nil
	}
	if err != nil || operation == nil {
		return "", false, fmt.Errorf("%w: 操作登记失败", ErrOperationEvidence)
	}
	if progress != nil {
		progress.operationID = operation.ID
	}
	receipt := effectReceipt{status: storage.TaskOperationUnknown, evidence: EffectEvidence{Summary: "尚无可确认的实际操作结果"}}
	var out string
	var callErr error
	if err := ctx.Err(); err != nil {
		receipt = effectReceipt{status: storage.TaskOperationFailed, evidence: EffectEvidence{Summary: "在调用前取消，操作未启动"}}
		callErr = err
	} else {
		out, callErr = invoke(context.WithValue(ctx, effectReceiptKey{}, &receipt))
	}
	acceptedFailure := errors.Is(callErr, ErrToolRejected)
	if acceptedFailure && receipt.status == storage.TaskOperationUnknown {
		receipt.status = storage.TaskOperationFailed
		receipt.evidence = EffectEvidence{Summary: "工具调用在执行前被拒绝，未产生副作用"}
	}
	acceptedFailure = acceptedFailure && receipt.status == storage.TaskOperationFailed
	evidence, err := json.Marshal(receipt.evidence)
	if err != nil {
		return "", true, fmt.Errorf("%w: 操作回执无效", ErrOperationEvidence)
	}
	finishCtx := rc.OperationFinishContext
	if finishCtx == nil {
		finishCtx = context.WithoutCancel(ctx)
	}
	if err := rc.OperationJournal.FinishOperation(finishCtx, storage.FinishTaskOperationInput{
		ConversationID: rc.ConversationID, RunID: rc.RunID, OperationID: operation.ID,
		Status: receipt.status, Evidence: string(evidence), AcceptedFailure: acceptedFailure,
	}); err != nil {
		progress.recordReceipt(storage.TaskOperationUnknown, operation.ID)
		return "", true, fmt.Errorf("%w: 操作结果保存失败", ErrOperationOutcome)
	}
	progress.recordReceipt(receipt.status, operation.ID)
	if receipt.status == storage.TaskOperationUnknown {
		return "", true, ErrOperationOutcome
	}
	return out, true, callErr
}

func taskOperationKey(workspace string, entry Entry, args string) string {
	// Native tools omit options that only affect timeouts or evidence attribution. Equivalent JSON object key order
	// cannot turn a replay into a different operation. Extension input is hashed without being retained.
	if entry.Effect == EffectReported {
		switch entry.Name {
		case "shell_exec":
			var in struct{ Command string }
			if json.Unmarshal([]byte(args), &in) == nil && in.Command != "" {
				return effectKey(workspace, entry.Identity, in.Command)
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
					return effectKey(workspace, entry.Identity, path, "replace", *in.OldText, in.Content)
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
