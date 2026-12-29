package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
)

// TransientPurgePlan 是瞬时轨迹清理的只读选择集；正文与思考必须已在消息片段中逐字覆盖。
type TransientPurgePlan struct {
	SelectionHash   string
	InitialEvents   int64
	MaxRowID        int64
	TotalRuns       int
	EligibleRuns    int
	ProtectedRuns   int
	TotalEvents     int64
	EligibleEvents  int64
	ProtectedEvents int64
	EligibleRunIDs  []string `json:"-"`
	ProtectedRunIDs []string `json:"-"`
}

// TransientPurgeBatch 描述一批按 rowid 提交的瞬时轨迹删除。
type TransientPurgeBatch struct {
	LastRowID int64
	Deleted   int64
	Done      bool
}

// RawThinkingPurgePlan 只包含与有序思考逐字一致的 raw thinking 片段。
type RawThinkingPurgePlan struct {
	Messages int64
	Parts    int64
	Bytes    int64
	PartIDs  []string `json:"-"`
}

// RawThinkingPurgeBatch 描述一批 raw thinking 删除结果。
type RawThinkingPurgeBatch struct {
	DeletedParts    int64
	DeletedMessages int64
	Done            bool
}

// PreviewTransientPurge 校验每个旧 Run 的事件文本是否已被有序消息完整覆盖，无法证明时默认保护。
func (r *TrajectoryRepo) PreviewTransientPurge(ctx context.Context) (TransientPurgePlan, error) {
	plan := TransientPurgePlan{}
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(MAX(rowid),0)
		FROM run_events WHERE type IN ('thinking','delta')`).Scan(&plan.TotalEvents, &plan.MaxRowID); err != nil {
		return plan, err
	}
	plan.InitialEvents = plan.TotalEvents
	rows, err := r.db.QueryContext(ctx, `SELECT DISTINCT run_id FROM run_events
		WHERE type IN ('thinking','delta') ORDER BY run_id`)
	if err != nil {
		return plan, err
	}
	var runIDs []string
	for rows.Next() {
		var runID string
		if err := rows.Scan(&runID); err != nil {
			rows.Close()
			return plan, err
		}
		runIDs = append(runIDs, runID)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return plan, err
	}
	rows.Close()
	plan.TotalRuns = len(runIDs)
	for _, runID := range runIDs {
		eligible, eventCount, err := r.transientRunCovered(ctx, runID)
		if err != nil {
			return plan, err
		}
		if eligible {
			plan.EligibleRuns++
			plan.EligibleEvents += eventCount
			plan.EligibleRunIDs = append(plan.EligibleRunIDs, runID)
		} else {
			plan.ProtectedRuns++
			plan.ProtectedEvents += eventCount
			plan.ProtectedRunIDs = append(plan.ProtectedRunIDs, runID)
		}
	}
	sort.Strings(plan.EligibleRunIDs)
	sort.Strings(plan.ProtectedRunIDs)
	plan.SelectionHash = transientPurgeSelectionHash(plan.EligibleRunIDs, plan.ProtectedRunIDs)
	return plan, nil
}

func transientPurgeSelectionHash(eligible, protected []string) string {
	eligible = append([]string(nil), eligible...)
	protected = append([]string(nil), protected...)
	sort.Strings(eligible)
	sort.Strings(protected)
	hash := sha256.New()
	_, _ = fmt.Fprintf(hash, "eligible:%d\n", len(eligible))
	for _, runID := range eligible {
		_, _ = fmt.Fprintf(hash, "%d:%s\n", len(runID), runID)
	}
	_, _ = fmt.Fprintf(hash, "protected:%d\n", len(protected))
	for _, runID := range protected {
		_, _ = fmt.Fprintf(hash, "%d:%s\n", len(runID), runID)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func (r *TrajectoryRepo) transientRunCovered(ctx context.Context, runID string) (bool, int64, error) {
	var messageCount int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE run_id=? AND role='assistant'`, runID).Scan(&messageCount); err != nil {
		return false, 0, err
	}
	if messageCount != 1 {
		count, err := r.transientEventCount(ctx, runID)
		return false, count, err
	}
	var messageID string
	if err := r.db.QueryRowContext(ctx, `SELECT id FROM messages WHERE run_id=? AND role='assistant'`, runID).Scan(&messageID); err != nil {
		return false, 0, err
	}
	var ordered bool
	if err := r.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM message_progress
		WHERE message_id=? AND run_id=? AND version=?)`, messageID, runID, ProgressVersionOrdered).Scan(&ordered); err != nil {
		return false, 0, err
	}
	if !ordered {
		count, err := r.transientEventCount(ctx, runID)
		return false, count, err
	}
	deltaHash, deltaCount, deltaOK, err := hashTransientEventText(ctx, r.db, runID, "delta")
	if err != nil {
		return false, 0, err
	}
	thinkingHash, thinkingCount, thinkingOK, err := hashTransientEventText(ctx, r.db, runID, "thinking")
	if err != nil {
		return false, 0, err
	}
	eventCount := deltaCount + thinkingCount
	if !deltaOK || !thinkingOK {
		return false, eventCount, nil
	}
	if deltaCount > 0 {
		partHash, err := hashMessagePartText(ctx, r.db, `SELECT content FROM message_parts
			WHERE message_id=? AND type='text' ORDER BY seq,id`, messageID)
		if err != nil {
			return false, 0, err
		}
		if deltaHash != partHash {
			return false, eventCount, nil
		}
	}
	if thinkingCount > 0 {
		partHash, err := hashMessagePartText(ctx, r.db, `SELECT p.content FROM message_progress_parts pp
			JOIN message_parts p ON p.progress_part_id=pp.id AND p.message_id=pp.message_id AND p.type='thinking'
			WHERE pp.message_id=? ORDER BY pp.ordinal,p.seq,p.id`, messageID)
		if err != nil {
			return false, 0, err
		}
		if thinkingHash != partHash {
			return false, eventCount, nil
		}
	}
	return true, eventCount, nil
}

func (r *TrajectoryRepo) transientEventCount(ctx context.Context, runID string) (int64, error) {
	var count int64
	err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM run_events WHERE run_id=? AND type IN ('thinking','delta')`, runID).Scan(&count)
	return count, err
}

func hashTransientEventText(ctx context.Context, q taskQueryer, runID, eventType string) (string, int64, bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT payload_json FROM run_events
		WHERE run_id=? AND type=? ORDER BY seq,id`, runID, eventType)
	if err != nil {
		return "", 0, false, err
	}
	defer rows.Close()
	hash := sha256.New()
	var count int64
	for rows.Next() {
		var payload string
		if err := rows.Scan(&payload); err != nil {
			return "", count, false, err
		}
		count++
		var decoded struct {
			Text *string `json:"text"`
		}
		if err := json.Unmarshal([]byte(payload), &decoded); err != nil || decoded.Text == nil {
			return "", count, false, nil
		}
		_, _ = hash.Write([]byte(*decoded.Text))
	}
	if err := rows.Err(); err != nil {
		return "", count, false, err
	}
	return hex.EncodeToString(hash.Sum(nil)), count, true, nil
}

func hashMessagePartText(ctx context.Context, q taskQueryer, query, messageID string) (string, error) {
	rows, err := q.QueryContext(ctx, query, messageID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	hash := sha256.New()
	for rows.Next() {
		var content string
		if err := rows.Scan(&content); err != nil {
			return "", err
		}
		_, _ = hash.Write([]byte(content))
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// CountTransientEvents 用于续跑前确认选择集没有新增或外部删除。
func (r *TrajectoryRepo) CountTransientEvents(ctx context.Context) (int64, error) {
	var count int64
	err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM run_events WHERE type IN ('thinking','delta')`).Scan(&count)
	return count, err
}

// TransientPurgeProgress 是 checkpoint 与数据库实际提交结果对齐后的续跑位置。
type TransientPurgeProgress struct {
	LastRowID int64
	Deleted   int64
}

// ReconcileTransientPurgeResume 校验原始选择集，并容忍“删除已提交但 checkpoint 尚未写入”的崩溃窗口。
func (r *TrajectoryRepo) ReconcileTransientPurgeResume(ctx context.Context, plan TransientPurgePlan, lastRowID, deleted int64) (TransientPurgeProgress, error) {
	progress := TransientPurgeProgress{LastRowID: lastRowID, Deleted: deleted}
	if plan.SelectionHash == "" || plan.SelectionHash != transientPurgeSelectionHash(plan.EligibleRunIDs, plan.ProtectedRunIDs) {
		return progress, fmt.Errorf("transient purge selection hash mismatch")
	}
	if plan.TotalEvents != plan.EligibleEvents+plan.ProtectedEvents || plan.TotalRuns != len(plan.EligibleRunIDs)+len(plan.ProtectedRunIDs) {
		return progress, fmt.Errorf("transient purge plan counts are inconsistent")
	}
	if deleted < 0 || deleted > plan.EligibleEvents || lastRowID < 0 || lastRowID > plan.MaxRowID {
		return progress, fmt.Errorf("transient purge checkpoint is out of range")
	}
	eligibleJSON, err := json.Marshal(plan.EligibleRunIDs)
	if err != nil {
		return progress, err
	}
	protectedJSON, err := json.Marshal(plan.ProtectedRunIDs)
	if err != nil {
		return progress, err
	}
	var total, maxRowID, eligibleCount, protectedCount int64
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(MAX(rowid),0)
		FROM run_events WHERE type IN ('thinking','delta')`).Scan(&total, &maxRowID); err != nil {
		return progress, err
	}
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM run_events
		WHERE type IN ('thinking','delta') AND run_id IN (SELECT value FROM json_each(?))`, string(eligibleJSON)).Scan(&eligibleCount); err != nil {
		return progress, err
	}
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM run_events
		WHERE type IN ('thinking','delta') AND run_id IN (SELECT value FROM json_each(?))`, string(protectedJSON)).Scan(&protectedCount); err != nil {
		return progress, err
	}
	if total != eligibleCount+protectedCount {
		return progress, fmt.Errorf("transient events outside the saved selection appeared")
	}
	if protectedCount != plan.ProtectedEvents {
		return progress, fmt.Errorf("protected transient events changed")
	}
	if maxRowID > plan.MaxRowID {
		return progress, fmt.Errorf("new transient events appeared after the purge plan was created")
	}
	actualDeleted := plan.EligibleEvents - eligibleCount
	if actualDeleted < deleted {
		return progress, fmt.Errorf("transient purge checkpoint is ahead of the database")
	}
	if total != plan.TotalEvents-actualDeleted {
		return progress, fmt.Errorf("transient event count does not match the checkpoint")
	}

	originalEligible := make(map[string]struct{}, len(plan.EligibleRunIDs))
	for _, runID := range plan.EligibleRunIDs {
		originalEligible[runID] = struct{}{}
	}
	rows, err := r.db.QueryContext(ctx, `SELECT DISTINCT run_id FROM run_events
		WHERE type IN ('thinking','delta') AND run_id IN (SELECT value FROM json_each(?)) ORDER BY run_id`, string(eligibleJSON))
	if err != nil {
		return progress, err
	}
	for rows.Next() {
		var runID string
		if err := rows.Scan(&runID); err != nil {
			rows.Close()
			return progress, err
		}
		if _, ok := originalEligible[runID]; !ok {
			rows.Close()
			return progress, fmt.Errorf("eligible transient run selection changed")
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return progress, err
	}
	rows.Close()

	rows, err = r.db.QueryContext(ctx, `SELECT DISTINCT run_id FROM run_events
		WHERE type IN ('thinking','delta') AND run_id IN (SELECT value FROM json_each(?)) ORDER BY run_id`, string(protectedJSON))
	if err != nil {
		return progress, err
	}
	var currentProtected []string
	for rows.Next() {
		var runID string
		if err := rows.Scan(&runID); err != nil {
			rows.Close()
			return progress, err
		}
		currentProtected = append(currentProtected, runID)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return progress, err
	}
	rows.Close()
	if transientPurgeSelectionHash(nil, currentProtected) != transientPurgeSelectionHash(nil, plan.ProtectedRunIDs) {
		return progress, fmt.Errorf("protected transient run selection changed")
	}

	safeLastRowID := lastRowID
	if actualDeleted != deleted {
		var firstRemaining sql.NullInt64
		if err := r.db.QueryRowContext(ctx, `SELECT MIN(rowid) FROM run_events
			WHERE type IN ('thinking','delta') AND run_id IN (SELECT value FROM json_each(?))`, string(eligibleJSON)).Scan(&firstRemaining); err != nil {
			return progress, err
		}
		if firstRemaining.Valid {
			safeLastRowID = firstRemaining.Int64 - 1
		} else {
			safeLastRowID = plan.MaxRowID
		}
		if safeLastRowID < lastRowID {
			return progress, fmt.Errorf("transient purge checkpoint overlaps remaining eligible events")
		}
	}
	var pending bool
	if err := r.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM run_events
		WHERE type IN ('thinking','delta') AND rowid<=? AND run_id IN (SELECT value FROM json_each(?)))`, safeLastRowID, string(eligibleJSON)).Scan(&pending); err != nil {
		return progress, err
	}
	if pending {
		return progress, fmt.Errorf("eligible transient events remain at or before the checkpoint")
	}
	progress.LastRowID = safeLastRowID
	progress.Deleted = actualDeleted
	return progress, nil
}

// PurgeTransientBatch 按 rowid keyset 删除一批已证明可清理的事件。
func (r *TrajectoryRepo) PurgeTransientBatch(ctx context.Context, plan TransientPurgePlan, lastRowID int64, limit int) (TransientPurgeBatch, error) {
	result := TransientPurgeBatch{LastRowID: lastRowID, Done: true}
	if plan.SelectionHash == "" || plan.SelectionHash != transientPurgeSelectionHash(plan.EligibleRunIDs, plan.ProtectedRunIDs) {
		return result, fmt.Errorf("transient purge selection hash mismatch")
	}
	if len(plan.EligibleRunIDs) == 0 || plan.MaxRowID <= 0 {
		return result, nil
	}
	if limit <= 0 {
		limit = 2000
	}
	limit = min(limit, 5000)
	runIDsJSON, err := json.Marshal(plan.EligibleRunIDs)
	if err != nil {
		return result, err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT rowid FROM run_events
		WHERE type IN ('thinking','delta') AND rowid>? AND rowid<=?
		AND run_id IN (SELECT value FROM json_each(?))
		ORDER BY rowid LIMIT ?`, lastRowID, plan.MaxRowID, string(runIDsJSON), limit)
	if err != nil {
		return result, err
	}
	var rowIDs []int64
	for rows.Next() {
		var rowID int64
		if err := rows.Scan(&rowID); err != nil {
			rows.Close()
			return result, err
		}
		rowIDs = append(rowIDs, rowID)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return result, err
	}
	rows.Close()
	if len(rowIDs) == 0 {
		return result, tx.Commit()
	}
	rowIDsJSON, err := json.Marshal(rowIDs)
	if err != nil {
		return result, err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM run_events WHERE rowid IN (SELECT value FROM json_each(?))`, string(rowIDsJSON))
	if err != nil {
		return result, err
	}
	deleted, err := res.RowsAffected()
	if err != nil {
		return result, err
	}
	if deleted != int64(len(rowIDs)) {
		return result, fmt.Errorf("transient purge deleted %d rows, expected %d", deleted, len(rowIDs))
	}
	if err := tx.Commit(); err != nil {
		return result, err
	}
	result.LastRowID = rowIDs[len(rowIDs)-1]
	result.Deleted = deleted
	result.Done = len(rowIDs) < limit
	return result, nil
}

// PreviewRawThinkingPurge 只选择 raw 与 ordered thinking 聚合文本完全一致的消息。
func (r *TrajectoryRepo) PreviewRawThinkingPurge(ctx context.Context) (RawThinkingPurgePlan, error) {
	plan := RawThinkingPurgePlan{}
	rows, err := r.db.QueryContext(ctx, `SELECT DISTINCT p.message_id FROM message_parts p
		WHERE p.type='thinking' AND p.progress_part_id IS NULL
		AND EXISTS (SELECT 1 FROM message_progress_parts pp JOIN message_parts op
			ON op.progress_part_id=pp.id AND op.message_id=pp.message_id AND op.type='thinking'
			WHERE pp.message_id=p.message_id)
		ORDER BY p.message_id`)
	if err != nil {
		return plan, err
	}
	var messageIDs []string
	for rows.Next() {
		var messageID string
		if err := rows.Scan(&messageID); err != nil {
			rows.Close()
			return plan, err
		}
		messageIDs = append(messageIDs, messageID)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return plan, err
	}
	rows.Close()
	for _, messageID := range messageIDs {
		rawHash, rawParts, rawBytes, err := hashRawThinking(ctx, r.db, messageID)
		if err != nil {
			return plan, err
		}
		orderedHash, err := hashMessagePartText(ctx, r.db, `SELECT p.content FROM message_progress_parts pp
			JOIN message_parts p ON p.progress_part_id=pp.id AND p.message_id=pp.message_id AND p.type='thinking'
			WHERE pp.message_id=? ORDER BY pp.ordinal,p.seq,p.id`, messageID)
		if err != nil {
			return plan, err
		}
		if rawParts == 0 || rawHash != orderedHash {
			continue
		}
		partRows, err := r.db.QueryContext(ctx, `SELECT id FROM message_parts
			WHERE message_id=? AND type='thinking' AND progress_part_id IS NULL ORDER BY seq,id`, messageID)
		if err != nil {
			return plan, err
		}
		for partRows.Next() {
			var partID string
			if err := partRows.Scan(&partID); err != nil {
				partRows.Close()
				return plan, err
			}
			plan.PartIDs = append(plan.PartIDs, partID)
		}
		if err := partRows.Err(); err != nil {
			partRows.Close()
			return plan, err
		}
		partRows.Close()
		plan.Messages++
		plan.Parts += rawParts
		plan.Bytes += rawBytes
	}
	return plan, nil
}

func hashRawThinking(ctx context.Context, q taskQueryer, messageID string) (string, int64, int64, error) {
	rows, err := q.QueryContext(ctx, `SELECT content FROM message_parts
		WHERE message_id=? AND type='thinking' AND progress_part_id IS NULL ORDER BY seq,id`, messageID)
	if err != nil {
		return "", 0, 0, err
	}
	defer rows.Close()
	hash := sha256.New()
	var parts, bytes int64
	for rows.Next() {
		var content string
		if err := rows.Scan(&content); err != nil {
			return "", parts, bytes, err
		}
		_, _ = hash.Write([]byte(content))
		parts++
		bytes += int64(len(content))
	}
	if err := rows.Err(); err != nil {
		return "", parts, bytes, err
	}
	return hex.EncodeToString(hash.Sum(nil)), parts, bytes, nil
}

// PurgeRawThinkingBatch 按计划删除一批精确重复的 raw thinking 片段，并在删除事务内重新核验内容。
func (r *TrajectoryRepo) PurgeRawThinkingBatch(ctx context.Context, plan RawThinkingPurgePlan, limit int) (RawThinkingPurgeBatch, error) {
	result := RawThinkingPurgeBatch{Done: true}
	if len(plan.PartIDs) == 0 {
		return result, nil
	}
	if limit <= 0 {
		limit = 500
	}
	limit = min(limit, 500)
	ids := plan.PartIDs
	if len(ids) > limit {
		ids = ids[:limit]
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	idsByMessage := make(map[string][]string)
	for _, id := range ids {
		var messageID, partType, progressPartID string
		err := tx.QueryRowContext(ctx, `SELECT message_id,type,COALESCE(progress_part_id,'') FROM message_parts WHERE id=?`, id).Scan(&messageID, &partType, &progressPartID)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return result, err
		}
		if partType != PartThinking || progressPartID != "" {
			continue
		}
		idsByMessage[messageID] = append(idsByMessage[messageID], id)
	}
	messageIDs := make([]string, 0, len(idsByMessage))
	for messageID := range idsByMessage {
		messageIDs = append(messageIDs, messageID)
	}
	sort.Strings(messageIDs)
	for _, messageID := range messageIDs {
		rawHash, rawParts, _, err := hashRawThinking(ctx, tx, messageID)
		if err != nil {
			return result, err
		}
		orderedHash, err := hashMessagePartText(ctx, tx, `SELECT p.content FROM message_progress_parts pp
			JOIN message_parts p ON p.progress_part_id=pp.id AND p.message_id=pp.message_id AND p.type='thinking'
			WHERE pp.message_id=? ORDER BY pp.ordinal,p.seq,p.id`, messageID)
		if err != nil {
			return result, err
		}
		if rawParts == 0 || rawHash != orderedHash {
			continue
		}
		messagePartIDs := idsByMessage[messageID]
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(messagePartIDs)), ",")
		args := make([]any, 0, len(messagePartIDs))
		for _, id := range messagePartIDs {
			args = append(args, id)
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM message_parts
			WHERE id IN (`+placeholders+`) AND type='thinking' AND progress_part_id IS NULL`, args...)
		if err != nil {
			return result, err
		}
		deleted, err := res.RowsAffected()
		if err != nil {
			return result, err
		}
		result.DeletedParts += deleted
		if deleted > 0 {
			result.DeletedMessages++
		}
	}
	if err := tx.Commit(); err != nil {
		return result, err
	}
	result.Done = len(ids) == len(plan.PartIDs)
	return result, nil
}

// BackupDatabase 使用 SQLite 一致性备份，包含已提交 WAL，不直接复制主数据库文件。
func (db *DB) BackupDatabase(ctx context.Context, destination string) error {
	if strings.TrimSpace(destination) == "" {
		return fmt.Errorf("backup destination is required")
	}
	if _, err := db.SQL.ExecContext(ctx, `VACUUM INTO ?`, destination); err != nil {
		return fmt.Errorf("backup database: %w", err)
	}
	if err := os.Chmod(destination, 0o600); err != nil {
		return fmt.Errorf("secure database backup: %w", err)
	}
	return nil
}
