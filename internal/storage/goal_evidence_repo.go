package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// GoalCriterionSet 是某个 Goal 标准修订的不可变集合头记录。
type GoalCriterionSet struct {
	GoalID          string
	Revision        int64
	Source          string
	ConfirmedByUser bool
	Items           []GoalCriterionItem
	CreatedAt       time.Time
}

// GoalCriterionItem 是单个可验收标准项。
type GoalCriterionItem struct {
	GoalID            string
	CriterionRevision int64
	ID                string
	Text              string
	Required          bool
	Verification      string
	Status            string
}

// GoalEvidence 是标准项可追溯的业务证据，不包含诊断轨迹或模型自述。
type GoalEvidence struct {
	ID                string
	GoalID            string
	CriterionID       string
	CriterionRevision int64
	Kind              string
	RefID             string
	RunID             string
	Revision          int64
	Summary           string
	CreatedAt         time.Time
}

// GoalJudgedItem 记录当轮逐项理由与经领域层核对的证据引用。
type GoalJudgedItem struct {
	ID           string   `json:"id"`
	Status       string   `json:"status"`
	EvidenceRefs []string `json:"evidenceRefs"`
	Reason       string   `json:"reason"`
}

// GoalJudgment 保存一次 Judge 的逐项决策与理由。
type GoalJudgment struct {
	Items             []GoalJudgedItem
	GoalID            string
	CriterionRevision int64
	RunID             string
	Decision          string
	Reason            string
	CreatedAt         time.Time
}

// GoalEvidenceRepo 提供 Goal 标准、证据和 Judge 记录的数据访问。
type GoalEvidenceRepo struct{ db *sql.DB }

// NewGoalEvidenceRepo 创建 Goal 证据仓储。
func NewGoalEvidenceRepo(db *DB) *GoalEvidenceRepo { return &GoalEvidenceRepo{db: db.SQL} }

// SaveCriterionSet 在一个事务中保存标准修订及其条目。
func (r *GoalEvidenceRepo) SaveCriterionSet(ctx context.Context, set GoalCriterionSet) error {
	if set.GoalID == "" || set.Revision <= 0 || !validCriterionSource(set.Source) {
		return fmt.Errorf("invalid goal criterion set")
	}
	if set.CreatedAt.IsZero() {
		set.CreatedAt = time.Now().UTC()
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := r.saveCriterionSetTx(ctx, tx, set); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *GoalEvidenceRepo) saveCriterionSetTx(ctx context.Context, tx *sql.Tx, set GoalCriterionSet) error {
	if set.GoalID == "" || set.Revision <= 0 || !validCriterionSource(set.Source) {
		return fmt.Errorf("invalid goal criterion set")
	}
	if set.CreatedAt.IsZero() {
		set.CreatedAt = time.Now().UTC()
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO goal_criterion_sets
		(goal_id, revision, source, confirmed_by_user, created_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(goal_id, revision) DO UPDATE SET source = excluded.source, confirmed_by_user = excluded.confirmed_by_user`,
		set.GoalID, set.Revision, set.Source, set.ConfirmedByUser, set.CreatedAt); err != nil {
		return fmt.Errorf("save goal criterion set: %w", err)
	}
	return saveCriterionItems(ctx, tx, set)
}

func checkCriterionIdentity(item GoalCriterionItem, seen map[string]struct{}) error {
	if item.ID == "" || item.Text == "" {
		return fmt.Errorf("goal criterion id and text are required")
	}
	if _, ok := seen[item.ID]; ok {
		return fmt.Errorf("duplicate goal criterion id %q", item.ID)
	}
	seen[item.ID] = struct{}{}
	return nil
}

func saveCriterionItems(ctx context.Context, tx *sql.Tx, set GoalCriterionSet) error {
	seen := make(map[string]struct{}, len(set.Items))
	for _, item := range set.Items {
		if err := checkCriterionIdentity(item, seen); err != nil {
			return err
		}
		if item.Status == "" {
			item.Status = "pending"
		}
		if !validCriterionStatus(item.Status) {
			return fmt.Errorf("invalid goal criterion status %q", item.Status)
		}
		if item.Verification == "" {
			item.Verification = "auto"
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO goal_criterion_items
			(goal_id, criterion_revision, item_id, text, required, status, verification, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(goal_id, criterion_revision, item_id) DO UPDATE SET
			text = excluded.text, required = excluded.required, status = excluded.status, verification = excluded.verification, updated_at = excluded.updated_at`,
			set.GoalID, set.Revision, item.ID, item.Text, item.Required, item.Status, item.Verification, set.CreatedAt, set.CreatedAt); err != nil {
			return fmt.Errorf("save goal criterion item: %w", err)
		}
	}
	return nil
}

// GetCriterionSet 查询标准修订头记录及其条目。
func (r *GoalEvidenceRepo) GetCriterionSet(ctx context.Context, goalID string, revision int64) (*GoalCriterionSet, error) {
	if goalID == "" || revision <= 0 {
		return nil, ErrNotFound
	}
	set := &GoalCriterionSet{GoalID: goalID, Revision: revision}
	err := r.db.QueryRowContext(ctx, `SELECT goal_id, revision, source, confirmed_by_user, created_at
		FROM goal_criterion_sets WHERE goal_id = ? AND revision = ?`, goalID, revision).
		Scan(&set.GoalID, &set.Revision, &set.Source, &set.ConfirmedByUser, &set.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	set.Items, err = r.ListCriteria(ctx, goalID, revision)
	if err != nil {
		return nil, err
	}
	return set, nil
}

// ListCriteria 按稳定条目 ID 顺序返回指定标准修订。
func (r *GoalEvidenceRepo) ListCriteria(ctx context.Context, goalID string, revision int64) ([]GoalCriterionItem, error) {
	if goalID == "" || revision <= 0 {
		return nil, nil
	}
	rows, err := r.db.QueryContext(ctx, `SELECT goal_id, criterion_revision, item_id, text, required, status, verification
		FROM goal_criterion_items WHERE goal_id = ? AND criterion_revision = ? ORDER BY item_id`, goalID, revision)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GoalCriterionItem
	for rows.Next() {
		var item GoalCriterionItem
		var required int
		if err := rows.Scan(&item.GoalID, &item.CriterionRevision, &item.ID, &item.Text, &required, &item.Status, &item.Verification); err != nil {
			return nil, err
		}
		item.Required = required == 1
		out = append(out, item)
	}
	return out, rows.Err()
}

// UpdateCriterionStatus 更新指定标准修订中单项的状态。
func (r *GoalEvidenceRepo) UpdateCriterionStatus(ctx context.Context, goalID string, revision int64, itemID, status string) error {
	if goalID == "" || revision <= 0 || itemID == "" || !validCriterionStatus(status) {
		return fmt.Errorf("invalid goal criterion status update")
	}
	res, err := r.db.ExecContext(ctx, `UPDATE goal_criterion_items SET status = ?, updated_at = CURRENT_TIMESTAMP
		WHERE goal_id = ? AND criterion_revision = ? AND item_id = ?`, status, goalID, revision, itemID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// AppendEvidence 幂等追加一条业务证据。
func (r *GoalEvidenceRepo) AppendEvidence(ctx context.Context, evidence GoalEvidence) error {
	if evidence.ID == "" {
		evidence.ID = uuid.NewString()
	}
	if evidence.GoalID == "" || evidence.CriterionRevision <= 0 || evidence.RefID == "" || !validEvidenceKind(evidence.Kind) {
		return fmt.Errorf("invalid goal evidence")
	}
	if evidence.Kind == "user_confirmation" && evidence.CriterionID == "" {
		return fmt.Errorf("user confirmation requires a criterion id")
	}
	if evidence.CreatedAt.IsZero() {
		evidence.CreatedAt = time.Now().UTC()
	}
	if evidence.CriterionID != "" {
		var exists int
		if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM goal_criterion_items
			WHERE goal_id = ? AND criterion_revision = ? AND item_id = ?`, evidence.GoalID, evidence.CriterionRevision, evidence.CriterionID).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return ErrNotFound
		}
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO goal_evidence
		(id, goal_id, criterion_id, criterion_revision, kind, ref_id, run_id, revision, summary, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(goal_id, criterion_id, criterion_revision, kind, ref_id, run_id) DO NOTHING`,
		evidence.ID, evidence.GoalID, evidence.CriterionID, evidence.CriterionRevision, evidence.Kind,
		evidence.RefID, evidence.RunID, evidence.Revision, evidence.Summary, evidence.CreatedAt)
	if err != nil {
		return fmt.Errorf("append goal evidence: %w", err)
	}
	return nil
}

// ListEvidence 按标准条目、创建时间和 ID 稳定排序。
func (r *GoalEvidenceRepo) ListEvidence(ctx context.Context, goalID string, criterionRevision int64) ([]GoalEvidence, error) {
	if goalID == "" || criterionRevision <= 0 {
		return nil, nil
	}
	rows, err := r.db.QueryContext(ctx, `SELECT id, goal_id, criterion_id, criterion_revision, kind, ref_id,
		COALESCE(run_id, ''), revision, COALESCE(summary, ''), created_at
		FROM goal_evidence WHERE goal_id = ? AND criterion_revision = ?
		ORDER BY criterion_id, created_at, id`, goalID, criterionRevision)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GoalEvidence
	for rows.Next() {
		var evidence GoalEvidence
		if err := rows.Scan(&evidence.ID, &evidence.GoalID, &evidence.CriterionID, &evidence.CriterionRevision,
			&evidence.Kind, &evidence.RefID, &evidence.RunID, &evidence.Revision, &evidence.Summary, &evidence.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, evidence)
	}
	return out, rows.Err()
}

// ConfirmCriterion 在事务中记录用户确认证据并把未知标准项标为满足。
func (r *GoalEvidenceRepo) ConfirmCriterion(ctx context.Context, goalID string, criterionRevision int64, itemID string, goalRevision int64) error {
	if goalID == "" || criterionRevision <= 0 || itemID == "" {
		return fmt.Errorf("invalid goal criterion confirmation")
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := advanceReviewRevision(ctx, tx, goalID, criterionRevision, goalRevision); err != nil {
		return err
	}
	if err := requireUnknownCriterion(ctx, tx, goalID, criterionRevision, itemID); err != nil {
		return err
	}
	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx, `INSERT INTO goal_evidence
		(id, goal_id, criterion_id, criterion_revision, kind, ref_id, run_id, revision, summary, created_at)
		VALUES (?, ?, ?, ?, 'user_confirmation', ?, '', ?, ?, ?)
		ON CONFLICT(goal_id, criterion_id, criterion_revision, kind, ref_id, run_id) DO NOTHING`,
		uuid.NewString(), goalID, itemID, criterionRevision, itemID, goalRevision, "用户已确认此项达成", now); err != nil {
		return fmt.Errorf("append user confirmation evidence: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE goal_criterion_items SET status = 'satisfied', updated_at = ?
		WHERE goal_id = ? AND criterion_revision = ? AND item_id = ? AND status = 'unknown'`, now, goalID, criterionRevision, itemID); err != nil {
		return err
	}
	return tx.Commit()
}

func requireUnknownCriterion(ctx context.Context, tx *sql.Tx, goalID string, criterionRevision int64, itemID string) error {
	var status string
	if err := tx.QueryRowContext(ctx, `SELECT i.status FROM goal_criterion_items i
		JOIN goals g ON g.id = i.goal_id AND g.criterion_revision = i.criterion_revision
		WHERE i.goal_id = ? AND i.criterion_revision = ? AND i.item_id = ?
			AND g.status = ? AND g.schema_version = 2 AND i.required = 1 AND i.verification = 'manual'
			AND NOT EXISTS (
				SELECT 1 FROM goal_criterion_items pending
				WHERE pending.goal_id = i.goal_id AND pending.criterion_revision = i.criterion_revision
					AND pending.required = 1 AND pending.status != 'satisfied'
					AND NOT (pending.verification = 'manual' AND pending.status = 'unknown')
			)`, goalID, criterionRevision, itemID, GoalAwaitingReview).Scan(&status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if status != "unknown" {
		return ErrGoalConflict
	}
	return nil
}

func advanceReviewRevision(ctx context.Context, tx *sql.Tx, goalID string, criterionRevision, goalRevision int64) error {
	res, err := tx.ExecContext(ctx, `UPDATE goals SET revision=revision+1, updated_at=CURRENT_TIMESTAMP
  WHERE id = ? AND revision = ? AND criterion_revision = ? AND status = ?`, goalID, goalRevision, criterionRevision, GoalAwaitingReview)
	if err != nil {
		return fmt.Errorf("更新人工确认修订: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("读取确认修订结果: %w", err)
	}
	if n != 1 {
		return ErrGoalConflict
	}
	return nil
}

// LatestJudgment 返回指定标准修订最近一次 Judge 结果。
func (r *GoalEvidenceRepo) LatestJudgment(ctx context.Context, goalID string, criterionRevision int64) (*GoalJudgment, error) {
	if goalID == "" || criterionRevision <= 0 {
		return nil, nil
	}
	var judgment GoalJudgment
	var items string
	err := r.db.QueryRowContext(ctx, `SELECT goal_id, criterion_revision, run_id, decision, reason, created_at, items_json
		FROM goal_judgments WHERE goal_id = ? AND criterion_revision = ?
		ORDER BY created_at DESC, run_id DESC LIMIT 1`, goalID, criterionRevision).
		Scan(&judgment.GoalID, &judgment.CriterionRevision, &judgment.RunID, &judgment.Decision, &judgment.Reason, &judgment.CreatedAt, &items)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(items), &judgment.Items); err != nil {
		return nil, fmt.Errorf("解析逐项验收记录: %w", err)
	}
	return &judgment, nil
}

func validateJudgment(judgment GoalJudgment) error {
	if judgment.GoalID == "" || judgment.CriterionRevision <= 0 || judgment.RunID == "" || judgment.Reason == "" {
		return fmt.Errorf("invalid goal judgment")
	}
	if judgment.Decision != "continue" && judgment.Decision != "awaiting_review" {
		return fmt.Errorf("invalid goal judgment decision %q", judgment.Decision)
	}
	return nil
}

// SaveJudgment 将同一 Run 的逐项结论和整体判断一并提交。
func (r *GoalEvidenceRepo) SaveJudgment(ctx context.Context, judgment GoalJudgment) error {
	if err := validateJudgment(judgment); err != nil {
		return err
	}
	if judgment.CreatedAt.IsZero() {
		judgment.CreatedAt = time.Now().UTC()
	}
	items, err := json.Marshal(judgment.Items)
	if err != nil {
		return fmt.Errorf("生成逐项验收记录: %w", err)
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := writeJudgmentItems(ctx, tx, judgment); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO goal_judgments
		(goal_id, criterion_revision, run_id, decision, reason, created_at, items_json) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(goal_id, criterion_revision, run_id) DO UPDATE SET
		decision = excluded.decision, reason = excluded.reason, created_at = excluded.created_at, items_json = excluded.items_json`,
		judgment.GoalID, judgment.CriterionRevision, judgment.RunID, judgment.Decision, judgment.Reason, judgment.CreatedAt, string(items))
	if err != nil {
		return fmt.Errorf("save goal judgment: %w", err)
	}
	return tx.Commit()
}

func writeJudgmentItems(ctx context.Context, tx *sql.Tx, j GoalJudgment) error {
	for _, item := range j.Items {
		res, err := tx.ExecContext(ctx, `UPDATE goal_criterion_items SET status = ?, updated_at = ?
			WHERE goal_id = ? AND criterion_revision = ? AND item_id = ?`, item.Status, j.CreatedAt, j.GoalID, j.CriterionRevision, item.ID)
		if err != nil {
			return fmt.Errorf("更新验收标准: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrNotFound
		}
	}
	return nil
}

func validCriterionSource(source string) bool {
	return source == "user" || source == "agent" || source == "mixed"
}

func validCriterionStatus(status string) bool {
	return status == "pending" || status == "satisfied" || status == "unknown"
}

func validEvidenceKind(kind string) bool {
	switch kind {
	case "run_verification", "file", "artifact", "work_item", "user_confirmation":
		return true
	default:
		return false
	}
}
