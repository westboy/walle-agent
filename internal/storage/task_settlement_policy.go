package storage

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// TaskSettlementKind 区分自动替代、显式同路径替代、跨路径纠正和模型接受失败。
type TaskSettlementKind string

const (
	TaskSettlementAutoSupersede     TaskSettlementKind = "auto_supersede"
	TaskSettlementExplicitSupersede TaskSettlementKind = "explicit_supersede"
	TaskSettlementCorrect           TaskSettlementKind = "correct"
	TaskSettlementAcceptFailure     TaskSettlementKind = "accept_failure"
)

// TaskSettlementRequest 是仓储已核实的结算请求；证据前缀和用户可填字段不作为操作者来源。
type TaskSettlementRequest struct {
	Kind                      TaskSettlementKind
	RejectedOperationID       string
	RejectedResultRevision    int64
	ReplacementOperationID    string
	ReplacementResultRevision int64
}

// TaskOperationAttemptFact 保存操作登记时的可信 Run、任务修订、主根身份和结果元数据。
type TaskOperationAttemptFact struct {
	ID, OperationID, RunID, Scope, WorkspaceIdentity string
	TaskRevision                                     int64
	NotStarted                                       bool
	ConflictVersion                                  string
	CreatedAt                                        time.Time
}

// TaskOperationResolutionFact 保存一次结果或结算的不可变决策历史。
type TaskOperationResolutionFact struct {
	OperationID, Decision, Evidence, RunID, AttemptID string
	TaskRevision                                      int64
	CreatedAt                                         time.Time
}

// TaskSettlementFacts 是事务内加载的纯领域事实，不包含 SQL 或提交行为。
type TaskSettlementFacts struct {
	TaskSource, TaskWorkspacePath, TaskWorkspaceIdentity string
	TaskRevision                                         int64
	Request                                              TaskSettlementRequest
	Operations                                           []TaskOperation
	Attempts                                             []TaskOperationAttemptFact
	Resolutions                                          []TaskOperationResolutionFact
}

// TaskSettlementDecision 描述是否允许结算以及实际采用的结果修订。
type TaskSettlementDecision struct {
	Allowed                   bool
	Idempotent                bool
	RejectedResultRevision    int64
	ReplacementOperationID    string
	ReplacementResultRevision int64
}

// TaskSettlementPolicy 在事务内提供纯操作结算决策。
type TaskSettlementPolicy func(TaskSettlementFacts) TaskSettlementDecision

// TaskOperationReviewFacts 是终态和恢复投影共用的事实视图。
type TaskOperationReviewFacts struct {
	TaskSource  string
	Operations  []TaskOperation
	Attempts    []TaskOperationAttemptFact
	Resolutions []TaskOperationResolutionFact
}

// TaskOperationReviewDecision 描述操作是否已结算以及阻塞完成的原因。
type TaskOperationReviewDecision struct {
	Settled          bool
	Blocker          string
	DispatchBlocked  bool
	AllowSupplement  bool
	HasKnownFailures bool
	RecoveryKind     string
	ReasonCode       string
	FailureCode      RunFailureCode
	CircuitBreaker   RunFailureCode
	Facts            *TaskResumeFacts
}

// TaskOperationReviewPolicy 在事务内提供纯操作阻塞判定。
type TaskOperationReviewPolicy func(TaskOperationReviewFacts) TaskOperationReviewDecision

func loadTaskSettlementFacts(ctx context.Context, q taskQueryer, task *ConversationTask, request TaskSettlementRequest) (TaskSettlementFacts, error) {
	facts := TaskSettlementFacts{
		TaskSource: task.Source, TaskWorkspacePath: task.WorkspacePath,
		TaskWorkspaceIdentity: task.WorkspaceIdentity, TaskRevision: task.Revision, Request: request,
	}
	operations, err := listTaskOperations(ctx, q, task.ConversationID, task.ID)
	if err != nil {
		return facts, err
	}
	facts.Operations = operations
	rows, err := q.QueryContext(ctx, `SELECT a.id,a.operation_id,a.run_id,a.task_revision,
		COALESCE(r.workspace_identity,''),COALESCE(o.scope,''),a.not_started,COALESCE(a.conflict_version,''),a.created_at
		FROM conversation_task_attempts a
		JOIN conversation_task_operations o ON o.id=a.operation_id
		JOIN runs r ON r.id=a.run_id
		WHERE o.task_id=? ORDER BY a.created_at,a.id`, task.ID)
	if err != nil {
		return facts, err
	}
	for rows.Next() {
		var attempt TaskOperationAttemptFact
		if err := rows.Scan(&attempt.ID, &attempt.OperationID, &attempt.RunID, &attempt.TaskRevision,
			&attempt.WorkspaceIdentity, &attempt.Scope, &attempt.NotStarted, &attempt.ConflictVersion, &attempt.CreatedAt); err != nil {
			rows.Close()
			return facts, err
		}
		facts.Attempts = append(facts.Attempts, attempt)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return facts, err
	}
	rows.Close()
	rows, err = q.QueryContext(ctx, `SELECT r.operation_id,r.decision,r.evidence,r.run_id,r.attempt_id,r.task_revision,r.created_at
		FROM conversation_task_operation_resolutions r
		JOIN conversation_task_operations o ON o.id=r.operation_id
		WHERE o.task_id=? ORDER BY r.task_revision,r.created_at,r.operation_id`, task.ID)
	if err != nil {
		return facts, err
	}
	defer rows.Close()
	for rows.Next() {
		var resolution TaskOperationResolutionFact
		if err := rows.Scan(&resolution.OperationID, &resolution.Decision, &resolution.Evidence,
			&resolution.RunID, &resolution.AttemptID, &resolution.TaskRevision, &resolution.CreatedAt); err != nil {
			return facts, err
		}
		facts.Resolutions = append(facts.Resolutions, resolution)
	}
	return facts, rows.Err()
}

// ReviewOperations 返回任务当前的操作阻塞与同键熔断决策，供恢复投影和显式续作共用。
func (r *ConversationTaskRepo) ReviewOperations(ctx context.Context, conversationID, taskID string) (TaskOperationReviewDecision, error) {
	if r.taskPolicy.Review == nil {
		return TaskOperationReviewDecision{}, ErrTaskPolicyRequired
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return TaskOperationReviewDecision{}, err
	}
	defer tx.Rollback()
	task, err := queryTask(ctx, tx, `t.conversation_id = ? AND t.id = ?`, conversationID, taskID)
	if err != nil {
		return TaskOperationReviewDecision{}, err
	}
	facts, err := loadTaskSettlementFacts(ctx, tx, task, TaskSettlementRequest{})
	if err != nil {
		return TaskOperationReviewDecision{}, err
	}
	return r.taskPolicy.Review(TaskOperationReviewFacts{
		TaskSource: task.Source, Operations: facts.Operations, Attempts: facts.Attempts, Resolutions: facts.Resolutions,
	}), tx.Commit()
}

// ReviewOperationsForRun 返回当前认领 Run 的操作政策；首次执行尚未建立任务时不阻塞。
func (r *WorkItemRepo) ReviewOperationsForRun(ctx context.Context, conversationID, runID string) (TaskOperationReviewDecision, error) {
	if r.taskPolicy.Review == nil {
		return TaskOperationReviewDecision{}, ErrTaskPolicyRequired
	}
	facts, err := r.ResumeFacts(ctx, conversationID, runID)
	if errors.Is(err, ErrNotFound) {
		return TaskOperationReviewDecision{}, nil
	}
	if err != nil {
		return TaskOperationReviewDecision{}, err
	}
	return r.taskPolicy.Review(TaskOperationReviewFacts{
		TaskSource: facts.Task.Source, Operations: facts.Operations, Attempts: facts.Attempts, Resolutions: facts.Resolutions,
	}), nil
}
