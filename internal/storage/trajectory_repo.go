package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// RunEvent 轨迹事件（append-only，只插不删不改）。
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
