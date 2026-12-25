package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	ProgressVersionLegacy  = 0
	ProgressVersionOrdered = 1

	ProgressPartText      = "text"
	ProgressPartToolBatch = "tool_batch"

	ProgressCallQueued          = "queued"
	ProgressCallWaitingApproval = "waiting_approval"
	ProgressCallRunning         = "running"
	ProgressCallSucceeded       = "succeeded"
	ProgressCallFailed          = "failed"
	ProgressCallNotExecuted     = "not_executed"
	ProgressCallStopped         = "stopped"
	ProgressCallUnknown         = "unknown"

	ProgressReasonDenied               = "denied"
	ProgressReasonBlocked              = "blocked"
	ProgressReasonInvalidRequest       = "invalid_request"
	ProgressReasonCancelledBeforeStart = "cancelled_before_start"
	ProgressReasonInterrupted          = "interrupted"
	ProgressReasonFailed               = "failed"
	ProgressReasonUnknown              = "unknown"
	ProgressReasonUnavailable          = "unavailable"
	ProgressReasonRunFailed            = "run_failed"
	ProgressReasonRunEnded             = "run_ended"
	ProgressReasonNotStarted           = "not_started"
	ProgressReasonRejected             = "rejected"
)

// ErrProgressConflict means an update disagreed with the stored position or call state.
var ErrProgressConflict = errors.New("对话进度版本或状态冲突")

// ProgressConflictKind is a diagnostic-only classification. It is never persisted or exposed as a recovery code.
type ProgressConflictKind string

const (
	ProgressConflictInvalidInput      ProgressConflictKind = "invalid_input"
	ProgressConflictOwnerMismatch     ProgressConflictKind = "owner_mismatch"
	ProgressConflictIdentityMismatch  ProgressConflictKind = "identity_mismatch"
	ProgressConflictOffsetGap         ProgressConflictKind = "offset_gap"
	ProgressConflictLengthMismatch    ProgressConflictKind = "length_mismatch"
	ProgressConflictContentMismatch   ProgressConflictKind = "content_mismatch"
	ProgressConflictSealedUpdate      ProgressConflictKind = "sealed_update"
	ProgressConflictInvalidTransition ProgressConflictKind = "invalid_transition"
	ProgressConflictFinalizedUpdate   ProgressConflictKind = "finalized_update"
	ProgressConflictRevisionMismatch  ProgressConflictKind = "revision_mismatch"
	ProgressConflictReceiptMismatch   ProgressConflictKind = "receipt_mismatch"
)

// ProgressConflictError preserves a safe structural diagnosis and the original cause for local logs.
// IDs are populated only after the existing progress-token validation.
type ProgressConflictError struct {
	Kind             ProgressConflictKind
	Stage            string
	PartID           string
	BatchID          string
	CallID           string
	ExpectedRevision int64
	ActualRevision   int64
	ExpectedLength   int64
	ActualLength     int64
	Cause            error
}

func (e *ProgressConflictError) Error() string {
	if e == nil {
		return ErrProgressConflict.Error()
	}
	return ErrProgressConflict.Error()
}

// Is 只匹配进度冲突分类哨兵，避免底层 Cause（如 ErrNotFound 或超时）被上层 errors.Is 误分类为其它业务错误。
func (e *ProgressConflictError) Is(target error) bool {
	return target == ErrProgressConflict
}

// DiagnosticCause 暴露底层原因供日志诊断链遍历，不进入业务分类链。
func (e *ProgressConflictError) DiagnosticCause() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// ProgressConflictInfo returns the safe diagnostic fields of a typed progress conflict.
func ProgressConflictInfo(err error) (ProgressConflictError, bool) {
	var conflict *ProgressConflictError
	if !DiagnosticErrorAs(err, &conflict) || conflict == nil {
		return ProgressConflictError{}, false
	}
	return *conflict, true
}

func safeProgressID(value string) string {
	if isProgressToken(value, 160) {
		return value
	}
	return ""
}

// ProgressOwner identifies the original assistant message. It is required on all writes.
type ProgressOwner struct{ ConversationID, RunID, MessageID string }

// MessageProgress is the persisted presentation snapshot of exactly one assistant message.
type MessageProgress struct {
	ConversationID, RunID, MessageID string
	Version                          int
	Revision                         int64
	Finalized                        bool
	Parts                            []ProgressPart
}

// ProgressPart is a logical user-visible text/thinking segment or the position of one tool batch.
type ProgressPart struct {
	ID, Kind, Text, Thinking           string
	Ordinal, Revision, CommittedLength int64
	Sealed, BreakBefore, IsThinking    bool
	Calls                              []ProgressCall
}

// ProgressCall contains only safe presentation data and authoritative execution state.
type ProgressCall struct {
	ID, BatchID, UpstreamID, Name, State, Reason, OperationID string
	Ordinal                                                   int
	Revision                                                  int64
	Started                                                   bool
	DurationMS                                                *int64
}

// ProgressTextInput describes an append at the committed UTF-8 byte position.
type ProgressTextInput struct {
	PartID, Text string
	Offset       int64
	Seal         bool
}

// ProgressThinkingInput describes an append at the committed UTF-8 byte position of a thinking step.
type ProgressThinkingInput struct {
	PartID, Text string
	Offset       int64
	Seal         bool
}

// RegisterProgressBatchInput seals the previous text and reserves ordered calls atomically.
type RegisterProgressBatchInput struct {
	BatchID     string
	BreakBefore bool
	TextTail    *ProgressTextInput
	Calls       []ProgressCallInput
}

// ProgressCallInput reserves a provider-declared slot with no raw request fields.
type ProgressCallInput struct{ ID, UpstreamID, Name, State, Reason string }

// ProgressCallUpdate is scoped to one reserved slot and contains no argument or output payload.
type ProgressCallUpdate struct {
	BatchID, CallID, State, Reason, OperationID string
	DurationMS                                  *int64
}

// ProgressCommit describes a committed absolute position for snapshot invalidation.
type ProgressCommit struct {
	Revision, Ordinal, CommittedLength int64
	PartID                             string
	Replayed                           bool
}

func insertProgressManifest(ctx context.Context, tx *sql.Tx, owner ProgressOwner, version int) error {
	if version == ProgressVersionLegacy {
		return nil
	}
	if version != ProgressVersionOrdered {
		return fmt.Errorf("unsupported message progress version %d", version)
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO message_progress (message_id,conversation_id,run_id,version) VALUES (?,?,?,?)`,
		owner.MessageID, owner.ConversationID, owner.RunID, version)
	return err
}

func getProgressManifest(ctx context.Context, q taskQueryer, owner ProgressOwner) (*MessageProgress, error) {
	if owner.ConversationID == "" || owner.RunID == "" || owner.MessageID == "" {
		return nil, ErrNotFound
	}
	progress := &MessageProgress{ConversationID: owner.ConversationID, RunID: owner.RunID, MessageID: owner.MessageID, Parts: []ProgressPart{}}
	err := q.QueryRowContext(ctx, `SELECT COALESCE(p.version,0),COALESCE(p.revision,0),COALESCE(p.finalized,0)
		FROM messages m LEFT JOIN message_progress p ON p.message_id = m.id AND p.conversation_id = m.conversation_id AND p.run_id = m.run_id
		WHERE m.id = ? AND m.conversation_id = ? AND m.run_id = ? AND m.role = 'assistant'`,
		owner.MessageID, owner.ConversationID, owner.RunID).Scan(&progress.Version, &progress.Revision, &progress.Finalized)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return progress, err
}

func getWritableProgress(ctx context.Context, tx *sql.Tx, owner ProgressOwner) (*MessageProgress, error) {
	progress, err := getProgressManifest(ctx, tx, owner)
	if err != nil {
		return nil, err
	}
	if err := ensureProgressWritable(ctx, tx, owner, progress); err != nil {
		return nil, err
	}
	return progress, nil
}

func ensureProgressWritable(ctx context.Context, tx *sql.Tx, owner ProgressOwner, progress *MessageProgress) error {
	if progress.Version != ProgressVersionOrdered {
		return &ProgressConflictError{Kind: ProgressConflictInvalidInput, Stage: "progress.admission"}
	}
	if progress.Finalized {
		return &ProgressConflictError{Kind: ProgressConflictFinalizedUpdate, Stage: "progress.admission"}
	}
	var admitted bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM runs r JOIN messages m ON m.id = ?
		WHERE r.id = ? AND r.conversation_id = ? AND r.status = 'running' AND m.status = 'streaming'
		AND r.assistant_message_id = m.id AND m.run_id = r.id AND m.conversation_id = r.conversation_id)`,
		owner.MessageID, owner.RunID, owner.ConversationID).Scan(&admitted); err != nil {
		return err
	}
	if !admitted {
		return &ProgressConflictError{Kind: ProgressConflictOwnerMismatch, Stage: "progress.admission"}
	}
	return nil
}

func commitProgressRevision(ctx context.Context, tx *sql.Tx, messageID string, current int64, final bool) error {
	result, err := tx.ExecContext(ctx, `UPDATE message_progress SET revision = revision + 1, finalized = ?
		WHERE message_id = ? AND revision = ? AND finalized = 0`, final, messageID, current)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return &ProgressConflictError{Kind: ProgressConflictRevisionMismatch, Stage: "progress.revision"}
	}
	return nil
}

// Progress IDs may be generated by the engine or upstream provider and are bounded opaque tokens.
func isProgressToken(value string, maxLength int) bool {
	if value == "" || len(value) > maxLength {
		return false
	}
	return strings.IndexFunc(value, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' || r == ':')
	}) == -1
}

func safeProgressTraceID(value string) bool {
	if !isProgressToken(value, 256) {
		return false
	}
	value = strings.ToLower(value)
	return !strings.HasPrefix(value, "sk-") && !strings.HasPrefix(value, "ghp_") && !strings.HasPrefix(value, "github_pat_") &&
		!strings.HasPrefix(value, "xox") && !strings.HasPrefix(value, "eyj")
}

func validProgressReason(value string) bool {
	switch value {
	case "", ProgressReasonDenied, ProgressReasonBlocked, ProgressReasonInvalidRequest, ProgressReasonCancelledBeforeStart,
		ProgressReasonInterrupted, ProgressReasonFailed, ProgressReasonUnknown, ProgressReasonUnavailable,
		ProgressReasonRunFailed, ProgressReasonRunEnded, ProgressReasonNotStarted, ProgressReasonRejected:
		return true
	default:
		return false
	}
}

func validProgressText(input ProgressTextInput) bool {
	return isProgressToken(input.PartID, 160) && input.Offset >= 0 && utf8.ValidString(input.Text) && (input.Text != "" || input.Seal)
}
