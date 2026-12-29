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
	// ReadVerified 表示该交付指纹是在最后一次写入之后经 file_read 观察并与磁盘核实所得，
	// 仅由服务端 captureDelivery 写入并持久化在 files JSON 中，模型参数无法指定。
	ReadVerified bool
}

// TaskCompletionInput is the explicit completion candidate produced inside an admitted Run.
type TaskCompletionInput struct {
	Summary                     string
	Evidence                    string
	SupersededOperationIDs      []string
	CorrectedOperations         []TaskOperationCorrection
	AcceptedFailureOperationIDs []string
	RequestID                   string
	ExpectedRevision            int64
	Files                       []TaskFileEvidence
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
		requestID == "" || !validTaskEvidence(requestID, 256) || len(input.CorrectedOperations) > 100 || len(input.AcceptedFailureOperationIDs) > 100 {
		return nil, ErrTaskConflict
	}
	input.Summary, input.Evidence, input.RequestID = summary, evidence, requestID
	requestDigest, err := taskCompletionRequestDigest(input)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrTaskConflict, err)
	}
	var completion *TaskCompletion
	err = retryTransientSQLiteWrite(ctx, func() error {
		var err error
		completion, err = r.recordCompletionOnce(ctx, conversationID, runID, input, requestDigest)
		return err
	})
	if err != nil {
		return nil, err
	}
	return completion, nil
}

func (r *WorkItemRepo) recordCompletionOnce(ctx context.Context, conversationID, runID string, input TaskCompletionInput, requestDigest string) (*TaskCompletion, error) {
	summary := input.Summary
	evidence := input.Evidence
	requestID := input.RequestID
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
	if len(input.SupersededOperationIDs) != 0 || len(input.CorrectedOperations) != 0 || len(input.AcceptedFailureOperationIDs) != 0 {
		if evidence == "" || task.Source != ConversationTaskSourceChat && task.Source != ConversationTaskSourceLegacy {
			return nil, fmt.Errorf("需要在 evidence 中说明本次普通任务的替代操作和验证结果: %w", ErrTaskConflict)
		}
	}
	settled := make(map[string]bool, len(input.SupersededOperationIDs)+len(input.CorrectedOperations)+len(input.AcceptedFailureOperationIDs))
	for _, id := range input.SupersededOperationIDs {
		id = strings.TrimSpace(id)
		if id == "" || settled[id] {
			return nil, ErrTaskConflict
		}
		settled[id] = true
		if err := supersedeFailedOperation(ctx, tx, r.taskPolicy, task, runID, id, evidence, now); err != nil {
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
		if err := correctFailedOperation(ctx, tx, r.taskPolicy, task, runID, correction, proof, evidence, now); err != nil {
			return nil, err
		}
	}
	for _, id := range input.AcceptedFailureOperationIDs {
		id = strings.TrimSpace(id)
		if id == "" || settled[id] {
			return nil, ErrTaskConflict
		}
		settled[id] = true
		if err := acceptFailedOperation(ctx, tx, r.taskPolicy, task, runID, id, evidence, now); err != nil {
			return nil, err
		}
	}
	blocker, err := taskCompletionBlocker(ctx, tx, r.taskPolicy, task)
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
			(!op.EvidenceStale && receipt.SHA256 != "" && receipt.SHA256 != proof.SHA256 && !proof.ReadVerified) {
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
	accepted := append([]string(nil), input.AcceptedFailureOperationIDs...)
	for i := range accepted {
		accepted[i] = strings.TrimSpace(accepted[i])
	}
	sort.Strings(accepted)
	files := append([]TaskFileEvidence(nil), input.Files...)
	sort.Slice(files, func(i, j int) bool { return files[i].OperationID < files[j].OperationID })
	payload, err := json.Marshal(struct {
		Summary                     string
		Evidence                    string
		SupersededOperationIDs      []string
		CorrectedOperations         []TaskOperationCorrection
		AcceptedFailureOperationIDs []string
		ExpectedRevision            int64
		Files                       []TaskFileEvidence
	}{input.Summary, input.Evidence, superseded, corrections, accepted, input.ExpectedRevision, files})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:]), nil
}

func validateExplicitSettlementPolicy(ctx context.Context, tx *sql.Tx, policy TaskPolicy, task *ConversationTask, request TaskSettlementRequest) error {
	if policy.Settlement == nil {
		return ErrTaskPolicyRequired
	}
	facts, err := loadTaskSettlementFacts(ctx, tx, task, request)
	if err != nil {
		return err
	}
	if decision := policy.Settlement(facts); !decision.Allowed {
		return fmt.Errorf("%w。操作结算证据不足或与当前任务归属不一致", ErrTaskConflict)
	}
	return nil
}

// acceptFailedOperation 仅允许模型接受可证明未执行的 file_write 写前拒绝，并保留原失败回执。
func acceptFailedOperation(ctx context.Context, tx *sql.Tx, policy TaskPolicy, task *ConversationTask, runID, id, evidence string, now time.Time) error {
	if policy.Settlement == nil {
		return ErrTaskPolicyRequired
	}
	facts, err := loadTaskSettlementFacts(ctx, tx, task, TaskSettlementRequest{Kind: TaskSettlementAcceptFailure, RejectedOperationID: id})
	if err != nil {
		return err
	}
	decision := policy.Settlement(facts)
	if !decision.Allowed {
		return fmt.Errorf("%w。只能接受可证明未执行且不在写冲突范围内的 file_write 写前拒绝", ErrTaskConflict)
	}
	result, err := tx.ExecContext(ctx, `UPDATE conversation_task_operations SET accepted_failure=1,updated_at=? WHERE id=? AND task_id=? AND accepted_failure=0 AND superseded=0`, now, id, task.ID)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return ErrTaskConflict
	}
	if err := bumpTaskRevision(ctx, tx, task, now); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO conversation_task_operation_resolutions
		(operation_id,task_revision,decision,evidence,run_id,attempt_id,created_at) VALUES (?,?,?,?,?,?,?)`,
		id, task.Revision, TaskOperationAcceptedFailure, "TaskComplete: "+evidence, runID, "", now)
	return err
}

// 只结算明确指定且已有后续成功回执的失败操作。保留原始回执，随完成证据一起提交或回滚。
func supersedeFailedOperation(ctx context.Context, tx *sql.Tx, policy TaskPolicy, task *ConversationTask, runID, id, evidence string, now time.Time) error {
	var autoSettled bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversation_task_operation_supersessions s
		JOIN conversation_task_operations rejected ON rejected.id=s.rejected_operation_id
		JOIN conversation_task_operations replacement ON replacement.id=s.replacement_operation_id
		WHERE s.rejected_operation_id=? AND rejected.task_id=? AND rejected.superseded=1 AND rejected.accepted_failure=0
		AND replacement.task_id=rejected.task_id AND replacement.status='succeeded')`, id, task.ID).Scan(&autoSettled); err != nil {
		return err
	}
	if autoSettled {
		return nil
	}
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
		if err := validateExplicitSettlementPolicy(ctx, tx, policy, task, TaskSettlementRequest{Kind: TaskSettlementExplicitSupersede, RejectedOperationID: id}); err != nil {
			return err
		}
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
	if err := validateExplicitSettlementPolicy(ctx, tx, policy, task, TaskSettlementRequest{Kind: TaskSettlementExplicitSupersede, RejectedOperationID: id}); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE conversation_task_operations AS failed
		SET superseded=1, updated_at=? WHERE id=? AND task_id=? AND tool_name='shell_exec'
		AND status='failed' AND accepted_failure=0 AND superseded=0`, now, id, task.ID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("检查命令替代结果: %w", err)
	}
	if n != 1 {
		return fmt.Errorf("%w。只能替代当前任务中已有同键、同工作项、同范围后续成功回执的失败命令", ErrTaskConflict)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO conversation_task_operation_resolutions
		(operation_id,task_revision,decision,evidence,run_id,attempt_id,created_at) VALUES (?,?,?,?,?,?,?)`,
		id, task.Revision+1, TaskOperationSuperseded, "TaskComplete: "+evidence, runID, "", now)
	return err
}

func correctFailedOperation(ctx context.Context, tx *sql.Tx, policy TaskPolicy, task *ConversationTask, runID string, correction TaskOperationCorrection, proof TaskFileEvidence, evidence string, now time.Time) error {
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
	if err := validateExplicitSettlementPolicy(ctx, tx, policy, task, TaskSettlementRequest{
		Kind: TaskSettlementCorrect, RejectedOperationID: rejected.ID, RejectedResultRevision: correction.RejectedResultRevision,
		ReplacementOperationID: replacement.ID, ReplacementResultRevision: correction.ReplacementResultRevision,
	}); err != nil {
		return err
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

func operationEvidenceNoOp(operation TaskOperation) bool {
	var evidence struct {
		NoOp bool `json:"noOp"`
	}
	return json.Unmarshal([]byte(operation.Evidence), &evidence) == nil && evidence.NoOp
}

// settleAutomaticSupersessions 在成功回执事务内按统一政策结算同路径写前拒绝，批量只递增一次任务修订。
func settleAutomaticSupersessions(ctx context.Context, tx *sql.Tx, policy TaskPolicy, task *ConversationTask, replacement TaskOperation, now time.Time) (bool, error) {
	if policy.Settlement == nil {
		return false, nil
	}
	if task.Source != ConversationTaskSourceChat && task.Source != ConversationTaskSourceLegacy {
		return false, nil
	}
	// 写锁内先做精确候选存在性预检：过滤条件与下方遍历完全一致，无候选失败时跳过三次全任务事实加载，缩短写锁持有时间。
	var hasCandidates bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversation_task_operations
		WHERE task_id=? AND id<>? AND tool_name IN ('file_write','shell_exec') AND status='failed'
		AND accepted_failure=0 AND superseded=0)`, task.ID, replacement.ID).Scan(&hasCandidates); err != nil {
		return false, err
	}
	if !hasCandidates {
		return false, nil
	}
	facts, err := loadTaskSettlementFacts(ctx, tx, task, TaskSettlementRequest{})
	if err != nil {
		return false, err
	}
	var rejectedIDs []string
	rejectionReasons := make(map[string]string)
	for _, candidate := range facts.Operations {
		if candidate.ID == replacement.ID || candidate.ToolName != "file_write" && candidate.ToolName != "shell_exec" ||
			candidate.Status != TaskOperationFailed || candidate.AcceptedFailure || candidate.Superseded {
			continue
		}
		decision := policy.Settlement(storageTaskSettlementFactsWithRequest(facts, TaskSettlementRequest{
			Kind: TaskSettlementAutoSupersede, RejectedOperationID: candidate.ID, ReplacementOperationID: replacement.ID,
		}))
		if decision.Allowed {
			rejectedIDs = append(rejectedIDs, candidate.ID)
			rejectionReasons[candidate.ID] = "same_path_success"
			if candidate.ToolName == "shell_exec" {
				rejectionReasons[candidate.ID] = "same_key_success"
			}
			if candidate.ConflictVersion != "" {
				rejectionReasons[candidate.ID] = "same_path_rebase"
				if operationEvidenceNoOp(replacement) {
					rejectionReasons[candidate.ID] = "content_already_present"
				}
			}
		}
	}
	if len(rejectedIDs) == 0 {
		return false, nil
	}
	for _, id := range rejectedIDs {
		result, err := tx.ExecContext(ctx, `UPDATE conversation_task_operations SET superseded=1,updated_at=? WHERE id=? AND task_id=? AND superseded=0 AND accepted_failure=0`, now, id, task.ID)
		if err != nil {
			return false, err
		}
		if n, err := result.RowsAffected(); err != nil {
			return false, err
		} else if n != 1 {
			return false, ErrTaskConflict
		}
	}
	if err := bumpTaskRevision(ctx, tx, task, now); err != nil {
		return false, err
	}
	for _, id := range rejectedIDs {
		reason := rejectionReasons[id]
		if _, err := tx.ExecContext(ctx, `INSERT INTO conversation_task_operation_resolutions
			(operation_id,task_revision,decision,evidence,run_id,attempt_id,created_at) VALUES (?,?,?,?,?,?,?)`,
			id, task.Revision, TaskOperationSuperseded, "auto_supersede: "+reason, replacement.RunID, replacement.AttemptID, now); err != nil {
			return false, err
		}
		var rejectedRevision int64
		if err := tx.QueryRowContext(ctx, `SELECT MAX(task_revision) FROM conversation_task_operation_resolutions WHERE operation_id=? AND decision='failed'`, id).Scan(&rejectedRevision); err != nil {
			return false, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO conversation_task_operation_supersessions
			(rejected_operation_id,rejected_result_revision,replacement_operation_id,replacement_result_revision,task_revision,reason_code)
			VALUES (?,?,?,?,?,?)`, id, rejectedRevision, replacement.ID, replacement.ResultRevision, task.Revision, reason); err != nil {
			return false, err
		}
	}
	return true, nil
}

// TaskRecoveryReport 汇总启动恢复的安全计数，不包含任务正文、路径或工具参数。
type TaskRecoveryReport struct {
	RecoveredTasks                  int64
	SupersessionCandidates          int
	SupersessionEligible            int
	SupersessionSettled             int
	SupersessionRevisionOrderSkip   int
	SupersessionLegacyUnverifiable  int
	SupersessionSuccessUnverifiable int
	SupersessionFactLoads           int
	SupersessionErrors              int
	SupersessionDuration            time.Duration
}

type supersessionRecoveryCandidate struct {
	operationID string
	taskID      string
}

// supersessionRecoveryCandidatesSQL 只枚举旧查询可能发现的候选，并在同一条查询中计算必要条件的快照。
// 这样既保留 candidate/skip 计数，又不会为了统计原因再次扫描任务事实。
const supersessionRecoveryCandidatesSQL = `
WITH successes AS (
	SELECT o.id,o.task_id,o.work_item_id,o.target_path,o.scope,o.run_id,o.attempt_id,
		COALESCE((SELECT MAX(r.task_revision) FROM conversation_task_operation_resolutions r WHERE r.operation_id=o.id),0) AS result_revision
	FROM conversation_task_operations o
	JOIN conversation_tasks t ON t.id=o.task_id
	WHERE o.tool_name='file_write' AND o.status='succeeded' AND o.evidence_stale=0
		AND o.work_item_id<>'' AND o.target_path<>''
		AND t.source IN ('chat','legacy')
		AND t.workspace_path<>'' AND t.workspace_identity<>''
		AND o.scope=t.workspace_path
)
SELECT s.id,s.task_id,
	EXISTS (
		SELECT 1 FROM conversation_task_operation_resolutions sr
		JOIN conversation_task_attempts a ON a.id=COALESCE(NULLIF(sr.attempt_id,''),s.attempt_id)
		JOIN runs r ON r.id=a.run_id
		WHERE sr.operation_id=s.id AND sr.decision='succeeded' AND sr.task_revision=s.result_revision
			AND sr.task_revision>0 AND a.operation_id=s.id AND a.run_id=s.run_id
			AND r.workspace_identity=t.workspace_identity AND a.task_revision>0
	) AS success_verifiable,
	EXISTS (
		SELECT 1 FROM conversation_task_operations f
		JOIN conversation_task_operation_resolutions fr ON fr.operation_id=f.id
		WHERE f.task_id=s.task_id AND f.tool_name='file_write' AND f.status='failed'
			AND f.not_started=1 AND f.accepted_failure=0 AND f.superseded=0 AND f.conflict_version=''
			AND f.evidence_stale=0 AND f.work_item_id<>'' AND f.work_item_id=s.work_item_id
			AND f.target_path<>'' AND lower(f.target_path)=lower(s.target_path)
			AND f.scope=t.workspace_path AND fr.decision='failed'
			AND fr.task_revision=(SELECT MAX(y.task_revision) FROM conversation_task_operation_resolutions y WHERE y.operation_id=f.id)
			AND fr.task_revision>0 AND fr.task_revision<s.result_revision
	) AS has_ordered_failure,
	EXISTS (
		SELECT 1 FROM conversation_task_operations f
		JOIN conversation_task_operation_resolutions fr ON fr.operation_id=f.id
		JOIN conversation_task_attempts a ON a.id=COALESCE(NULLIF(fr.attempt_id,''),f.attempt_id)
		JOIN runs r ON r.id=a.run_id
		WHERE f.task_id=s.task_id AND f.tool_name='file_write' AND f.status='failed'
			AND f.not_started=1 AND f.accepted_failure=0 AND f.superseded=0 AND f.conflict_version=''
			AND f.evidence_stale=0 AND f.work_item_id<>'' AND f.work_item_id=s.work_item_id
			AND f.target_path<>'' AND lower(f.target_path)=lower(s.target_path)
			AND f.scope=t.workspace_path AND fr.decision='failed'
			AND fr.task_revision=(SELECT MAX(y.task_revision) FROM conversation_task_operation_resolutions y WHERE y.operation_id=f.id)
			AND fr.task_revision>0 AND fr.task_revision<s.result_revision
			AND a.operation_id=f.id AND a.run_id=f.run_id
			AND r.workspace_identity=t.workspace_identity AND a.task_revision>0
	) AS has_verifiable_failure
FROM successes s
JOIN conversation_tasks t ON t.id=s.task_id
WHERE EXISTS (
	SELECT 1 FROM conversation_task_operations f
	WHERE f.task_id=s.task_id AND f.tool_name='file_write' AND f.status='failed'
		AND f.not_started=1 AND f.accepted_failure=0 AND f.superseded=0 AND f.conflict_version=''
		AND f.evidence_stale=0 AND f.work_item_id<>'' AND f.work_item_id=s.work_item_id
		AND f.target_path<>'' AND lower(f.target_path)=lower(s.target_path)
		AND f.scope=t.workspace_path
)
ORDER BY s.result_revision,s.id`

func listSupersessionRecoveryCandidates(ctx context.Context, q taskQueryer) ([]supersessionRecoveryCandidate, TaskRecoveryReport, error) {
	rows, err := q.QueryContext(ctx, supersessionRecoveryCandidatesSQL)
	if err != nil {
		return nil, TaskRecoveryReport{}, err
	}
	defer rows.Close()
	var candidates []supersessionRecoveryCandidate
	var report TaskRecoveryReport
	for rows.Next() {
		var candidate supersessionRecoveryCandidate
		var successVerifiable, hasOrderedFailure, hasVerifiableFailure bool
		if err := rows.Scan(&candidate.operationID, &candidate.taskID, &successVerifiable, &hasOrderedFailure, &hasVerifiableFailure); err != nil {
			return nil, report, err
		}
		report.SupersessionCandidates++
		switch {
		case !hasOrderedFailure:
			report.SupersessionRevisionOrderSkip++
		case !hasVerifiableFailure:
			report.SupersessionLegacyUnverifiable++
		case !successVerifiable:
			report.SupersessionSuccessUnverifiable++
		default:
			candidates = append(candidates, candidate)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, report, err
	}
	report.SupersessionEligible = len(candidates)
	return candidates, report, nil
}

// reconcileAutomaticSupersessions 在启动恢复后按同一政策补结算历史成功；每个候选独立事务，重复执行不产生新修订。
func (r *ConversationTaskRepo) reconcileAutomaticSupersessions(ctx context.Context, now time.Time) (report TaskRecoveryReport, err error) {
	started := time.Now()
	defer func() { report.SupersessionDuration = time.Since(started) }()
	candidates, scanReport, err := listSupersessionRecoveryCandidates(ctx, r.db)
	if err != nil {
		return report, err
	}
	report.SupersessionCandidates = scanReport.SupersessionCandidates
	report.SupersessionEligible = scanReport.SupersessionEligible
	report.SupersessionRevisionOrderSkip = scanReport.SupersessionRevisionOrderSkip
	report.SupersessionLegacyUnverifiable = scanReport.SupersessionLegacyUnverifiable
	report.SupersessionSuccessUnverifiable = scanReport.SupersessionSuccessUnverifiable
	var firstErr error
	for _, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		var settled bool
		err := r.recoverTaskMaintenance(ctx, func(ctx context.Context, tx *sql.Tx) error {
			task, err := queryTask(ctx, tx, `t.id=?`, candidate.taskID)
			if err != nil {
				return err
			}
			operation, err := scanTaskOperation(tx.QueryRowContext(ctx, `SELECT `+taskOperationColumns+taskOperationJoin+` WHERE o.id=?`, candidate.operationID))
			if err != nil {
				return err
			}
			report.SupersessionFactLoads++
			settled, err = settleAutomaticSupersessions(ctx, tx, r.taskPolicy, task, *operation, now)
			return err
		})
		if err != nil {
			report.SupersessionErrors++
			if ctx.Err() != nil {
				return report, ctx.Err()
			}
			if firstErr == nil {
				firstErr = fmt.Errorf("reconcile supersession %s: %w", candidate.operationID, err)
			}
			continue
		}
		if settled {
			report.SupersessionSettled++
		}
	}
	return report, firstErr
}

func storageTaskSettlementFactsWithRequest(facts TaskSettlementFacts, request TaskSettlementRequest) TaskSettlementFacts {
	facts.Request = request
	return facts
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
