package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"
)

// ErrFinalizationConflict 表示同一 Run 的终态同步意图与当前执行事实不一致。
var ErrFinalizationConflict = errors.New("Run 终态同步意图冲突")

// RunFinalization 保存尚未提交的 Run 终态事实；记录存在即表示只应重试同步。
type RunFinalization struct {
	RunID, ConversationID string
	Input                 FinishRunInput
	FailureCode           RunFailureCode
	Attempts              int
	CreatedAt, UpdatedAt  time.Time
}

func durableFinalizationInput(input FinishRunInput) FinishRunInput {
	input.ProgressCommit = nil
	input.UsageMetricsRevision = nil
	return input
}

// SaveFinalization 在终态事务前保存可重试输入，不改变 Run、消息或任务的执行终态。
func (r *RunRepo) SaveFinalization(ctx context.Context, input FinishRunInput) error {
	if input.RunID == "" || input.ConversationID == "" || input.AssistantMessageID == "" {
		return ErrFinalizationConflict
	}
	data, err := json.Marshal(durableFinalizationInput(input))
	if err != nil {
		return fmt.Errorf("encode run finalization: %w", err)
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	run, err := getRunIn(ctx, tx, input.ConversationID, input.RunID)
	if err != nil {
		return err
	}
	if run.Status != RunPending && run.Status != RunRunning {
		return tx.Commit()
	}
	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx, `INSERT INTO run_finalizations
		(run_id,conversation_id,input_json,created_at,updated_at) VALUES (?,?,?,?,?)
		ON CONFLICT(run_id) DO UPDATE SET input_json=excluded.input_json,updated_at=excluded.updated_at`,
		input.RunID, input.ConversationID, string(data), now, now); err != nil {
		return fmt.Errorf("save run finalization: %w", err)
	}
	return tx.Commit()
}

// RecordFinalizationFailure 只更新安全失败分类和尝试次数，不保存底层错误原文。
func (r *RunRepo) RecordFinalizationFailure(ctx context.Context, conversationID, runID string, code RunFailureCode) error {
	if code == "" {
		code = RunFailureTerminalPersistence
	}
	_, err := r.db.ExecContext(ctx, `UPDATE run_finalizations SET failure_code=?,attempts=attempts+1,updated_at=?
		WHERE run_id=? AND conversation_id=?`, string(code), time.Now().UTC(), runID, conversationID)
	return err
}

// GetFinalization 返回指定会话和 Run 的待同步终态事实。
func (r *RunRepo) GetFinalization(ctx context.Context, conversationID, runID string) (*RunFinalization, error) {
	var finalization RunFinalization
	var data string
	err := r.db.QueryRowContext(ctx, `SELECT run_id,conversation_id,input_json,failure_code,attempts,created_at,updated_at
		FROM run_finalizations WHERE run_id=? AND conversation_id=?`, runID, conversationID).
		Scan(&finalization.RunID, &finalization.ConversationID, &data, &finalization.FailureCode, &finalization.Attempts, &finalization.CreatedAt, &finalization.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(data), &finalization.Input); err != nil {
		return nil, fmt.Errorf("decode run finalization: %w", err)
	}
	finalization.Input.RunID = finalization.RunID
	finalization.Input.ConversationID = finalization.ConversationID
	return &finalization, nil
}

// RetryFinalization 只重新提交已保存的 Run 终态，不创建 Run，也不调用模型、工具或 Hook。
func (r *RunRepo) RetryFinalization(ctx context.Context, conversationID, runID string, input *FinishRunInput) (bool, error) {
	finalization, err := r.GetFinalization(ctx, conversationID, runID)
	if errors.Is(err, ErrNotFound) {
		run, runErr := r.Get(ctx, runID)
		if runErr != nil {
			return false, runErr
		}
		if run.ConversationID != conversationID {
			return false, ErrNotFound
		}
		if run.Status != RunPending && run.Status != RunRunning {
			return false, nil
		}
		return false, ErrNotFound
	}
	if err != nil {
		return false, err
	}
	if input == nil {
		input = &finalization.Input
	} else {
		copy := durableFinalizationInput(*input)
		if copy.RunID != runID || copy.ConversationID != conversationID || copy.AssistantMessageID == "" {
			return false, ErrFinalizationConflict
		}
		if !sameFinalizationIntent(copy, finalization.Input) {
			return false, ErrFinalizationConflict
		}
		if err := r.SaveFinalization(ctx, copy); err != nil {
			return false, err
		}
		input = &copy
	}
	if err := r.Finish(ctx, *input); err != nil {
		code := RunFailureTerminalPersistence
		if errors.Is(err, ErrTaskConflict) {
			code = RunFailureTaskStateConflict
		}
		_ = r.RecordFinalizationFailure(ctx, conversationID, runID, code)
		return true, err
	}
	return true, nil
}

func sameFinalizationIntent(candidate, saved FinishRunInput) bool {
	return candidate.AssistantMessageID == saved.AssistantMessageID &&
		candidate.MessageStatus == saved.MessageStatus &&
		candidate.FailurePhase == saved.FailurePhase &&
		candidate.FailureReason == saved.FailureReason &&
		candidate.FailureCode == saved.FailureCode &&
		candidate.StopReason == saved.StopReason &&
		candidate.TaskCheckpointUnavailable == saved.TaskCheckpointUnavailable &&
		candidate.TaskScopeChanged == saved.TaskScopeChanged &&
		reflect.DeepEqual(candidate.FileConflicts, saved.FileConflicts) &&
		reflect.DeepEqual(candidate.Checkpoint, saved.Checkpoint) &&
		reflect.DeepEqual(candidate.ProgressTail, saved.ProgressTail) &&
		reflect.DeepEqual(candidate.ProjectContext, saved.ProjectContext)
}

func (r *RunRepo) pendingFinalizations(ctx context.Context) ([]RunFinalization, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT run_id,conversation_id FROM run_finalizations ORDER BY updated_at,run_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []RunFinalization
	for rows.Next() {
		var item RunFinalization
		if err := rows.Scan(&item.RunID, &item.ConversationID); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

func (r *RunRepo) finishWithRetry(ctx context.Context, input FinishRunInput) error {
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		err = r.finishOnce(ctx, input)
		if err == nil || !retryableFinalizationError(err) || ctx.Err() != nil {
			return err
		}
		timer := time.NewTimer(time.Duration(1<<attempt) * 25 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return err
}

func retryableFinalizationError(err error) bool {
	var coded interface{ Code() int }
	if !errors.As(err, &coded) {
		return false
	}
	switch coded.Code() & 0xff {
	case 5, 6: // SQLITE_BUSY / SQLITE_LOCKED
		return true
	default:
		return false
	}
}

func deleteRunFinalization(ctx context.Context, tx *sql.Tx, runID string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM run_finalizations WHERE run_id=?`, runID)
	return err
}
