package storage

import (
	"context"
	"database/sql"
	"errors"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

type progressPosition struct {
	ProgressPart
	actionBoundary bool
}

const progressPositionColumns = `id,kind,ordinal,revision,committed_length,sealed,break_before,action_boundary,is_thinking`

func scanProgressPosition(row interface{ Scan(...any) error }) (*progressPosition, error) {
	var p progressPosition
	err := row.Scan(&p.ID, &p.Kind, &p.Ordinal, &p.Revision, &p.CommittedLength, &p.Sealed, &p.BreakBefore, &p.actionBoundary, &p.IsThinking)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &p, err
}

func lastProgressPosition(ctx context.Context, q taskQueryer, messageID string) (*progressPosition, error) {
	p, err := scanProgressPosition(q.QueryRowContext(ctx, `SELECT `+progressPositionColumns+` FROM message_progress_parts
		WHERE message_id = ? ORDER BY ordinal DESC LIMIT 1`, messageID))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	return p, err
}

func readProgressPosition(ctx context.Context, q taskQueryer, messageID, partID string) (*progressPosition, error) {
	return scanProgressPosition(q.QueryRowContext(ctx, `SELECT `+progressPositionColumns+` FROM message_progress_parts
		WHERE message_id = ? AND id = ?`, messageID, partID))
}

func insertProgressPosition(ctx context.Context, tx *sql.Tx, messageID, partID, kind string, ordinal, revision int64, sealed, breakBefore, isThinking bool) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO message_progress_parts
		(id,message_id,kind,ordinal,revision,sealed,break_before,is_thinking) VALUES (?,?,?,?,?,?,?,?)`, partID, messageID, kind, ordinal, revision, sealed, breakBefore, isThinking)
	return err
}

func sealProgressText(ctx context.Context, tx *sql.Tx, current *progressPosition, revision int64) error {
	if current == nil || current.Kind != ProgressPartText || current.IsThinking || current.Sealed {
		return nil
	}
	_, err := tx.ExecContext(ctx, `UPDATE message_progress_parts SET sealed = 1, revision = ? WHERE id = ?`, revision, current.ID)
	return err
}

func positionProgressCommit(position *progressPosition, revision int64) *ProgressCommit {
	return &ProgressCommit{Revision: revision, PartID: position.ID, Ordinal: position.Ordinal, CommittedLength: position.CommittedLength}
}

// AppendProgressText appends one UTF-8 range to the existing canonical message parts.
func (r *MessageRepo) AppendProgressText(ctx context.Context, owner ProgressOwner, input ProgressTextInput) (*ProgressCommit, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	progress, err := getWritableProgress(ctx, tx, owner)
	if err != nil {
		return nil, err
	}
	p, changed, err := writeProgressText(ctx, tx, owner.MessageID, progress.Revision+1, input)
	if err != nil {
		return nil, err
	}
	if changed {
		if err := commitProgressRevision(ctx, tx, owner.MessageID, progress.Revision, false); err != nil {
			return nil, err
		}
		progress.Revision++
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	commit := positionProgressCommit(p, progress.Revision)
	commit.Replayed = !changed
	return commit, nil
}

func readProgressText(ctx context.Context, tx *sql.Tx, partID string) (string, error) {
	var previous string
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(GROUP_CONCAT(content,''),'') FROM (
		SELECT content FROM message_parts WHERE progress_part_id = ? AND type = 'text' ORDER BY seq, id)`, partID).Scan(&previous); err != nil {
		return "", err
	}
	return previous, nil
}

func writeProgressText(ctx context.Context, tx *sql.Tx, messageID string, revision int64, input ProgressTextInput) (*progressPosition, bool, error) {
	if !validProgressText(input) {
		return nil, false, &ProgressConflictError{Kind: ProgressConflictInvalidInput, Stage: "text.validate", PartID: safeProgressID(input.PartID)}
	}
	p, err := readProgressPosition(ctx, tx, messageID, input.PartID)
	last, lastErr := lastProgressPosition(ctx, tx, messageID)
	if lastErr != nil {
		return nil, false, lastErr
	}
	if errors.Is(err, ErrNotFound) {
		if input.Offset != 0 {
			return nil, false, &ProgressConflictError{Kind: ProgressConflictOffsetGap, Stage: "text.validate", PartID: safeProgressID(input.PartID), ExpectedLength: 0, ActualLength: input.Offset}
		}
		ordinal := int64(1)
		if last != nil {
			ordinal = last.Ordinal + 1
		}
		if err := sealProgressText(ctx, tx, last, revision); err != nil {
			return nil, false, err
		}
		if err := insertProgressPosition(ctx, tx, messageID, input.PartID, ProgressPartText, ordinal, revision, false, false, false); err != nil {
			return nil, false, err
		}
		p = &progressPosition{ProgressPart: ProgressPart{ID: input.PartID, Kind: ProgressPartText, Ordinal: ordinal, Revision: revision}}
		last = p
	} else if err != nil {
		return nil, false, err
	}
	if p.Kind != ProgressPartText {
		return nil, false, &ProgressConflictError{Kind: ProgressConflictIdentityMismatch, Stage: "text.identity", PartID: safeProgressID(input.PartID)}
	}
	previous, err := readProgressText(ctx, tx, p.ID)
	if err != nil {
		return nil, false, err
	}
	if int64(len(previous)) != p.CommittedLength {
		return nil, false, &ProgressConflictError{Kind: ProgressConflictLengthMismatch, Stage: "text.length", PartID: safeProgressID(p.ID), ExpectedLength: p.CommittedLength, ActualLength: int64(len(previous))}
	}
	if input.Offset > p.CommittedLength {
		return nil, false, &ProgressConflictError{Kind: ProgressConflictOffsetGap, Stage: "text.offset", PartID: safeProgressID(p.ID), ExpectedLength: p.CommittedLength, ActualLength: input.Offset}
	}
	if input.Offset < p.CommittedLength {
		return replayProgressText(ctx, tx, messageID, p, last, revision, input, previous)
	}
	if p.Sealed || last == nil || p.ID != last.ID {
		if input.Text == "" && input.Seal && p.Sealed {
			return p, false, nil
		}
		kind := ProgressConflictIdentityMismatch
		if p.Sealed {
			kind = ProgressConflictSealedUpdate
		}
		return nil, false, &ProgressConflictError{Kind: kind, Stage: "text.append", PartID: safeProgressID(p.ID)}
	}
	return writeNewProgressRange(ctx, tx, messageID, p, revision, input)
}

func replayProgressText(ctx context.Context, tx *sql.Tx, messageID string, p, last *progressPosition, revision int64, input ProgressTextInput, previous string) (*progressPosition, bool, error) {
	end := input.Offset + int64(len(input.Text))
	if end > p.CommittedLength {
		if p.Sealed {
			return nil, false, &ProgressConflictError{Kind: ProgressConflictSealedUpdate, Stage: "text.replay", PartID: safeProgressID(p.ID), ExpectedLength: p.CommittedLength, ActualLength: end}
		}
		if last == nil || last.ID != p.ID {
			return nil, false, &ProgressConflictError{Kind: ProgressConflictIdentityMismatch, Stage: "text.replay", PartID: safeProgressID(p.ID)}
		}
		overlap := p.CommittedLength - input.Offset
		if previous[input.Offset:p.CommittedLength] != input.Text[:overlap] {
			return nil, false, &ProgressConflictError{Kind: ProgressConflictContentMismatch, Stage: "text.replay", PartID: safeProgressID(p.ID), ExpectedLength: p.CommittedLength, ActualLength: end}
		}
		return writeNewProgressRange(ctx, tx, messageID, p, revision, ProgressTextInput{
			PartID: p.ID, Offset: p.CommittedLength, Text: input.Text[overlap:], Seal: input.Seal,
		})
	}
	if input.Seal && end != p.CommittedLength {
		return nil, false, &ProgressConflictError{Kind: ProgressConflictSealedUpdate, Stage: "text.replay", PartID: safeProgressID(p.ID), ExpectedLength: p.CommittedLength, ActualLength: end}
	}
	if end > int64(len(previous)) || previous[input.Offset:end] != input.Text {
		return nil, false, &ProgressConflictError{Kind: ProgressConflictContentMismatch, Stage: "text.replay", PartID: safeProgressID(p.ID), ExpectedLength: end, ActualLength: int64(len(previous))}
	}
	if input.Seal && !p.Sealed && last != nil && last.ID == p.ID {
		if err := sealProgressText(ctx, tx, p, revision); err != nil {
			return nil, false, err
		}
		p.Sealed, p.Revision = true, revision
		return p, true, nil
	}
	return p, false, nil
}

func writeNewProgressRange(ctx context.Context, tx *sql.Tx, messageID string, p *progressPosition, revision int64, input ProgressTextInput) (*progressPosition, bool, error) {
	if input.Text == "" && !input.Seal {
		return p, false, nil
	}
	if input.Text != "" {
		if err := insertProgressMessagePart(ctx, tx, messageID, p.ID, PartText, input.Text); err != nil {
			return nil, false, err
		}
	}
	p.CommittedLength += int64(len(input.Text))
	p.Sealed, p.Revision = input.Seal, revision
	if _, err := tx.ExecContext(ctx, `UPDATE message_progress_parts SET committed_length = ?, sealed = ?, revision = ? WHERE id = ?`,
		p.CommittedLength, p.Sealed, p.Revision, p.ID); err != nil {
		return nil, false, err
	}
	return p, true, nil
}

func insertProgressMessagePart(ctx context.Context, tx *sql.Tx, messageID, progressPartID, typ, content string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO message_parts (id,message_id,seq,type,content,created_at,progress_part_id)
		VALUES (?,?,(SELECT COALESCE(MAX(seq),0)+1 FROM message_parts WHERE message_id = ?),?,?,?,?)`,
		uuid.NewString(), messageID, messageID, typ, content, time.Now().UTC(), progressPartID)
	return err
}

// AppendProgressThinking creates or appends an independent ordered thinking step for one model turn.
func (r *MessageRepo) AppendProgressThinking(ctx context.Context, owner ProgressOwner, input ProgressThinkingInput) (*ProgressCommit, error) {
	if !isProgressToken(input.PartID, 160) || !utf8.ValidString(input.Text) || input.Offset < 0 || input.Text == "" && !input.Seal {
		return nil, &ProgressConflictError{Kind: ProgressConflictInvalidInput, Stage: "thinking.validate", PartID: safeProgressID(input.PartID)}
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	progress, err := getWritableProgress(ctx, tx, owner)
	if err != nil {
		return nil, err
	}
	revision := progress.Revision + 1
	p, err := readProgressPosition(ctx, tx, owner.MessageID, input.PartID)
	if errors.Is(err, ErrNotFound) {
		if input.Offset != 0 {
			return nil, &ProgressConflictError{Kind: ProgressConflictOffsetGap, Stage: "thinking.validate", PartID: safeProgressID(input.PartID), ExpectedLength: 0, ActualLength: input.Offset}
		}
		last, lastErr := lastProgressPosition(ctx, tx, owner.MessageID)
		if lastErr != nil {
			return nil, lastErr
		}
		ordinal := int64(1)
		if last != nil {
			if err := sealProgressText(ctx, tx, last, revision); err != nil {
				return nil, err
			}
			ordinal = last.Ordinal + 1
		}
		if err := insertProgressPosition(ctx, tx, owner.MessageID, input.PartID, ProgressPartText, ordinal, revision, false, false, true); err != nil {
			return nil, err
		}
		p = &progressPosition{ProgressPart: ProgressPart{ID: input.PartID, Kind: ProgressPartText, Ordinal: ordinal, Revision: revision, IsThinking: true}}
	} else if err != nil {
		return nil, err
	}
	if !p.IsThinking {
		return nil, &ProgressConflictError{Kind: ProgressConflictIdentityMismatch, Stage: "thinking.identity", PartID: safeProgressID(input.PartID)}
	}
	var existing string
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(GROUP_CONCAT(content,''),'') FROM (
		SELECT content FROM message_parts WHERE progress_part_id = ? AND type = 'thinking' ORDER BY seq,id)`, input.PartID).Scan(&existing); err != nil {
		return nil, err
	}
	end := input.Offset + int64(len(input.Text))
	changed := false
	replayed := false
	switch {
	case input.Offset < int64(len(existing)):
		existingLen := int64(len(existing))
		overlapEnd := min(end, existingLen)
		overlapLen := overlapEnd - input.Offset
		if overlapLen < 0 || existing[input.Offset:overlapEnd] != input.Text[:overlapLen] {
			return nil, &ProgressConflictError{Kind: ProgressConflictContentMismatch, Stage: "thinking.replay", PartID: safeProgressID(input.PartID), ExpectedLength: overlapEnd, ActualLength: existingLen}
		}
		if end > existingLen {
			if p.Sealed {
				return nil, &ProgressConflictError{Kind: ProgressConflictSealedUpdate, Stage: "thinking.replay", PartID: safeProgressID(input.PartID), ExpectedLength: existingLen, ActualLength: end}
			}
			if err := insertProgressMessagePart(ctx, tx, owner.MessageID, input.PartID, PartThinking, input.Text[overlapLen:]); err != nil {
				return nil, err
			}
			changed = true
		}
		if input.Seal && end < existingLen {
			return nil, &ProgressConflictError{Kind: ProgressConflictSealedUpdate, Stage: "thinking.replay", PartID: safeProgressID(input.PartID), ExpectedLength: existingLen, ActualLength: end}
		}
		replayed = true
	case input.Offset > int64(len(existing)):
		return nil, &ProgressConflictError{Kind: ProgressConflictOffsetGap, Stage: "thinking.offset", PartID: safeProgressID(input.PartID), ExpectedLength: int64(len(existing)), ActualLength: input.Offset}
	case input.Text != "":
		if p.Sealed {
			return nil, &ProgressConflictError{Kind: ProgressConflictSealedUpdate, Stage: "thinking.append", PartID: safeProgressID(input.PartID)}
		}
		if err := insertProgressMessagePart(ctx, tx, owner.MessageID, input.PartID, PartThinking, input.Text); err != nil {
			return nil, err
		}
		changed = true
	case input.Seal && p.Sealed:
		replayed = true
	}
	if input.Seal && !p.Sealed {
		if _, err := tx.ExecContext(ctx, `UPDATE message_progress_parts SET sealed = 1, revision = ? WHERE id = ?`, revision, input.PartID); err != nil {
			return nil, err
		}
		p.Sealed, p.Revision = true, revision
		changed = true
	}
	if changed {
		if err := commitProgressRevision(ctx, tx, owner.MessageID, progress.Revision, false); err != nil {
			return nil, err
		}
		progress.Revision = revision
		p.Revision = revision
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	commit := positionProgressCommit(p, progress.Revision)
	commit.Replayed = replayed && !changed
	return commit, nil
}

// AppendThinkingFallback 保存有序思考失败时的完整展示兜底；part 保持未 seal，不伪造写入成功。
func (r *MessageRepo) AppendThinkingFallback(ctx context.Context, owner ProgressOwner, partID, text string) (*ProgressCommit, error) {
	if !isProgressToken(partID, 160) || !utf8.ValidString(text) || text == "" {
		return nil, &ProgressConflictError{Kind: ProgressConflictInvalidInput, Stage: "thinking_fallback.validate", PartID: safeProgressID(partID)}
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	progress, err := getWritableProgress(ctx, tx, owner)
	if err != nil {
		return nil, err
	}
	revision := progress.Revision + 1
	p, err := readProgressPosition(ctx, tx, owner.MessageID, partID)
	if errors.Is(err, ErrNotFound) {
		last, lastErr := lastProgressPosition(ctx, tx, owner.MessageID)
		if lastErr != nil {
			return nil, lastErr
		}
		ordinal := int64(1)
		if last != nil {
			if err := sealProgressText(ctx, tx, last, revision); err != nil {
				return nil, err
			}
			ordinal = last.Ordinal + 1
		}
		if err := insertProgressPosition(ctx, tx, owner.MessageID, partID, ProgressPartText, ordinal, revision, false, false, true); err != nil {
			return nil, err
		}
		p = &progressPosition{ProgressPart: ProgressPart{ID: partID, Kind: ProgressPartText, Ordinal: ordinal, Revision: revision, IsThinking: true}}
	} else if err != nil {
		return nil, err
	}
	if !p.IsThinking {
		return nil, &ProgressConflictError{Kind: ProgressConflictIdentityMismatch, Stage: "thinking_fallback.identity", PartID: safeProgressID(partID)}
	}
	if p.Sealed {
		return nil, &ProgressConflictError{Kind: ProgressConflictSealedUpdate, Stage: "thinking_fallback.sealed", PartID: safeProgressID(partID)}
	}
	var existing string
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(GROUP_CONCAT(content,''),'') FROM (
		SELECT content FROM message_parts WHERE progress_part_id=? AND type=? ORDER BY seq,id)`, partID, PartThinkingFallback).Scan(&existing); err != nil {
		return nil, err
	}
	if existing != "" {
		if existing != text {
			return nil, &ProgressConflictError{Kind: ProgressConflictContentMismatch, Stage: "thinking_fallback.replay", PartID: safeProgressID(partID), ExpectedLength: int64(len(existing)), ActualLength: int64(len(text))}
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		commit := positionProgressCommit(p, progress.Revision)
		commit.Replayed = true
		return commit, nil
	}
	if err := insertProgressMessagePart(ctx, tx, owner.MessageID, partID, PartThinkingFallback, text); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE message_progress_parts SET revision=? WHERE id=?`, revision, partID); err != nil {
		return nil, err
	}
	p.Revision = revision
	if err := commitProgressRevision(ctx, tx, owner.MessageID, progress.Revision, false); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return positionProgressCommit(p, revision), nil
}

// LinkProgressThinking attaches one model turn's reasoning to its ordered text position.
// A missing position is created for reasoning-only output, so no schema extension is required.
func (r *MessageRepo) LinkProgressThinking(ctx context.Context, owner ProgressOwner, partID, text string, seal bool) (*ProgressCommit, error) {
	if !isProgressToken(partID, 160) || !utf8.ValidString(text) || text == "" {
		return nil, &ProgressConflictError{Kind: ProgressConflictInvalidInput, Stage: "thinking.link.validate", PartID: safeProgressID(partID)}
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	progress, err := getWritableProgress(ctx, tx, owner)
	if err != nil {
		return nil, err
	}
	revision := progress.Revision + 1
	p, err := readProgressPosition(ctx, tx, owner.MessageID, partID)
	if errors.Is(err, ErrNotFound) {
		last, lastErr := lastProgressPosition(ctx, tx, owner.MessageID)
		if lastErr != nil {
			return nil, lastErr
		}
		ordinal := int64(1)
		if last != nil {
			if err := sealProgressText(ctx, tx, last, revision); err != nil {
				return nil, err
			}
			ordinal = last.Ordinal + 1
		}
		if err := insertProgressPosition(ctx, tx, owner.MessageID, partID, ProgressPartText, ordinal, revision, seal, false, false); err != nil {
			return nil, err
		}
		p = &progressPosition{ProgressPart: ProgressPart{ID: partID, Kind: ProgressPartText, Ordinal: ordinal, Revision: revision, Sealed: seal}}
	} else if err != nil {
		return nil, err
	}
	if p.Kind != ProgressPartText {
		return nil, &ProgressConflictError{Kind: ProgressConflictIdentityMismatch, Stage: "thinking.link.identity", PartID: safeProgressID(partID)}
	}
	var existing string
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(GROUP_CONCAT(content,''),'') FROM (
		SELECT content FROM message_parts WHERE progress_part_id = ? AND type = 'thinking' ORDER BY seq,id)`, partID).Scan(&existing); err != nil {
		return nil, err
	}
	changed := false
	replayed := false
	if existing == "" {
		if err := insertProgressMessagePart(ctx, tx, owner.MessageID, partID, PartThinking, text); err != nil {
			return nil, err
		}
		changed = true
	} else if existing != text {
		return nil, &ProgressConflictError{Kind: ProgressConflictContentMismatch, Stage: "thinking.link.replay", PartID: safeProgressID(partID), ExpectedLength: int64(len(text)), ActualLength: int64(len(existing))}
	} else {
		replayed = true
	}
	if seal && !p.Sealed {
		if _, err := tx.ExecContext(ctx, `UPDATE message_progress_parts SET sealed = 1, revision = ? WHERE id = ?`, revision, partID); err != nil {
			return nil, err
		}
		p.Sealed, p.Revision = true, revision
		changed = true
	}
	if changed {
		if err := commitProgressRevision(ctx, tx, owner.MessageID, progress.Revision, false); err != nil {
			return nil, err
		}
		progress.Revision = revision
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	commit := positionProgressCommit(p, progress.Revision)
	commit.Replayed = replayed && !changed
	return commit, nil
}

// RegisterProgressBatch seals preceding text and reserves the batch before any call may execute.
func (r *MessageRepo) RegisterProgressBatch(ctx context.Context, owner ProgressOwner, input RegisterProgressBatchInput) (*ProgressCommit, error) {
	calls, err := normalizeProposedCalls(input)
	if err != nil {
		return nil, err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	progress, err := getWritableProgress(ctx, tx, owner)
	if err != nil {
		return nil, err
	}
	var protected bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM run_full_access WHERE run_id = ?)`, owner.RunID).Scan(&protected); err != nil {
		return nil, err
	}
	if protected {
		for i := range calls {
			calls[i].UpstreamID = ""
		}
	}
	if existing, err := readProgressPosition(ctx, tx, owner.MessageID, input.BatchID); err == nil {
		if existing.Kind != ProgressPartToolBatch {
			return nil, &ProgressConflictError{Kind: ProgressConflictIdentityMismatch, Stage: "batch.replay", BatchID: safeProgressID(input.BatchID)}
		}
		if err := verifyProgressBatchReplay(ctx, tx, existing.ID, calls); err != nil {
			return nil, err
		}
		if input.TextTail != nil {
			tail := *input.TextTail
			tail.Seal = true
			previous, changed, err := writeProgressText(ctx, tx, owner.MessageID, progress.Revision+1, tail)
			if err != nil {
				return nil, err
			}
			if changed || previous.Ordinal+1 != existing.Ordinal {
				return nil, &ProgressConflictError{Kind: ProgressConflictIdentityMismatch, Stage: "batch.replay", BatchID: safeProgressID(input.BatchID), PartID: safeProgressID(tail.PartID)}
			}
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		commit := positionProgressCommit(existing, progress.Revision)
		commit.Replayed = true
		return commit, nil
	} else if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	revision := progress.Revision + 1
	if input.TextTail != nil {
		tail := *input.TextTail
		tail.Seal = true
		if _, _, err := writeProgressText(ctx, tx, owner.MessageID, revision, tail); err != nil {
			return nil, err
		}
	}
	previous, err := lastProgressPosition(ctx, tx, owner.MessageID)
	if err != nil {
		return nil, err
	}
	ordinal := int64(1)
	breakBefore := input.BreakBefore
	if previous != nil {
		ordinal = previous.Ordinal + 1
		breakBefore = breakBefore || previous.Kind == ProgressPartToolBatch && previous.actionBoundary
	}
	if err := sealProgressText(ctx, tx, previous, revision); err != nil {
		return nil, err
	}
	if err := insertProgressPosition(ctx, tx, owner.MessageID, input.BatchID, ProgressPartToolBatch, ordinal, revision, true, breakBefore, false); err != nil {
		return nil, err
	}
	if err := insertProgressMessagePart(ctx, tx, owner.MessageID, input.BatchID, ProgressPartToolBatch, ""); err != nil {
		return nil, err
	}
	var actionBoundary bool
	for i, call := range calls {
		if _, err := tx.ExecContext(ctx, `INSERT INTO message_progress_calls
			(id,batch_id,ordinal,upstream_id,tool_name,state,reason,revision) VALUES (?,?,?,?,?,?,?,?)`,
			call.ID, input.BatchID, i+1, call.UpstreamID, call.Name, call.State, call.Reason, revision); err != nil {
			return nil, err
		}
		actionBoundary = actionBoundary || progressCallBoundary(call.State, call.Reason)
	}
	if actionBoundary {
		if _, err := tx.ExecContext(ctx, `UPDATE message_progress_parts SET action_boundary = 1 WHERE id = ?`, input.BatchID); err != nil {
			return nil, err
		}
	}
	if err := commitProgressRevision(ctx, tx, owner.MessageID, progress.Revision, false); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &ProgressCommit{PartID: input.BatchID, Ordinal: ordinal, Revision: revision}, nil
}

func normalizeProposedCalls(input RegisterProgressBatchInput) ([]ProgressCallInput, error) {
	if !isProgressToken(input.BatchID, 160) || len(input.Calls) == 0 || len(input.Calls) > 1024 {
		return nil, &ProgressConflictError{Kind: ProgressConflictInvalidInput, Stage: "batch.validate", BatchID: safeProgressID(input.BatchID)}
	}
	seen := make(map[string]bool, len(input.Calls))
	calls := make([]ProgressCallInput, 0, len(input.Calls))
	for _, call := range input.Calls {
		if !isProgressToken(call.ID, 160) || seen[call.ID] || !validProgressReason(call.Reason) {
			return nil, &ProgressConflictError{Kind: ProgressConflictInvalidInput, Stage: "batch.validate", BatchID: safeProgressID(input.BatchID), CallID: safeProgressID(call.ID)}
		}
		seen[call.ID] = true
		if !safeProgressTraceID(call.UpstreamID) {
			call.UpstreamID = ""
		}
		if !isProgressToken(call.Name, 100) {
			call.Name = "tool"
		}
		if call.State == "" {
			call.State = ProgressCallQueued
		}
		if (call.State != ProgressCallQueued || call.Reason != "") && (call.State != ProgressCallNotExecuted || call.Reason == "") {
			return nil, &ProgressConflictError{Kind: ProgressConflictInvalidInput, Stage: "batch.validate", BatchID: safeProgressID(input.BatchID), CallID: safeProgressID(call.ID)}
		}
		calls = append(calls, call)
	}
	return calls, nil
}

func verifyProgressBatchReplay(ctx context.Context, tx *sql.Tx, batchID string, calls []ProgressCallInput) error {
	rows, err := tx.QueryContext(ctx, `SELECT id,upstream_id,tool_name,state,reason FROM message_progress_calls WHERE batch_id = ? ORDER BY ordinal`, batchID)
	if err != nil {
		return err
	}
	defer rows.Close()
	index := 0
	for rows.Next() {
		var id, upstreamID, tool, state, reason string
		if err := rows.Scan(&id, &upstreamID, &tool, &state, &reason); err != nil {
			return err
		}
		if index >= len(calls) {
			return &ProgressConflictError{Kind: ProgressConflictIdentityMismatch, Stage: "batch.replay", BatchID: safeProgressID(batchID), CallID: safeProgressID(id)}
		}
		proposed := calls[index]
		if id != proposed.ID || upstreamID != proposed.UpstreamID || tool != proposed.Name {
			return &ProgressConflictError{Kind: ProgressConflictIdentityMismatch, Stage: "batch.replay", BatchID: safeProgressID(batchID), CallID: safeProgressID(id)}
		}
		// Once execution has advanced, current state no longer proves the original reservation.
		// Compare initial state/reason only while the stored slot is still queued, or when both
		// the stored and proposed slot are explicitly not executed.
		if state == ProgressCallQueued || state == ProgressCallNotExecuted {
			if state != proposed.State || reason != proposed.Reason {
				return &ProgressConflictError{Kind: ProgressConflictIdentityMismatch, Stage: "batch.replay", BatchID: safeProgressID(batchID), CallID: safeProgressID(id)}
			}
		}
		index++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if index != len(calls) {
		return &ProgressConflictError{Kind: ProgressConflictIdentityMismatch, Stage: "batch.replay", BatchID: safeProgressID(batchID)}
	}
	return nil
}
