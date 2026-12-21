package storage

import (
	"context"
	"database/sql"
	"errors"
)

const progressCallColumns = `c.id,c.batch_id,c.ordinal,c.upstream_id,c.tool_name,c.state,c.reason,c.started,c.revision,
	COALESCE(c.operation_id,''),c.duration_ms`

func scanProgressCall(row interface{ Scan(...any) error }) (*ProgressCall, error) {
	var call ProgressCall
	var duration sql.NullInt64
	err := row.Scan(&call.ID, &call.BatchID, &call.Ordinal, &call.UpstreamID, &call.Name, &call.State,
		&call.Reason, &call.Started, &call.Revision, &call.OperationID, &duration)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if duration.Valid {
		call.DurationMS = &duration.Int64
	}
	return &call, err
}

// UpdateProgressCall records an observed guard, approval or tool-result transition for one slot.
func (r *MessageRepo) UpdateProgressCall(ctx context.Context, owner ProgressOwner, input ProgressCallUpdate) (*ProgressCommit, error) {
	if !isProgressToken(input.BatchID, 160) || !isProgressToken(input.CallID, 160) ||
		!validProgressReason(input.Reason) || input.DurationMS != nil && *input.DurationMS < 0 {
		return nil, &ProgressConflictError{Kind: ProgressConflictInvalidInput, Stage: "call.validate", BatchID: safeProgressID(input.BatchID), CallID: safeProgressID(input.CallID)}
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	progress, err := getProgressManifest(ctx, tx, owner)
	if err != nil {
		return nil, err
	}
	if progress.Version != ProgressVersionOrdered {
		return nil, &ProgressConflictError{Kind: ProgressConflictInvalidInput, Stage: "call.admission", BatchID: safeProgressID(input.BatchID), CallID: safeProgressID(input.CallID)}
	}
	position, err := readProgressPosition(ctx, tx, owner.MessageID, input.BatchID)
	if err != nil {
		return nil, err
	}
	if position.Kind != ProgressPartToolBatch {
		return nil, ErrNotFound
	}
	call, err := scanProgressCall(tx.QueryRowContext(ctx, `SELECT `+progressCallColumns+` FROM message_progress_calls c
		WHERE c.id = ? AND c.batch_id = ?`, input.CallID, input.BatchID))
	if err != nil {
		return nil, err
	}
	durationProvided := input.DurationMS != nil
	if call.State == input.State && input.Reason == "" {
		input.Reason = call.Reason
	}
	if input.OperationID == "" {
		input.OperationID = call.OperationID
	}
	if input.DurationMS == nil {
		input.DurationMS = call.DurationMS
	}
	identical := identicalProgressCall(call, input)
	if identical {
		if progress.Finalized && !progressCallTerminal(call.State) {
			return nil, &ProgressConflictError{Kind: ProgressConflictFinalizedUpdate, Stage: "call.replay", BatchID: safeProgressID(input.BatchID), CallID: safeProgressID(input.CallID)}
		}
		commit := positionProgressCommit(position, progress.Revision)
		commit.Replayed = true
		return commit, tx.Commit()
	}
	// A late nonterminal observation cannot revive a settled call. Ignore it even
	// after finalization, but never use it to grant execution or rewrite the result.
	if staleProgressCallUpdate(call, input, durationProvided) {
		commit := positionProgressCommit(position, progress.Revision)
		commit.Replayed = true
		return commit, tx.Commit()
	}
	if progress.Finalized {
		return nil, &ProgressConflictError{Kind: ProgressConflictFinalizedUpdate, Stage: "call.replay", BatchID: safeProgressID(input.BatchID), CallID: safeProgressID(input.CallID)}
	}
	if err := ensureProgressWritable(ctx, tx, owner, progress); err != nil {
		return nil, err
	}
	if !validProgressTransition(call, input.State) || call.OperationID != "" && call.OperationID != input.OperationID ||
		input.State == ProgressCallNotExecuted && input.Reason == "" {
		return nil, &ProgressConflictError{Kind: ProgressConflictInvalidTransition, Stage: "call.transition", BatchID: safeProgressID(input.BatchID), CallID: safeProgressID(input.CallID)}
	}
	if input.OperationID != "" {
		if err := verifyProgressOperation(ctx, tx, owner, input.BatchID, input.CallID, input.OperationID, input.State); err != nil {
			return nil, err
		}
	}
	started := call.Started || input.State == ProgressCallRunning
	if input.DurationMS != nil && (!started || !progressCallTerminal(input.State)) {
		return nil, &ProgressConflictError{Kind: ProgressConflictInvalidTransition, Stage: "call.transition", BatchID: safeProgressID(input.BatchID), CallID: safeProgressID(input.CallID)}
	}
	revision := progress.Revision + 1
	if _, err := tx.ExecContext(ctx, `UPDATE message_progress_calls SET state = ?,reason = ?,started = ?,revision = ?,operation_id = ?,duration_ms = ?
		WHERE id = ? AND batch_id = ?`, input.State, input.Reason, started, revision, nullIfEmpty(input.OperationID), input.DurationMS, call.ID, position.ID); err != nil {
		return nil, err
	}
	boundary := progressCallBoundary(input.State, input.Reason)
	if _, err := tx.ExecContext(ctx, `UPDATE message_progress_parts SET revision = ?,action_boundary = action_boundary OR ? WHERE id = ?`,
		revision, boundary, position.ID); err != nil {
		return nil, err
	}
	if err := commitProgressRevision(ctx, tx, owner.MessageID, progress.Revision, false); err != nil {
		return nil, err
	}
	return positionProgressCommit(position, revision), tx.Commit()
}

func staleProgressCallUpdate(call *ProgressCall, input ProgressCallUpdate, durationProvided bool) bool {
	if !progressCallTerminal(call.State) || durationProvided || input.Reason != "" {
		return false
	}
	switch input.State {
	case ProgressCallQueued, ProgressCallWaitingApproval, ProgressCallRunning:
		return input.OperationID == "" || input.OperationID == call.OperationID
	default:
		return false
	}
}

func verifyProgressOperation(ctx context.Context, tx *sql.Tx, owner ProgressOwner, batchID, callID, operationID, progressState string) error {
	var status TaskOperationStatus
	err := tx.QueryRowContext(ctx, `SELECT o.status FROM conversation_task_operations o
		JOIN conversation_tasks t ON t.id = o.task_id WHERE o.id = ? AND o.run_id = ? AND t.conversation_id = ?`,
		operationID, owner.RunID, owner.ConversationID).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if progressState == ProgressCallSucceeded && status != TaskOperationSucceeded ||
		progressState == ProgressCallFailed && status != TaskOperationFailed ||
		progressState == ProgressCallNotExecuted && status != TaskOperationFailed {
		return &ProgressConflictError{Kind: ProgressConflictReceiptMismatch, Stage: "call.receipt", BatchID: safeProgressID(batchID), CallID: safeProgressID(callID)}
	}
	return nil
}

func identicalProgressCall(call *ProgressCall, input ProgressCallUpdate) bool {
	sameDuration := call.DurationMS == nil && input.DurationMS == nil ||
		call.DurationMS != nil && input.DurationMS != nil && *call.DurationMS == *input.DurationMS
	return call.State == input.State && call.Reason == input.Reason && call.OperationID == input.OperationID && sameDuration
}

func progressCallTerminal(state string) bool {
	switch state {
	case ProgressCallSucceeded, ProgressCallFailed, ProgressCallNotExecuted, ProgressCallStopped, ProgressCallUnknown:
		return true
	default:
		return false
	}
}

func validProgressTransition(call *ProgressCall, next string) bool {
	if progressCallTerminal(call.State) {
		return false
	}
	switch next {
	case ProgressCallQueued:
		return !call.Started
	case ProgressCallWaitingApproval, ProgressCallRunning:
		return true
	case ProgressCallNotExecuted:
		return true
	case ProgressCallSucceeded, ProgressCallFailed, ProgressCallStopped, ProgressCallUnknown:
		return call.Started
	default:
		return false
	}
}

func progressCallBoundary(state, reason string) bool {
	return state == ProgressCallWaitingApproval || state == ProgressCallUnknown ||
		state == ProgressCallNotExecuted && (reason == ProgressReasonDenied || reason == ProgressReasonBlocked ||
			reason == ProgressReasonInvalidRequest || reason == ProgressReasonUnavailable ||
			reason == ProgressReasonNotStarted || reason == ProgressReasonRejected)
}

func finalizeMessageProgress(ctx context.Context, tx *sql.Tx, owner ProgressOwner, tail *ProgressTextInput, unstartedReason string) (*ProgressCommit, error) {
	progress, err := getProgressManifest(ctx, tx, owner)
	if errors.Is(err, ErrNotFound) && tail == nil {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if progress.Version == ProgressVersionLegacy {
		if tail != nil {
			return nil, &ProgressConflictError{Kind: ProgressConflictInvalidInput, Stage: "progress.finalize", PartID: safeProgressID(tail.PartID)}
		}
		return nil, nil
	}
	if progress.Finalized {
		if tail == nil {
			return nil, nil
		}
		return replayFinalizedProgressTail(ctx, tx, owner, progress, *tail)
	}
	revision := progress.Revision + 1
	if tail != nil {
		input := *tail
		input.Seal = true
		if _, _, err := writeProgressText(ctx, tx, owner.MessageID, revision, input); err != nil {
			return nil, err
		}
	}
	last, err := lastProgressPosition(ctx, tx, owner.MessageID)
	if err != nil {
		return nil, err
	}
	if err := sealProgressText(ctx, tx, last, revision); err != nil {
		return nil, err
	}
	// Bump only affected batches. A linked business receipt may outlive its display
	// update when the process exits between those commits.
	if _, err := tx.ExecContext(ctx, `UPDATE message_progress_parts AS p SET revision = ?,action_boundary = action_boundary OR EXISTS (
		SELECT 1 FROM message_progress_calls c WHERE c.batch_id = p.id AND c.started = 1
		AND c.state IN ('queued','waiting_approval','running'))
		WHERE p.message_id = ? AND EXISTS (SELECT 1 FROM message_progress_calls c WHERE c.batch_id = p.id
		AND c.state IN ('queued','waiting_approval','running'))`, revision, owner.MessageID); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE message_progress_calls AS c SET
		state = CASE WHEN EXISTS (SELECT 1 FROM conversation_task_operations o WHERE o.id = c.operation_id
				AND o.run_id = ? AND o.status = 'failed' AND o.not_started = 1) THEN 'not_executed'
			WHEN started = 0 THEN 'not_executed'
			ELSE COALESCE((SELECT o.status FROM conversation_task_operations o WHERE o.id = c.operation_id
				AND o.run_id = ? AND o.status IN ('succeeded','failed')),'unknown') END,
		reason = CASE WHEN EXISTS (SELECT 1 FROM conversation_task_operations o WHERE o.id = c.operation_id
				AND o.run_id = ? AND o.status = 'failed' AND o.not_started = 1) THEN 'not_started'
			WHEN started = 0 THEN ?
			ELSE COALESCE((SELECT CASE o.status WHEN 'succeeded' THEN '' ELSE 'failed' END
				FROM conversation_task_operations o WHERE o.id = c.operation_id AND o.run_id = ? AND o.status IN ('succeeded','failed')),'unknown') END,
		revision = ? WHERE batch_id IN (SELECT id FROM message_progress_parts WHERE message_id = ?)
		AND state IN ('queued','waiting_approval','running')`, owner.RunID, owner.RunID, owner.RunID, unstartedReason, owner.RunID, revision, owner.MessageID); err != nil {
		return nil, err
	}
	if err := commitProgressRevision(ctx, tx, owner.MessageID, progress.Revision, true); err != nil {
		return nil, err
	}
	if last == nil {
		return &ProgressCommit{Revision: revision}, nil
	}
	return positionProgressCommit(last, revision), nil
}

func replayFinalizedProgressTail(ctx context.Context, tx *sql.Tx, owner ProgressOwner, progress *MessageProgress, input ProgressTextInput) (*ProgressCommit, error) {
	if !validProgressText(input) {
		return nil, &ProgressConflictError{Kind: ProgressConflictInvalidInput, Stage: "text.finalized.validate", PartID: safeProgressID(input.PartID)}
	}
	p, err := readProgressPosition(ctx, tx, owner.MessageID, input.PartID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, &ProgressConflictError{Kind: ProgressConflictFinalizedUpdate, Stage: "text.finalized.identity", PartID: safeProgressID(input.PartID)}
		}
		return nil, err
	}
	last, err := lastProgressPosition(ctx, tx, owner.MessageID)
	if err != nil {
		return nil, err
	}
	if p.Kind != ProgressPartText || last == nil || last.ID != p.ID || !p.Sealed {
		return nil, &ProgressConflictError{Kind: ProgressConflictFinalizedUpdate, Stage: "text.finalized.identity", PartID: safeProgressID(input.PartID)}
	}
	previous, err := readProgressText(ctx, tx, p.ID)
	if err != nil {
		return nil, err
	}
	if int64(len(previous)) != p.CommittedLength {
		return nil, &ProgressConflictError{Kind: ProgressConflictLengthMismatch, Stage: "text.finalized.length", PartID: safeProgressID(p.ID), ExpectedLength: p.CommittedLength, ActualLength: int64(len(previous))}
	}
	if input.Offset < 0 || input.Offset > p.CommittedLength {
		return nil, &ProgressConflictError{Kind: ProgressConflictOffsetGap, Stage: "text.finalized.offset", PartID: safeProgressID(p.ID), ExpectedLength: p.CommittedLength, ActualLength: input.Offset}
	}
	end := input.Offset + int64(len(input.Text))
	if end != p.CommittedLength {
		return nil, &ProgressConflictError{Kind: ProgressConflictSealedUpdate, Stage: "text.finalized.tail", PartID: safeProgressID(p.ID), ExpectedLength: p.CommittedLength, ActualLength: end}
	}
	if end > int64(len(previous)) || previous[input.Offset:end] != input.Text {
		return nil, &ProgressConflictError{Kind: ProgressConflictContentMismatch, Stage: "text.finalized.content", PartID: safeProgressID(p.ID), ExpectedLength: end, ActualLength: int64(len(previous))}
	}
	commit := positionProgressCommit(p, progress.Revision)
	commit.Replayed = true
	return commit, nil
}
