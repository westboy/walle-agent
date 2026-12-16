package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

// TaskOperationCorrection 显式关联一次可信写前拒绝与后续成功写入。
type TaskOperationCorrection struct {
	RejectedOperationID       string
	RejectedResultRevision    int64
	ReplacementOperationID    string
	ReplacementResultRevision int64
}

// TaskFileEvidence 是引擎核验的主工作区文件版本，模型不能直接填入。
type TaskFileEvidence struct {
	OperationID     string
	ResultRevision  int64
	Path            string
	SHA256          string
	ConfirmedTarget bool
}

// TaskCompletionInput is the explicit completion candidate produced inside an admitted Run.
type TaskCompletionInput struct {
	Summary                string
	Evidence               string
	SupersededOperationIDs []string
	CorrectedOperations    []TaskOperationCorrection
	RequestID              string
	ExpectedRevision       int64
	Files                  []TaskFileEvidence
}

// TaskCompletion is durable evidence that the model explicitly declared the task complete.
type TaskCompletion struct {
	ID               string
	TaskID           string
	RunID            string
	Summary          string
	Evidence         string
	RequestID        string
	RequestDigest    string
	ExpectedRevision int64
	Files            []TaskFileEvidence
	CreatedAt        time.Time
}

// RecordCompletion validates and stores one explicit completion candidate for the active Run.
func (r *WorkItemRepo) RecordCompletion(ctx context.Context, conversationID, runID string, input TaskCompletionInput) (*TaskCompletion, error) {
	summary := strings.TrimSpace(input.Summary)
	evidence := strings.TrimSpace(input.Evidence)
	requestID := strings.TrimSpace(input.RequestID)
	if summary == "" || !validTaskEvidence(summary, 2000) || !validTaskEvidence(evidence, 4000) ||
		requestID == "" || !validTaskEvidence(requestID, 256) || len(input.CorrectedOperations) > 100 {
		return nil, ErrTaskConflict
	}
	input.Summary, input.Evidence, input.RequestID = summary, evidence, requestID
	requestDigest, err := taskCompletionRequestDigest(input)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrTaskConflict, err)
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	run, err := getRunIn(ctx, tx, conversationID, runID)
	if err != nil {
		return nil, err
	}
	linked := run.ConversationTaskID != ""
	task, err := ensureActiveTask(ctx, tx, run)
	if err != nil {
		return nil, err
	}
	if task.State == ConversationTaskNeedsReview {
		return nil, ErrTaskNeedsReview
	}
	existing, err := getTaskCompletion(ctx, tx, task.ID, runID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if existing != nil {
		if existing.RequestID != requestID || existing.RequestDigest != requestDigest {
			return nil, ErrTaskConflict
		}
		return existing, tx.Commit()
	}
	if linked && input.ExpectedRevision != task.Revision || !linked && input.ExpectedRevision != 0 {
		return nil, ErrTaskConflict
	}
	fileJSON, err := json.Marshal(input.Files)
	if err != nil || len(fileJSON) > 1<<20 {
		return nil, ErrTaskConflict
	}
	proofs := make(map[string]TaskFileEvidence, len(input.Files))
	for _, proof := range input.Files {
		if proof.OperationID == "" || proof.ResultRevision <= 0 || !filepath.IsLocal(filepath.FromSlash(proof.Path)) || len(proof.SHA256) != 64 {
			return nil, ErrTaskConflict
		}
		if _, err := hex.DecodeString(proof.SHA256); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrTaskConflict, err)
		}
		if _, ok := proofs[proof.OperationID]; ok {
			return nil, ErrTaskConflict
		}
		proofs[proof.OperationID] = proof
	}
	if err := validateCompletionFiles(ctx, tx, task, proofs); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if len(input.SupersededOperationIDs) != 0 || len(input.CorrectedOperations) != 0 {
		if evidence == "" || task.Source != ConversationTaskSourceChat && task.Source != ConversationTaskSourceLegacy {
			return nil, fmt.Errorf("需要在 evidence 中说明本次普通任务的替代操作和验证结果: %w", ErrTaskConflict)
		}
	}
	settled := make(map[string]bool, len(input.SupersededOperationIDs)+len(input.CorrectedOperations))
	for _, id := range input.SupersededOperationIDs {
		id = strings.TrimSpace(id)
		if id == "" || settled[id] {
			return nil, ErrTaskConflict
		}
		settled[id] = true
		if err := supersedeFailedOperation(ctx, tx, task, runID, id, evidence, now); err != nil {
			return nil, err
		}
	}
	for _, correction := range input.CorrectedOperations {
		rejectedID := strings.TrimSpace(correction.RejectedOperationID)
		replacementID := strings.TrimSpace(correction.ReplacementOperationID)
		if rejectedID == "" || replacementID == "" || rejectedID == replacementID || settled[rejectedID] || settled[replacementID] {
			return nil, ErrTaskConflict
		}
		settled[rejectedID], settled[replacementID] = true, true
		correction.RejectedOperationID, correction.ReplacementOperationID = rejectedID, replacementID
		proof, ok := proofs[replacementID]
		if !ok || !proof.ConfirmedTarget || proof.ResultRevision != correction.ReplacementResultRevision {
			return nil, fmt.Errorf("%w。替代目标缺少当前工作项的交付证据", ErrTaskConflict)
		}
		if err := correctFailedOperation(ctx, tx, task, runID, correction, proof, evidence, now); err != nil {
			return nil, err
		}
	}
	blocker, err := taskCompletionBlocker(ctx, tx, task)
	if err != nil {
		return nil, err
	}
	if blocker != "" {
		return nil, fmt.Errorf("%w。%s", ErrTaskConflict, blocker)
	}
	completion := &TaskCompletion{ID: uuid.NewString(), TaskID: task.ID, RunID: runID, Summary: summary, Evidence: evidence,
		RequestID: requestID, RequestDigest: requestDigest, ExpectedRevision: input.ExpectedRevision, Files: input.Files, CreatedAt: now}
	if _, err := tx.ExecContext(ctx, `INSERT INTO conversation_task_completions
		(id,task_id,run_id,summary,evidence,request_id,request_digest,expected_revision,file_evidence_json,created_at) VALUES (?,?,?,?,?,?,?,?,?,?)`, completion.ID, completion.TaskID, completion.RunID,
		completion.Summary, completion.Evidence, completion.RequestID, completion.RequestDigest, input.ExpectedRevision, string(fileJSON), completion.CreatedAt); err != nil {
		return nil, err
	}
	for _, pair := range input.CorrectedOperations {
		if _, err := tx.ExecContext(ctx, `INSERT INTO conversation_task_corrections
			(completion_id,rejected_id,rejected_revision,replacement_id,replacement_revision)
			VALUES(?,?,?,?,?)`, completion.ID, strings.TrimSpace(pair.RejectedOperationID), pair.RejectedResultRevision, strings.TrimSpace(pair.ReplacementOperationID), pair.ReplacementResultRevision); err != nil {
			return nil, err
		}
	}
	if err := bumpTaskRevision(ctx, tx, task, now); err != nil {
		return nil, err
	}
	if _, err := writeTaskCheckpoint(ctx, tx, task, runID, TaskCheckpointInput{
		Step: "completion_declared", Summary: summary,
	}, now); err != nil {
		return nil, err
	}
	return completion, tx.Commit()
}

// 回执必须对应同一任务在该修订下的最新写入。检查已验证目标集合，防止遗漏或混入其他任务的证据。
func validateCompletionFiles(ctx context.Context, tx *sql.Tx, task *ConversationTask, proofs map[string]TaskFileEvidence) error {
	ops, err := listTaskOperations(ctx, tx, task.ConversationID, task.ID)
	if err != nil {
		return err
	}
	latest := LatestTaskWrites(ops)
	matched := 0
	for path, op := range latest {
		proof, ok := proofs[op.ID]
		var receipt struct{ Path, SHA256 string }
		hasReceipt := json.Unmarshal([]byte(op.Evidence), &receipt) == nil && receipt.Path != ""
		// 旧版仅保存文字说明的回执没有可比较的文件指纹。
		if !ok && !hasReceipt {
			continue
		}
		if !ok || proof.Path != path || proof.ResultRevision != op.ResultRevision ||
			(!op.EvidenceStale && receipt.SHA256 != "" && receipt.SHA256 != proof.SHA256) {
			return ErrTaskConflict
		}
		matched++
	}
	if matched != len(proofs) {
		return ErrTaskConflict
	}
	return nil
}

func taskCompletionRequestDigest(input TaskCompletionInput) (string, error) {
	superseded := append([]string(nil), input.SupersededOperationIDs...)
	for i := range superseded {
		superseded[i] = strings.TrimSpace(superseded[i])
	}
	sort.Strings(superseded)
	corrections := append([]TaskOperationCorrection(nil), input.CorrectedOperations...)
	for i := range corrections {
		corrections[i].RejectedOperationID = strings.TrimSpace(corrections[i].RejectedOperationID)
		corrections[i].ReplacementOperationID = strings.TrimSpace(corrections[i].ReplacementOperationID)
	}
	sort.Slice(corrections, func(i, j int) bool {
		if corrections[i].RejectedOperationID != corrections[j].RejectedOperationID {
			return corrections[i].RejectedOperationID < corrections[j].RejectedOperationID
		}
		if corrections[i].ReplacementOperationID != corrections[j].ReplacementOperationID {
			return corrections[i].ReplacementOperationID < corrections[j].ReplacementOperationID
		}
		if corrections[i].RejectedResultRevision != corrections[j].RejectedResultRevision {
			return corrections[i].RejectedResultRevision < corrections[j].RejectedResultRevision
		}
		return corrections[i].ReplacementResultRevision < corrections[j].ReplacementResultRevision
	})
	files := append([]TaskFileEvidence(nil), input.Files...)
	sort.Slice(files, func(i, j int) bool { return files[i].OperationID < files[j].OperationID })
	payload, err := json.Marshal(struct {
		Summary                string
		Evidence               string
		SupersededOperationIDs []string
		CorrectedOperations    []TaskOperationCorrection
		ExpectedRevision       int64
		Files                  []TaskFileEvidence
	}{input.Summary, input.Evidence, superseded, corrections, input.ExpectedRevision, files})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:]), nil
}

// 只结算明确指定且已有后续成功回执的失败操作。保留原始回执，随完成证据一起提交或回滚。
func supersedeFailedOperation(ctx context.Context, tx *sql.Tx, task *ConversationTask, runID, id, evidence string, now time.Time) error {
	var fileWrite bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversation_task_operations
		WHERE id=? AND task_id=? AND tool_name='file_write' AND status='failed' AND not_started=1 AND target_path<>''
		AND accepted_failure=0 AND superseded=0 AND conflict_version=''
		AND EXISTS (SELECT 1 FROM conversation_task_operations later WHERE later.task_id=conversation_task_operations.task_id
			AND later.tool_name='file_write' AND later.status='succeeded' AND later.evidence_stale=0
			AND later.target_path=conversation_task_operations.target_path
			AND COALESCE(later.work_item_id,'')=COALESCE(conversation_task_operations.work_item_id,'')
			AND EXISTS (SELECT 1 FROM conversation_task_operation_resolutions later_result
				WHERE later_result.operation_id=later.id AND later_result.decision='succeeded'
				AND later_result.task_revision > (SELECT MAX(failed_result.task_revision) FROM conversation_task_operation_resolutions failed_result
					WHERE failed_result.operation_id=conversation_task_operations.id AND failed_result.decision='failed')
				AND NOT EXISTS (SELECT 1 FROM conversation_task_operations newer
					JOIN conversation_task_operation_resolutions newer_result ON newer_result.operation_id=newer.id AND newer_result.decision='succeeded'
					WHERE newer.task_id=later.task_id AND newer.tool_name='file_write' AND newer.status='succeeded'
					AND newer.target_path=later.target_path AND newer_result.task_revision>later_result.task_revision))))`, id, task.ID).Scan(&fileWrite); err != nil {
		return err
	}
	if fileWrite {
		res, err := tx.ExecContext(ctx, `UPDATE conversation_task_operations SET superseded=1,updated_at=?
			WHERE id=? AND task_id=? AND tool_name='file_write' AND status='failed' AND not_started=1`, now, id, task.ID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("检查文件拒绝替代结果: %w", err)
		}
		if n != 1 {
			return fmt.Errorf("%w。只能替代已有同工作项同路径后续成功回执的文件写前拒绝", ErrTaskConflict)
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO conversation_task_operation_resolutions
			(operation_id,task_revision,decision,evidence,run_id,attempt_id,created_at) VALUES (?,?,?,?,?,?,?)`,
			id, task.Revision+1, TaskOperationSuperseded, "TaskComplete: "+evidence, runID, "", now)
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE conversation_task_operations AS failed
		SET superseded=1, updated_at=? WHERE id=? AND task_id=? AND tool_name='shell_exec'
		AND status='failed' AND accepted_failure=0 AND superseded=0
		AND EXISTS (SELECT 1 FROM conversation_task_operations later WHERE later.task_id=failed.task_id
			AND later.tool_name='shell_exec' AND later.status='succeeded' AND later.rowid>failed.rowid)`, now, id, task.ID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("检查命令替代结果: %w", err)
	}
	if n != 1 {
		return fmt.Errorf("%w。只能替代当前任务中已有后续成功命令回执的失败命令", ErrTaskConflict)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO conversation_task_operation_resolutions
		(operation_id,task_revision,decision,evidence,run_id,attempt_id,created_at) VALUES (?,?,?,?,?,?,?)`,
		id, task.Revision+1, TaskOperationSuperseded, "TaskComplete: "+evidence, runID, "", now)
	return err
}

func correctFailedOperation(ctx context.Context, tx *sql.Tx, task *ConversationTask, runID string, correction TaskOperationCorrection, proof TaskFileEvidence, evidence string, now time.Time) error {
	load := func(id string) (*TaskOperation, error) {
		return scanTaskOperation(tx.QueryRowContext(ctx, `SELECT `+taskOperationColumns+taskOperationJoin+`
			WHERE t.conversation_id=? AND t.id=? AND o.id=?`, task.ConversationID, task.ID, id))
	}
	rejected, err := load(correction.RejectedOperationID)
	if err != nil {
		return err
	}
	replacement, err := load(correction.ReplacementOperationID)
	if err != nil {
		return err
	}
	if rejected.ToolName != "file_write" || replacement.ToolName != "file_write" ||
		rejected.WorkItemID == "" || rejected.WorkItemID != replacement.WorkItemID || rejected.Scope != replacement.Scope ||
		rejected.Status != TaskOperationFailed || !rejected.NotStarted || rejected.AcceptedFailure || rejected.Superseded || rejected.TargetPath == "" || rejected.ConflictVersion != "" ||
		replacement.Status != TaskOperationSucceeded || replacement.EvidenceStale || replacement.TargetPath == "" || replacement.TargetPath != proof.Path || replacement.TargetPath == rejected.TargetPath ||
		correction.RejectedResultRevision <= 0 || correction.ReplacementResultRevision <= correction.RejectedResultRevision ||
		rejected.ResultRevision != correction.RejectedResultRevision || replacement.ResultRevision != correction.ReplacementResultRevision {
		return fmt.Errorf("%w。correctedOperations 必须关联同一非空工作项下的可信写前拒绝和更晚的成功写入", ErrTaskConflict)
	}
	var rejectedDecision, replacementDecision string
	if err := tx.QueryRowContext(ctx, `SELECT decision FROM conversation_task_operation_resolutions
		WHERE operation_id=? ORDER BY task_revision DESC,created_at DESC LIMIT 1`, rejected.ID).Scan(&rejectedDecision); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, `SELECT decision FROM conversation_task_operation_resolutions
		WHERE operation_id=? ORDER BY task_revision DESC,created_at DESC LIMIT 1`, replacement.ID).Scan(&replacementDecision); err != nil {
		return err
	}
	if rejectedDecision != string(TaskOperationFailed) || replacementDecision != string(TaskOperationSucceeded) {
		return fmt.Errorf("%w。correctedOperations 引用的结果修订不是最新结果", ErrTaskConflict)
	}
	var newer bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversation_task_operations newer
		JOIN conversation_task_operation_resolutions newer_result ON newer_result.operation_id=newer.id AND newer_result.decision='succeeded'
		WHERE newer.task_id=? AND newer.tool_name='file_write' AND newer.status='succeeded' AND newer.target_path=?
		AND newer_result.task_revision>?)`, task.ID, replacement.TargetPath, replacement.ResultRevision).Scan(&newer); err != nil {
		return err
	}
	if newer {
		return fmt.Errorf("%w。替代写入之后已有更新的目标结果，不能回退到旧回执", ErrTaskConflict)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE conversation_task_operations SET superseded=1,updated_at=? WHERE id=? AND task_id=?`,
		now, rejected.ID, task.ID); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO conversation_task_operation_resolutions
		(operation_id,task_revision,decision,evidence,run_id,attempt_id,created_at) VALUES (?,?,?,?,?,?,?)`,
		rejected.ID, task.Revision+1, "corrected", "TaskComplete: "+evidence, runID, rejected.AttemptID, now)
	return err
}

// GetCompletion returns the explicit completion candidate for one task and Run.
func (r *ConversationTaskRepo) GetCompletion(ctx context.Context, conversationID, taskID, runID string) (*TaskCompletion, error) {
	if _, err := r.Get(ctx, conversationID, taskID); err != nil {
		return nil, err
	}
	return getTaskCompletion(ctx, r.db, taskID, runID)
}

func getTaskCompletion(ctx context.Context, q taskQueryer, taskID, runID string) (*TaskCompletion, error) {
	var completion TaskCompletion
	var files string
	err := q.QueryRowContext(ctx, `SELECT id,task_id,run_id,summary,evidence,request_id,request_digest,expected_revision,file_evidence_json,created_at
		FROM conversation_task_completions WHERE task_id = ? AND run_id = ?`, taskID, runID).
		Scan(&completion.ID, &completion.TaskID, &completion.RunID, &completion.Summary, &completion.Evidence, &completion.RequestID, &completion.RequestDigest, &completion.ExpectedRevision, &files, &completion.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(files), &completion.Files); err != nil {
		return nil, fmt.Errorf("读取交付版本: %w", err)
	}
	return &completion, nil
}
