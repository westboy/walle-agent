package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/google/uuid"
)

// TaskOperationStatus distinguishes a recorded intent, a known result and an unknown effect.
type TaskOperationStatus string

const (
	TaskOperationPending            TaskOperationStatus = "pending"
	TaskOperationSucceeded          TaskOperationStatus = "succeeded"
	TaskOperationFailed             TaskOperationStatus = "failed"
	TaskOperationUnknown            TaskOperationStatus = "unknown"
	TaskOperationVerifiedApplied    TaskOperationStatus = "verified_applied"
	TaskOperationVerifiedNotApplied TaskOperationStatus = "verified_not_applied"
	TaskOperationRetryAuthorized    TaskOperationStatus = "retry_authorized"
	TaskOperationNoRetryRequired    TaskOperationStatus = "no_retry_required"
	TaskOperationAcceptedFailure    TaskOperationStatus = "accepted_failure"
	TaskOperationSuperseded         TaskOperationStatus = "superseded"
)

const taskOperationReviewFilter = `review_required = 1`

// TaskOperationRequiresReview 只读取准入时保存的人工核验策略。
func TaskOperationRequiresReview(operation TaskOperation) bool {
	return operation.ReviewRequired
}

// ErrTaskOperationDuplicate prevents an equivalent operation from executing twice.
var ErrTaskOperationDuplicate = errors.New("等价操作已有记录，请核对其结果或取得明确重做授权")

// ErrTaskOperationInFlight 表示同键最新操作仍处于 pending 在途状态；保留 ErrTaskOperationDuplicate 归类以便旧调用方判重。
var ErrTaskOperationInFlight = fmt.Errorf("%w: 相同操作正在执行中", ErrTaskOperationDuplicate)

// ErrTaskInvalidInput 表示操作账本输入字段本身不合法（长度、格式或不存在的目标工作项），与任务状态冲突分离。
var ErrTaskInvalidInput = errors.New("操作登记参数校验未通过")

// ErrTaskRetryInvalid 表示未消费的写冲突授权在版本、路径、键或工作区前提上已不再匹配本次调用，不冒用任务待核验。
var ErrTaskRetryInvalid = errors.New("重试授权前提已变化或授权已失效")

// ErrTaskWriteConflict blocks only the conflicted target. Safe managed edits may rebase
// against the current file, while overwrites and appends still require an explicit decision.
var ErrTaskWriteConflict = fmt.Errorf("%w: 目标文件存在未解决的写冲突", ErrTaskNeedsReview)

// TaskOperation is the business receipt for one potentially effectful operation.
type TaskOperation struct {
	ID, ConversationID, TaskID, RunID, OperationKey, ToolName string
	ToolIdentity, ToolVersion, Scope, WorkItemID, RetryOf     string
	AttemptID                                                 string
	ConflictVersion, RetryVersion                             string
	AcceptedFailure, Superseded, EvidenceStale                bool
	NotStarted, ReviewRequired                                bool
	SupersessionReasonCode, ReplacementOperationID            string
	ReplacementResultRevision                                 int64
	WriteConflict                                             bool
	Evidence                                                  string
	Status                                                    TaskOperationStatus
	TargetPath                                                string
	KeyVersion                                                int
	ResultRevision                                            int64
	CreatedAt, UpdatedAt                                      time.Time
}

// LatestTaskWrites 按实际结果修订选取每个主工作区目标的最后写入，保留过期结果以阻止回退。
func LatestTaskWrites(ops []TaskOperation) map[string]TaskOperation {
	latest := make(map[string]TaskOperation)
	for _, op := range ops {
		if (op.ToolName != "file_write" && op.ToolName != "document_render") || op.Status != TaskOperationSucceeded {
			continue
		}
		path := op.TargetPath
		if path == "" {
			var receipt struct{ Path string }
			if json.Unmarshal([]byte(op.Evidence), &receipt) != nil {
				continue
			}
			path = receipt.Path
		}
		if !filepath.IsLocal(filepath.FromSlash(path)) {
			continue
		}
		path = filepath.ToSlash(filepath.Clean(path))
		if runtime.GOOS == "windows" {
			path = strings.ToLower(path)
		}
		if IsTaskInternalArtifactPath(path) {
			continue
		}
		op.TargetPath = path
		if old, ok := latest[path]; !ok || old.ResultRevision < op.ResultRevision {
			latest[path] = op
		}
	}
	return latest
}

// TaskOperationInput is assembled after ordinary tool admission and before dispatch.
type TaskOperationInput struct {
	ConversationID, RunID, OperationKey, ToolName, ToolIdentity, ToolVersion, Scope, WorkItemID, RetryOf string
	LegacyOperationKey                                                                                   string
	AttemptID                                                                                            string
	TargetPath                                                                                           string
	// ConflictTargetPaths 仅用于 document_render 的未决写冲突准入，不持久化。
	ConflictTargetPaths []string
	KeyVersion          int
	ReviewRequired      bool
}

// FinishTaskOperationInput records a trusted tool receipt and optionally advances its checkpoint.
type FinishTaskOperationInput struct {
	ConversationID, RunID, OperationID, Evidence string
	AttemptID                                    string
	ConflictVersion                              string
	CommittedRevision                            *int64
	Status                                       TaskOperationStatus
	NotStarted                                   bool
	TargetPath                                   string
	Checkpoint                                   *TaskCheckpointInput
}

// ResolveTaskOperationInput records a separately confirmed user decision.
type ResolveTaskOperationInput struct {
	ConversationID, TaskID, OperationID, Decision, Evidence string
	ExpectedRevision                                        int64
}

const taskOperationColumns = `o.id,t.conversation_id,o.task_id,o.run_id,o.operation_key,o.tool_name,o.tool_identity,
	o.tool_version,o.scope,COALESCE(o.work_item_id,''),COALESCE(o.retry_of,''),o.attempt_id,o.accepted_failure,o.superseded,o.evidence_stale,o.not_started,o.evidence,o.status,o.target_path,o.key_version,o.review_required,
	COALESCE((SELECT MAX(r.task_revision) FROM conversation_task_operation_resolutions r WHERE r.operation_id=o.id),0),
	o.conflict_version,o.created_at,o.updated_at,
	COALESCE((SELECT s.reason_code FROM conversation_task_operation_supersessions s WHERE s.rejected_operation_id=o.id ORDER BY s.task_revision DESC,s.rejected_result_revision DESC LIMIT 1),''),
	COALESCE((SELECT s.replacement_operation_id FROM conversation_task_operation_supersessions s WHERE s.rejected_operation_id=o.id ORDER BY s.task_revision DESC,s.rejected_result_revision DESC LIMIT 1),''),
	COALESCE((SELECT s.replacement_result_revision FROM conversation_task_operation_supersessions s WHERE s.rejected_operation_id=o.id ORDER BY s.task_revision DESC,s.rejected_result_revision DESC LIMIT 1),0)`

const taskOperationJoin = ` FROM conversation_task_operations o JOIN conversation_tasks t ON o.task_id = t.id`

func scanTaskOperation(row interface{ Scan(...any) error }) (*TaskOperation, error) {
	var item TaskOperation
	err := row.Scan(&item.ID, &item.ConversationID, &item.TaskID, &item.RunID, &item.OperationKey, &item.ToolName, &item.ToolIdentity,
		&item.ToolVersion, &item.Scope, &item.WorkItemID, &item.RetryOf, &item.AttemptID, &item.AcceptedFailure, &item.Superseded, &item.EvidenceStale, &item.NotStarted,
		&item.Evidence, &item.Status, &item.TargetPath, &item.KeyVersion, &item.ReviewRequired, &item.ResultRevision, &item.ConflictVersion, &item.CreatedAt, &item.UpdatedAt,
		&item.SupersessionReasonCode, &item.ReplacementOperationID, &item.ReplacementResultRevision)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &item, err
}

// ListOperations returns receipts for one owned task; the UI may select unresolved ones.
func (r *ConversationTaskRepo) ListOperations(ctx context.Context, conversationID, taskID string) ([]TaskOperation, error) {
	if _, err := r.Get(ctx, conversationID, taskID); err != nil {
		return nil, err
	}
	return listTaskOperations(ctx, r.db, conversationID, taskID)
}

func listTaskOperations(ctx context.Context, q taskQueryer, conversationID, taskID string) ([]TaskOperation, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+taskOperationColumns+taskOperationJoin+`
		WHERE t.conversation_id = ? AND t.id = ? ORDER BY o.created_at ASC, o.id ASC`, conversationID, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var operations []TaskOperation
	for rows.Next() {
		operation, err := scanTaskOperation(rows)
		if err != nil {
			return nil, err
		}
		operations = append(operations, *operation)
	}
	return operations, rows.Err()
}

// BeginOperation persists the unknown-effect boundary before control returns to the tool guard.
func (r *WorkItemRepo) BeginOperation(ctx context.Context, input TaskOperationInput) (*TaskOperation, error) {
	if input.ConversationID == "" || input.RunID == "" || strings.TrimSpace(input.OperationKey) == "" ||
		strings.TrimSpace(input.ToolIdentity) == "" || strings.TrimSpace(input.ToolName) == "" ||
		!validTaskEvidence(input.OperationKey, 200) || !validTaskEvidence(input.ToolName, 128) ||
		!validTaskEvidence(input.ToolIdentity, 256) || !validTaskEvidence(input.ToolVersion, 128) || !validTaskEvidence(input.Scope, 600) ||
		input.AttemptID != "" && !validTaskEvidence(input.AttemptID, 128) ||
		input.LegacyOperationKey != "" && !validTaskEvidence(input.LegacyOperationKey, 200) || input.KeyVersion < 0 {
		return nil, ErrTaskInvalidInput
	}
	if input.AttemptID == "" {
		input.AttemptID = uuid.NewString()
	}
	var operation *TaskOperation
	err := retryTransientSQLiteWrite(ctx, func() error {
		var err error
		operation, err = r.beginOperationOnce(ctx, input)
		return err
	})
	if err != nil {
		return nil, err
	}
	return operation, nil
}

func (r *WorkItemRepo) beginOperationOnce(ctx context.Context, input TaskOperationInput) (*TaskOperation, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	run, err := getRunIn(ctx, tx, input.ConversationID, input.RunID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, fmt.Errorf("%w: 运行记录不存在或会话归属已变化", ErrTaskConflict)
		}
		return nil, err
	}
	if run.Source == RunSourcePlanGeneration {
		return nil, ErrTaskNotApplicable
	}
	task, err := ensureActiveTask(ctx, tx, run)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, fmt.Errorf("%w: 任务归属已变化或已被新的执行接管", ErrTaskConflict)
		}
		return nil, err
	}
	var blocked bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversation_task_operations
		WHERE task_id = ? AND status = 'unknown' AND `+taskOperationReviewFilter+`)`, task.ID).Scan(&blocked); err != nil {
		return nil, err
	}
	if blocked {
		return nil, ErrTaskNeedsReview
	}
	// Run 启动后才授权的写冲突重试（非 review_required 且带 conflict_version）在快照 map 未覆盖、调用未显式传 RetryOf 时，
	// 允许在事务内按同键最新行自动绑定并复核消费；高风险 review_required 授权仍要求显式 RetryOf，禁止隐式消费用户授权。
	if input.RetryOf == "" {
		var candidateID string
		var candidateStatus TaskOperationStatus
		candidateErr := tx.QueryRowContext(ctx, `SELECT o.id,o.status FROM conversation_task_operations o
			WHERE o.task_id = ? AND o.operation_key = ? AND o.review_required = 0 AND o.conflict_version <> ''
			ORDER BY o.rowid DESC LIMIT 1`, task.ID, input.OperationKey).
			Scan(&candidateID, &candidateStatus)
		if candidateErr == nil && candidateStatus == TaskOperationRetryAuthorized {
			input.RetryOf = candidateID
		} else if candidateErr != nil && !errors.Is(candidateErr, sql.ErrNoRows) {
			return nil, candidateErr
		}
	}
	existing, err := scanTaskOperation(tx.QueryRowContext(ctx, `SELECT `+taskOperationColumns+taskOperationJoin+`
		WHERE o.task_id = ? AND o.attempt_id = ? AND o.status = 'pending'`, task.ID, input.AttemptID))
	if err == nil {
		if !sameTaskOperationAttempt(existing, input) {
			return nil, ErrTaskOperationDuplicate
		}
		return existing, tx.Commit()
	}
	if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	var retryVersion string
	writeConflictRetry := false
	writeConflict := false
	if input.ToolName == "file_write" {
		rows, queryErr := tx.QueryContext(ctx, `SELECT o.id,o.target_path,o.conflict_version,o.status,COALESCE(o.work_item_id,''),o.operation_key,o.tool_identity,o.tool_version,o.review_required FROM conversation_task_operations o
			WHERE o.task_id=? AND o.conflict_version<>'' AND o.accepted_failure=0 AND o.superseded=0
			AND (o.id=? OR o.target_path=? OR o.operation_key=?) AND o.status IN ('failed','retry_authorized')
			AND NOT EXISTS(SELECT 1 FROM conversation_task_operations n WHERE n.retry_of=o.id)`,
			task.ID, input.RetryOf, input.TargetPath, input.OperationKey)
		if queryErr != nil {
			return nil, queryErr
		}
		type conflictReceipt struct {
			id, path, version, status, workItemID, operationKey, toolIdentity, toolVersion string
			reviewRequired                                                                 bool
		}
		var conflicts []conflictReceipt
		for rows.Next() {
			var conflict conflictReceipt
			if err := rows.Scan(&conflict.id, &conflict.path, &conflict.version, &conflict.status, &conflict.workItemID,
				&conflict.operationKey, &conflict.toolIdentity, &conflict.toolVersion, &conflict.reviewRequired); err != nil {
				rows.Close()
				return nil, err
			}
			conflicts = append(conflicts, conflict)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()

		if input.RetryOf != "" && !input.ReviewRequired {
			// 只以被授权的 retry_of 目标行为准核对写冲突重试前提；已消费/不存在的授权仍按契约归幂等重复 ErrTaskOperationDuplicate，
			// 仅未消费授权的前提漂移返回 ErrTaskRetryInvalid，便于上层向模型说明「前提已变」而非谎称「沿用已保存结果」。
			var retryConflict *conflictReceipt
			for i := range conflicts {
				if conflicts[i].id == input.RetryOf {
					retryConflict = &conflicts[i]
					break
				}
			}
			if retryConflict == nil {
				return nil, ErrTaskOperationDuplicate
			}
			conflict := *retryConflict
			keyMatches := conflict.operationKey == input.OperationKey ||
				(input.LegacyOperationKey != "" && conflict.operationKey == input.LegacyOperationKey)
			if conflict.status != string(TaskOperationRetryAuthorized) ||
				conflict.reviewRequired || input.ReviewRequired ||
				conflict.path == "" || conflict.path != input.TargetPath ||
				conflict.version == "" || conflict.version == "unverified" || !keyMatches ||
				conflict.toolIdentity != input.ToolIdentity || conflict.toolVersion != input.ToolVersion ||
				!taskWorkspaceMatches(task, run) {
				return nil, ErrTaskRetryInvalid
			}
			retryVersion = conflict.version
			writeConflictRetry = true
		} else if input.RetryOf == "" && len(conflicts) > 0 {
			// file_write 的 oldText 局部替换由工具基于当前磁盘文本唯一匹配与句柄复核自证安全，
			// 不再因工作项为空或归属变化在登记层拒绝普通 failed 冲突的局部重放；同路径全量覆盖仅设置标记交工具证明 no-op 或拒绝。
			// 但已被用户授权为 retry_authorized 的未消费授权不得被改参绕过（必须按原键绑定消费，见契约 167）；
			// 非 file_write 或缺少安全相对路径的目标无法自证局部重放，同样保持领域准入拒绝。
			if input.ToolName != "file_write" || input.TargetPath == "" {
				return nil, ErrTaskWriteConflict
			}
			hasPathConflict := false
			for _, conflict := range conflicts {
				if conflict.path != input.TargetPath {
					continue
				}
				if conflict.status != string(TaskOperationFailed) {
					return nil, ErrTaskWriteConflict
				}
				hasPathConflict = true
			}
			if hasPathConflict {
				writeConflict = input.KeyVersion != 2
			}
		} else if input.TargetPath == "" {
			var unresolved bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversation_task_operations o
				WHERE o.task_id=? AND o.conflict_version<>'' AND o.accepted_failure=0 AND o.superseded=0
				AND o.status IN ('failed','retry_authorized')
				AND NOT EXISTS(SELECT 1 FROM conversation_task_operations n WHERE n.retry_of=o.id))`, task.ID).Scan(&unresolved); err != nil {
				return nil, err
			}
			if unresolved {
				// 完全访问可能无法持久化宿主目标路径；不能证明不是同一目标时禁止绕过冲突。
				return nil, ErrTaskWriteConflict
			}
		}
	}
	if input.ToolName == "document_render" {
		if len(input.ConflictTargetPaths) > 2 {
			return nil, ErrTaskInvalidInput
		}
		targets := [2]string{"", ""}
		copy(targets[:], input.ConflictTargetPaths)
		var unresolved bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversation_task_operations o
			WHERE o.task_id=? AND o.conflict_version<>'' AND o.accepted_failure=0 AND o.superseded=0
			AND o.status IN ('failed','retry_authorized')
			AND (o.target_path='' OR o.target_path IN (?, ?))
			AND NOT EXISTS(SELECT 1 FROM conversation_task_operations n WHERE n.retry_of=o.id))`,
			task.ID, targets[0], targets[1]).Scan(&unresolved); err != nil {
			return nil, err
		}
		if unresolved {
			return nil, ErrTaskWriteConflict
		}
	}
	var priorID, priorIdentity, priorVersion, priorRunID string
	var priorStatus TaskOperationStatus
	var priorNotStarted, priorReviewRequired bool
	err = tx.QueryRowContext(ctx, `SELECT o.id,o.status,o.tool_identity,o.tool_version,(o.not_started AND NOT o.accepted_failure AND NOT o.superseded AND o.conflict_version=''),o.run_id,o.review_required FROM conversation_task_operations o
		WHERE o.task_id = ? AND o.operation_key = ? ORDER BY o.rowid DESC LIMIT 1`, task.ID, input.OperationKey).
		Scan(&priorID, &priorStatus, &priorIdentity, &priorVersion, &priorNotStarted, &priorRunID, &priorReviewRequired)
	if errors.Is(err, sql.ErrNoRows) && input.LegacyOperationKey != "" && input.LegacyOperationKey != input.OperationKey {
		err = tx.QueryRowContext(ctx, `SELECT o.id,o.status,o.tool_identity,o.tool_version,(o.not_started AND NOT o.accepted_failure AND NOT o.superseded AND o.conflict_version=''),o.run_id,o.review_required FROM conversation_task_operations o
			WHERE o.task_id = ? AND o.operation_key = ? AND o.key_version = 0 ORDER BY o.rowid DESC LIMIT 1`, task.ID, input.LegacyOperationKey).
			Scan(&priorID, &priorStatus, &priorIdentity, &priorVersion, &priorNotStarted, &priorRunID, &priorReviewRequired)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if priorID != "" && priorStatus == TaskOperationPending {
		return nil, ErrTaskOperationInFlight
	}
	retryRejected := priorID != "" && priorStatus == TaskOperationFailed && priorNotStarted && input.RetryOf == "" &&
		input.ToolIdentity == priorIdentity && input.ToolVersion == priorVersion
	if priorID != "" && !retryRejected {
		if input.RetryOf != "" {
			highRiskRetry := priorReviewRequired && input.ReviewRequired
			if (!writeConflictRetry && !highRiskRetry) || priorStatus != TaskOperationRetryAuthorized || input.RetryOf != priorID ||
				input.ToolIdentity != priorIdentity || input.ToolVersion != priorVersion {
				return nil, ErrTaskOperationDuplicate
			}
		} else if priorStatus == TaskOperationRetryAuthorized || priorStatus == TaskOperationUnknown && priorReviewRequired {
			return nil, ErrTaskOperationDuplicate
		}
	}
	if priorID == "" && input.RetryOf != "" {
		return nil, ErrTaskOperationDuplicate
	}
	if input.WorkItemID == "" {
		var err error
		input.WorkItemID, err = soleInProgressItem(ctx, tx, task)
		if err != nil {
			return nil, err
		}
	}
	var item *WorkItem
	if input.WorkItemID != "" {
		item, err = getTaskItem(ctx, tx, task, input.WorkItemID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return nil, fmt.Errorf("%w: 指定的工作项不存在或不属于当前任务", ErrTaskInvalidInput)
			}
			return nil, err
		}
	}
	now := time.Now().UTC()
	if retryRejected {
		if _, err := tx.ExecContext(ctx, `UPDATE conversation_task_operation_resolutions SET run_id=?
			WHERE operation_id=? AND run_id='' AND decision='failed' AND task_revision=(
			SELECT MAX(task_revision) FROM conversation_task_operation_resolutions WHERE operation_id=?)`,
			priorRunID, priorID, priorID); err != nil {
			return nil, err
		}
		if r.taskPolicy.Operation == nil {
			return nil, ErrTaskPolicyRequired
		}
		decision := r.taskPolicy.Operation(TaskOperationTransition{From: priorStatus, To: TaskOperationPending, NotStarted: true})
		if !decision.Allowed || !decision.RetryRejected {
			return nil, ErrTaskConflict
		}
		if _, err := tx.ExecContext(ctx, `UPDATE conversation_task_operations
			SET run_id=?,attempt_id=?,work_item_id=?,status='pending',evidence='',not_started=0,target_path='',review_required=?,key_version=?,updated_at=? WHERE id=?`, run.ID, input.AttemptID, nullIfEmpty(input.WorkItemID), input.ReviewRequired, input.KeyVersion, now, priorID); err != nil {
			return nil, err
		}
		if err := bumpTaskRevision(ctx, tx, task, now); err != nil {
			return nil, err
		}
		if err := registerTaskAttempt(ctx, tx, input, priorID, task.Revision, now); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO conversation_task_operation_resolutions
			(operation_id,task_revision,decision,evidence,run_id,attempt_id,created_at) VALUES (?,?,?,?,?,?,?)`,
			priorID, task.Revision, "retry_rejected", `{"reason":"retry_rejected"}`, run.ID, input.AttemptID, now); err != nil {
			return nil, err
		}
		if input.ReviewRequired {
			if err := writeItemReviewRevision(ctx, tx, task, item, run.ID, true, now); err != nil {
				return nil, err
			}
		}
		operation, err := scanTaskOperation(tx.QueryRowContext(ctx, `SELECT `+taskOperationColumns+taskOperationJoin+` WHERE o.id=?`, priorID))
		if err != nil {
			return nil, err
		}
		return operation, tx.Commit()
	}
	operation := &TaskOperation{ID: uuid.NewString(), ConversationID: run.ConversationID, TaskID: task.ID, RunID: run.ID,
		OperationKey: input.OperationKey, ToolName: input.ToolName, ToolIdentity: input.ToolIdentity, ToolVersion: input.ToolVersion,
		Scope: input.Scope, WorkItemID: input.WorkItemID, RetryOf: input.RetryOf, AttemptID: input.AttemptID, RetryVersion: retryVersion,
		Status: TaskOperationPending, KeyVersion: input.KeyVersion, ReviewRequired: input.ReviewRequired, WriteConflict: writeConflict, CreatedAt: now, UpdatedAt: now}
	if _, err := tx.ExecContext(ctx, `INSERT INTO conversation_task_operations
		(id,task_id,run_id,operation_key,tool_name,tool_identity,tool_version,scope,work_item_id,retry_of,attempt_id,status,key_version,review_required,created_at,updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, operation.ID, task.ID, run.ID, operation.OperationKey, operation.ToolName,
		operation.ToolIdentity, operation.ToolVersion, operation.Scope, nullIfEmpty(operation.WorkItemID), nullIfEmpty(operation.RetryOf), operation.AttemptID, operation.Status, operation.KeyVersion, operation.ReviewRequired, now, now); err != nil {
		// 并发下重复消费同一 retry_of 触发部分唯一索引：归一化为领域幂等冲突而非裸驱动错误，禁止被包成 operation_evidence。
		if code, ok := DatabaseErrorCode(err); ok && (code == 2067 || (code&0xff) == 19 && strings.Contains(err.Error(), "idx_task_operation_retry")) {
			return nil, ErrTaskOperationDuplicate
		}
		return nil, err
	}
	if err := bumpTaskRevision(ctx, tx, task, now); err != nil {
		return nil, err
	}
	if err := registerTaskAttempt(ctx, tx, input, operation.ID, task.Revision, now); err != nil {
		return nil, err
	}
	if input.ReviewRequired {
		if err := writeItemReviewRevision(ctx, tx, task, item, run.ID, true, now); err != nil {
			return nil, err
		}
	}
	return operation, tx.Commit()
}

func sameTaskOperationAttempt(operation *TaskOperation, input TaskOperationInput) bool {
	keyMatches := operation.OperationKey == input.OperationKey ||
		input.LegacyOperationKey != "" && operation.OperationKey == input.LegacyOperationKey
	return operation.Status == TaskOperationPending && !operation.NotStarted &&
		operation.ConversationID == input.ConversationID && operation.RunID == input.RunID &&
		operation.AttemptID == input.AttemptID && keyMatches &&
		operation.ToolName == input.ToolName && operation.ToolIdentity == input.ToolIdentity &&
		operation.ToolVersion == input.ToolVersion && operation.Scope == input.Scope &&
		(operation.WorkItemID == input.WorkItemID || input.WorkItemID == "") &&
		operation.RetryOf == input.RetryOf && operation.KeyVersion == input.KeyVersion &&
		operation.ReviewRequired == input.ReviewRequired
}

func registerTaskAttempt(ctx context.Context, tx *sql.Tx, input TaskOperationInput, id string, rev int64, now time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO conversation_task_attempts(id,operation_id,run_id,task_revision,created_at) VALUES(?,?,?,?,?)`, input.AttemptID, id, input.RunID, rev, now)
	return err
}

func soleInProgressItem(ctx context.Context, q taskQueryer, task *ConversationTask) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT MIN(i.id)`+taskItemJoin+` AND v.status = 'in_progress' HAVING COUNT(*) = 1`,
		task.Revision, task.ConversationID, task.ID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func writeItemReviewRevision(ctx context.Context, tx *sql.Tx, task *ConversationTask, item *WorkItem, runID string, review bool, now time.Time) error {
	if item == nil || item.NeedsReview == review {
		return nil
	}
	item.NeedsReview, item.Revision, item.RunID, item.UpdatedByRunID, item.UpdatedAt = review, task.Revision, runID, runID, now
	return appendTaskItemRevision(ctx, tx, item, false)
}

// FinishOperation records the actual result. A duplicate identical receipt has no new side effect.
func (r *WorkItemRepo) FinishOperation(ctx context.Context, input FinishTaskOperationInput) error {
	return retryTransientSQLiteWrite(ctx, func() error {
		return r.finishOperationOnce(ctx, input)
	})
}

func (r *WorkItemRepo) finishOperationOnce(ctx context.Context, input FinishTaskOperationInput) error {
	if r.taskPolicy.Operation == nil {
		return ErrTaskPolicyRequired
	}
	if !validTaskEvidence(input.Evidence, 2000) || input.TargetPath != "" && !validTaskEvidence(input.TargetPath, 600) {
		return ErrTaskInvalidInput
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	operation, err := scanTaskOperation(tx.QueryRowContext(ctx, `SELECT `+taskOperationColumns+taskOperationJoin+`
		WHERE t.conversation_id = ? AND o.run_id = ? AND o.id = ?`, input.ConversationID, input.RunID, input.OperationID))
	if err != nil {
		return err
	}
	if input.AttemptID != operation.AttemptID {
		return ErrTaskConflict
	}
	decision := r.taskPolicy.Operation(TaskOperationTransition{
		From: operation.Status, To: input.Status, SameEvidence: operation.Evidence == input.Evidence,
	})
	if decision.Idempotent {
		if operation.NotStarted != input.NotStarted || operation.TargetPath != input.TargetPath || operation.ConflictVersion != input.ConflictVersion {
			return ErrTaskConflict
		}
		if input.CommittedRevision != nil {
			*input.CommittedRevision = operation.ResultRevision
		}
		return tx.Commit()
	}
	if !decision.Allowed {
		return ErrTaskConflict
	}
	task, err := activeTaskForRun(ctx, tx, input.RunID)
	if err != nil {
		return err
	}
	if task.ID != operation.TaskID {
		return ErrNotFound
	}
	now := time.Now().UTC()
	conflictVersion := operation.ConflictVersion
	if input.ConflictVersion != "" {
		if operation.ToolName != "file_write" || !input.NotStarted || input.Status != TaskOperationFailed || input.TargetPath == "" {
			return ErrTaskConflict
		}
		conflictVersion = input.ConflictVersion
		if _, err := tx.ExecContext(ctx, `UPDATE conversation_task_operations SET conflict_version=? WHERE id=?`, conflictVersion, operation.ID); err != nil {
			return err
		}
		operation.ConflictVersion = conflictVersion
	}
	if err := updateTaskOperation(ctx, tx, task, operation, input.Status, strings.TrimSpace(input.Evidence), input.NotStarted, input.TargetPath, now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE conversation_task_attempts SET not_started=?,conflict_version=? WHERE id=? AND operation_id=?`,
		input.NotStarted, conflictVersion, input.AttemptID, operation.ID); err != nil {
		return err
	}
	successRevision := task.Revision
	operation.ResultRevision = successRevision
	operation.Evidence = strings.TrimSpace(input.Evidence)
	if input.Status == TaskOperationSucceeded && (operation.ToolName == "file_write" || operation.ToolName == "shell_exec") {
		if _, err := settleAutomaticSupersessions(ctx, tx, r.taskPolicy, task, *operation, now); err != nil {
			return err
		}
	}
	if input.Checkpoint != nil {
		if _, err := writeTaskCheckpoint(ctx, tx, task, input.RunID, *input.Checkpoint, now); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if input.CommittedRevision != nil {
		*input.CommittedRevision = successRevision
	}
	return nil
}

func updateTaskOperation(ctx context.Context, tx *sql.Tx, task *ConversationTask, operation *TaskOperation, status TaskOperationStatus, evidence string, notStarted bool, targetPath string, now time.Time) error {
	if _, err := tx.ExecContext(ctx, `UPDATE conversation_task_operations SET status = ?, evidence = ?, not_started = ?, target_path = ?, updated_at = ? WHERE id = ?`,
		status, evidence, notStarted, targetPath, now, operation.ID); err != nil {
		return err
	}
	var item *WorkItem
	var remains bool
	if operation.WorkItemID != "" {
		var err error
		item, err = getTaskItem(ctx, tx, task, operation.WorkItemID)
		if err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversation_task_operations o
			WHERE o.task_id = ? AND o.work_item_id = ? AND ((o.status IN ('pending','unknown') AND `+taskOperationReviewFilter+`) OR
			(o.status = 'retry_authorized' AND NOT EXISTS (SELECT 1 FROM conversation_task_operations next WHERE next.retry_of = o.id))))`,
			task.ID, item.ID).Scan(&remains); err != nil {
			return err
		}
	}
	if err := bumpTaskRevision(ctx, tx, task, now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO conversation_task_operation_resolutions
		(operation_id,task_revision,decision,evidence,run_id,attempt_id,created_at) VALUES (?,?,?,?,?,?,?)`, operation.ID, task.Revision, status, evidence, operation.RunID, operation.AttemptID, now); err != nil {
		return err
	}
	return writeItemReviewRevision(ctx, tx, task, item, operation.RunID, remains, now)
}

// ResolveOperation reconciles unknown effects, retries once, or settles a known failure.
func (r *ConversationTaskRepo) ResolveOperation(ctx context.Context, input ResolveTaskOperationInput) (*ConversationTask, error) {
	status := TaskOperationStatus(input.Decision)
	evidence := strings.TrimSpace(input.Evidence)
	if len([]rune(evidence)) > 2000 {
		return nil, ErrTaskConflict
	}
	if r.taskPolicy.Operation == nil {
		return nil, ErrTaskPolicyRequired
	}
	if evidence == "" {
		evidence = defaultOperationResolutionEvidence(status)
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	task, err := queryTask(ctx, tx, `t.conversation_id = ? AND t.id = ?`, input.ConversationID, input.TaskID)
	if err != nil {
		return nil, err
	}
	if task.ActiveRunID != "" || task.Revision != input.ExpectedRevision || task.State == ConversationTaskCompleted || task.State == ConversationTaskEnded {
		return nil, ErrTaskConflict
	}
	operation, err := scanTaskOperation(tx.QueryRowContext(ctx, `SELECT `+taskOperationColumns+taskOperationJoin+`
		WHERE t.conversation_id = ? AND t.id = ? AND o.id = ?`, input.ConversationID, input.TaskID, input.OperationID))
	if err != nil {
		return nil, err
	}
	if operation.AcceptedFailure || operation.Superseded || operation.ConflictVersion != "" && (status == TaskOperationSuperseded || status == TaskOperationRetryAuthorized && operation.ConflictVersion == "unverified") {
		return nil, ErrTaskConflict
	}
	if status == TaskOperationNoRetryRequired {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversation_task_operation_resolutions
			WHERE operation_id=? AND decision=?)`, operation.ID, TaskOperationNoRetryRequired).Scan(&exists); err != nil {
			return nil, err
		}
		if exists {
			return nil, ErrTaskConflict
		}
	}
	decision := r.taskPolicy.Operation(TaskOperationTransition{
		From: operation.Status, To: status, UserResolution: true,
		AcceptedFailure: operation.AcceptedFailure, Superseded: operation.Superseded,
		NotStarted: operation.NotStarted, ConflictVersion: operation.ConflictVersion,
		ReviewRequired: operation.ReviewRequired, ToolName: operation.ToolName,
	})
	if !decision.Allowed {
		return nil, ErrTaskConflict
	}
	now := time.Now().UTC()
	if status == TaskOperationNoRetryRequired {
		if err := bumpTaskRevision(ctx, tx, task, now); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO conversation_task_operation_resolutions
			(operation_id,task_revision,decision,evidence,run_id,attempt_id,created_at) VALUES (?,?,?,?,?,?,?)`,
			operation.ID, task.Revision, string(status), evidence, operation.RunID, operation.AttemptID, now); err != nil {
			return nil, err
		}
	} else if decision.AcceptFailure || decision.Supersede {
		column := "accepted_failure"
		if decision.Supersede {
			column = "superseded"
		}
		if _, err := tx.ExecContext(ctx, `UPDATE conversation_task_operations SET `+column+` = 1, evidence = ?, updated_at = ? WHERE id = ?`,
			evidence, now, operation.ID); err != nil {
			return nil, err
		}
		if err := bumpTaskRevision(ctx, tx, task, now); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO conversation_task_operation_resolutions
			(operation_id,task_revision,decision,evidence,run_id,attempt_id,created_at) VALUES (?,?,?,?,?,?,?)`,
			operation.ID, task.Revision, string(status), evidence, operation.RunID, operation.AttemptID, now); err != nil {
			return nil, err
		}
	} else {
		if err := updateTaskOperation(ctx, tx, task, operation, status, evidence, operation.NotStarted, operation.TargetPath, now); err != nil {
			return nil, err
		}
	}
	unknown, err := taskHasReviewRequiredEffects(ctx, tx, task.ID)
	if err != nil {
		return nil, err
	}
	decision = r.taskPolicy.Operation(TaskOperationTransition{
		From: operation.Status, To: status, UserResolution: true, AcceptedFailure: operation.AcceptedFailure,
		Superseded: operation.Superseded, UnknownEffect: unknown, TaskStopReason: task.StopReason,
		NotStarted: operation.NotStarted, ConflictVersion: operation.ConflictVersion,
		ReviewRequired: operation.ReviewRequired, ToolName: operation.ToolName,
	})
	if !decision.Allowed {
		return nil, ErrTaskConflict
	}
	conflicts, err := taskHasWriteConflict(ctx, tx, task.ID)
	if err != nil {
		return nil, err
	}
	if decision.ResumeTask && !conflicts {
		if _, err := tx.ExecContext(ctx, `UPDATE conversation_tasks SET state = ?, stop_reason = '' WHERE id = ?`, ConversationTaskReady, task.ID); err != nil {
			return nil, err
		}
	}
	if status != TaskOperationRetryAuthorized {
		if _, err := writeTaskCheckpoint(ctx, tx, task, operation.RunID, TaskCheckpointInput{
			Step: "operation_verified", Summary: "用户已提交操作核验或结算证据", OperationIDs: []string{operation.ID},
		}, now); err != nil {
			return nil, err
		}
	}
	return commitTask(ctx, tx, task.ID)
}

func defaultOperationResolutionEvidence(status TaskOperationStatus) string {
	switch status {
	case TaskOperationVerifiedApplied:
		return "用户确认操作已生效"
	case TaskOperationVerifiedNotApplied:
		return "用户确认操作未生效"
	case TaskOperationRetryAuthorized:
		return "用户确认允许重试"
	case TaskOperationNoRetryRequired:
		return "用户确认无需重做"
	case TaskOperationAcceptedFailure:
		return "用户接受失败并继续"
	case TaskOperationSuperseded:
		return "用户确认已被后续步骤替代"
	default:
		return "用户已确认操作结果"
	}
}

func taskHasReviewRequiredEffects(ctx context.Context, q taskQueryer, taskID string) (bool, error) {
	var unknown bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversation_task_operations
		WHERE task_id = ? AND status IN ('pending','unknown') AND `+taskOperationReviewFilter+`)`, taskID).Scan(&unknown)
	return unknown, err
}

func taskReviewBlocksResume(ctx context.Context, q taskQueryer, task *ConversationTask) (bool, error) {
	if task.StopReason == RunStopScopeChanged {
		return true, nil
	}
	return taskHasReviewRequiredEffects(ctx, q, task.ID)
}

func taskHasWriteConflict(ctx context.Context, q taskQueryer, taskID string) (bool, error) {
	var conflict bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversation_task_operations
		WHERE task_id=? AND conflict_version<>'' AND status='failed' AND accepted_failure=0 AND superseded=0)`, taskID).Scan(&conflict)
	return conflict, err
}
