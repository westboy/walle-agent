package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// RunEvent 轨迹事件（append-only，保留期与显式维护清理除外）。
type RunEvent struct {
	ID        string
	RunID     string
	Seq       int64
	Type      string
	Payload   json.RawMessage
	CreatedAt time.Time
}

// TrajectoryRepo 轨迹数据访问。
type TrajectoryRepo struct{ db *sql.DB }

// NewTrajectoryRepo 创建轨迹 repo。
func NewTrajectoryRepo(db *DB) *TrajectoryRepo { return &TrajectoryRepo{db: db.SQL} }

// Append 写入一条轨迹事件。
func (r *TrajectoryRepo) Append(ctx context.Context, e *RunEvent) error {
	if e.ID == "" {
		e.ID = uuid.NewString()
	}
	if e.CreatedAt.IsZero() {
		e.CreatedAt = time.Now().UTC()
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO run_events (id, run_id, seq, type, payload_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`, e.ID, e.RunID, e.Seq, e.Type, string(e.Payload), e.CreatedAt)
	if err != nil {
		return fmt.Errorf("append run event: %w", err)
	}
	return nil
}

// ListByRun 按 RunID 回放全部事件（seq 升序）。
func (r *TrajectoryRepo) ListByRun(ctx context.Context, runID string) ([]RunEvent, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, run_id, seq, type, payload_json, created_at
		FROM run_events WHERE run_id = ? ORDER BY seq ASC`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RunEvent
	for rows.Next() {
		var e RunEvent
		var payload string
		if err := rows.Scan(&e.ID, &e.RunID, &e.Seq, &e.Type, &payload, &e.CreatedAt); err != nil {
			return nil, err
		}
		e.Payload = json.RawMessage(payload)
		out = append(out, e)
	}
	return out, rows.Err()
}

// SubagentEvent 只投影子任务列表需要的安全字段，避免把完整诊断轨迹传到前端。
type SubagentEvent struct {
	RunID               string
	Type                string
	ChildRunID          string
	ChildConversationID string
	Brief               string
	Status              string
	Summary             string
	FailureCode         string
	ProgressBatchID     string
	ProgressCallID      string
	BatchIndex          *int
}

// ListSubagentEvents 一次读取多个父 Run 的子任务展示事件，并过滤无关诊断内容。
func (r *TrajectoryRepo) ListSubagentEvents(ctx context.Context, runIDs []string) ([]SubagentEvent, error) {
	if len(runIDs) == 0 {
		return nil, nil
	}
	encoded, err := json.Marshal(runIDs)
	if err != nil {
		return nil, err
	}
	rows, err := r.db.QueryContext(ctx, `WITH scoped AS (
		SELECT run_id, seq, created_at, id, type,
			CASE WHEN json_valid(payload_json) THEN payload_json ELSE '{}' END AS payload
		FROM run_events
		WHERE run_id IN (SELECT value FROM json_each(?))
			AND type IN ('subagent_start', 'subagent_end')
	)
	SELECT run_id, type,
		COALESCE(CAST(json_extract(payload, '$.childRunId') AS TEXT), ''),
		COALESCE(CAST(json_extract(payload, '$.childConversationId') AS TEXT), ''),
		SUBSTR(COALESCE(CAST(json_extract(payload, '$.brief') AS TEXT), ''), 1, 1000),
		COALESCE(CAST(json_extract(payload, '$.status') AS TEXT), ''),
		SUBSTR(COALESCE(CAST(json_extract(payload, '$.summary') AS TEXT), ''), 1, 4000),
		COALESCE(CAST(json_extract(payload, '$.failureCode') AS TEXT), ''),
		COALESCE(CAST(json_extract(payload, '$.progressBatchId') AS TEXT), ''),
		COALESCE(CAST(json_extract(payload, '$.progressCallId') AS TEXT), ''),
		CASE WHEN json_type(payload, '$.batchIndex') = 'integer' AND json_extract(payload, '$.batchIndex') >= 0
			THEN json_extract(payload, '$.batchIndex') END
	FROM scoped ORDER BY run_id ASC, seq ASC, created_at ASC, id ASC`, string(encoded))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SubagentEvent
	for rows.Next() {
		var event SubagentEvent
		var batchIndex sql.NullInt64
		if err := rows.Scan(&event.RunID, &event.Type, &event.ChildRunID, &event.ChildConversationID,
			&event.Brief, &event.Status, &event.Summary, &event.FailureCode, &event.ProgressBatchID,
			&event.ProgressCallID, &batchIndex); err != nil {
			return nil, err
		}
		if batchIndex.Valid {
			value := int(batchIndex.Int64)
			event.BatchIndex = &value
		}
		if event.ChildRunID == "" {
			continue
		}
		out = append(out, event)
	}
	return out, rows.Err()
}

// ToolDiagnosticEvent 是展开工具批次时读取的有限详情。
type ToolDiagnosticEvent struct {
	CallID string
	Type   string
	Input  string
	Output string
	Error  string
}

// ListToolDetails 只读取属于指定 Run 和明确关联调用的最新工具事件。
func (r *TrajectoryRepo) ListToolDetails(ctx context.Context, runID string, callIDs []string) ([]ToolDiagnosticEvent, error) {
	if len(callIDs) == 0 {
		return nil, nil
	}
	keys, err := json.Marshal(callIDs)
	if err != nil {
		return nil, err
	}
	rows, err := r.db.QueryContext(ctx, `WITH scoped AS (
		SELECT seq, id, type, CASE WHEN json_valid(payload_json) THEN payload_json ELSE '{}' END AS payload
		FROM run_events WHERE run_id = ? AND type IN ('tool_call', 'tool_result')
	), selected AS (
		SELECT type, payload,
			COALESCE(NULLIF(json_extract(payload, '$.internalCallId'), ''), json_extract(payload, '$.toolCallId')) AS call_id,
			ROW_NUMBER() OVER (PARTITION BY COALESCE(NULLIF(json_extract(payload, '$.internalCallId'), ''), json_extract(payload, '$.toolCallId')), type ORDER BY seq DESC, id DESC) AS latest
		FROM scoped WHERE COALESCE(NULLIF(json_extract(payload, '$.internalCallId'), ''), json_extract(payload, '$.toolCallId')) IN (SELECT value FROM json_each(?))
	)
	SELECT call_id, type,
		SUBSTR(COALESCE(CAST(json_extract(payload, '$.input') AS TEXT), ''), 1, 2048),
		SUBSTR(COALESCE(CAST(json_extract(payload, '$.output') AS TEXT), ''), 1, 4096),
		SUBSTR(COALESCE(CAST(json_extract(payload, '$.error') AS TEXT), ''), 1, 1024)
	FROM selected WHERE latest = 1`, runID, string(keys))
	if err != nil {
		return nil, fmt.Errorf("list batch tool diagnostics: %w", err)
	}
	defer rows.Close()
	var details []ToolDiagnosticEvent
	for rows.Next() {
		var entry ToolDiagnosticEvent
		if err := rows.Scan(&entry.CallID, &entry.Type, &entry.Input, &entry.Output, &entry.Error); err != nil {
			return nil, err
		}
		details = append(details, entry)
	}
	return details, rows.Err()
}

// RunIDs 返回近期有轨迹的 RunID 列表（轨迹视图入口，最新在前）。
func (r *TrajectoryRepo) RunIDs(ctx context.Context, limit int) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT run_id, MAX(created_at) AS latest
		FROM run_events GROUP BY run_id ORDER BY latest DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id, latest string
		if err := rows.Scan(&id, &latest); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// PurgeOlderThan 清理保留期之前的轨迹，返回删除行数。
func (r *TrajectoryRepo) PurgeOlderThan(ctx context.Context, days int) (int64, error) {
	cutoff := time.Now().UTC().AddDate(0, 0, -days)
	res, err := r.db.ExecContext(ctx, `DELETE FROM run_events WHERE created_at < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// PurgeBatchResult 描述一批保留期清理的已提交结果。
type PurgeBatchResult struct {
	Deleted int64
	HasMore bool
}

// PurgeOlderThanBatch 每批最多删除 500 条过期轨迹，超时不会回滚已提交批次。
func (r *TrajectoryRepo) PurgeOlderThanBatch(ctx context.Context, days, limit int) (PurgeBatchResult, error) {
	result := PurgeBatchResult{}
	if days <= 0 {
		return result, fmt.Errorf("trajectory retention days must be positive")
	}
	if limit <= 0 {
		limit = 500
	}
	limit = min(limit, 500)
	cutoff := time.Now().UTC().AddDate(0, 0, -days)
	res, err := r.db.ExecContext(ctx, `DELETE FROM run_events
		WHERE id IN (
			SELECT id FROM run_events
			WHERE created_at < ?
			ORDER BY created_at,id
			LIMIT ?
		)`, cutoff, limit)
	if err != nil {
		return result, err
	}
	result.Deleted, err = res.RowsAffected()
	if err != nil {
		return result, err
	}
	err = r.db.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM run_events WHERE created_at < ?
	)`, cutoff).Scan(&result.HasMore)
	return result, err
}
