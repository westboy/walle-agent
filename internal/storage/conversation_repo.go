package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ErrNotFound 表示记录不存在。
var ErrNotFound = errors.New("record not found")

var (
	// ErrInvalidConversationPage 表示会话分页范围或参数不受支持。
	ErrInvalidConversationPage = errors.New("invalid conversation page request")
	// ErrInvalidConversationCursor 表示游标损坏或不属于当前查询范围。
	ErrInvalidConversationCursor = errors.New("invalid conversation cursor")
)

const (
	// DefaultConversationPageLimit 是侧栏默认每页条数。
	DefaultConversationPageLimit = 10
	// MaxConversationPageLimit 防止调用方一次读取过多会话。
	MaxConversationPageLimit = 50

	// ConversationPageDialogues 只查询未归属项目的独立对话。
	ConversationPageDialogues = "dialogues"
	// ConversationPageProject 只查询指定项目内的对话。
	ConversationPageProject = "project"
	// ConversationPageSearch 按展示标题搜索全部未归档对话。
	ConversationPageSearch = "search"
	// ConversationPageRecentVisible 查询当前打开项目与独立对话中的最近一条。
	ConversationPageRecentVisible = "recent_visible"
)

// ConversationPageFilter 描述一次会话游标分页查询。
type ConversationPageFilter struct {
	Scope      string
	ProjectID  string
	ProjectIDs []string
	Query      string
	Cursor     string
	Limit      int
}

// ConversationPage 是会话分页结果；NextCursor 仅在 HasMore 为真时非空。
type ConversationPage struct {
	Items      []Conversation
	NextCursor string
	HasMore    bool
}

type conversationPageCursor struct {
	Version int       `json:"v"`
	Filter  string    `json:"f"`
	Pinned  bool      `json:"p"`
	Updated time.Time `json:"u"`
	ID      string    `json:"i"`
}

// ConversationRepo 会话数据访问。
type ConversationRepo struct{ db *sql.DB }

// NewConversationRepo 创建会话 repo。
func NewConversationRepo(db *DB) *ConversationRepo { return &ConversationRepo{db: db.SQL} }

// Create 插入会话；ID/时间自动填充，PresetID 缺省 standard。
func (r *ConversationRepo) Create(ctx context.Context, c *Conversation) error {
	return insertConversation(ctx, r.db, c)
}

type conversationQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// CreateOrReuseEmpty 在独立对话区创建会话；已有空对话时复用并按本次请求刷新模型与预设。
func (r *ConversationRepo) CreateOrReuseEmpty(ctx context.Context, c *Conversation) (*Conversation, error) {
	if c.ProjectID != "" {
		return nil, fmt.Errorf("dialogues scope requires empty project id")
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	existing, err := findEmptyConversation(ctx, tx, "")
	if err == nil {
		if err := refreshReusedConversation(ctx, tx, existing, c); err != nil {
			return nil, err
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return existing, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if err := insertConversation(ctx, tx, c); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return c, nil
}

// findEmptyConversation 返回作用域内最近更新的空对话；projectID 为空表示独立对话区。
func findEmptyConversation(ctx context.Context, q conversationQueryer, projectID string) (*Conversation, error) {
	query := `SELECT ` + conversationColumns + ` FROM conversations c WHERE ` + conversationEmptyCondition
	args := []any{}
	if strings.TrimSpace(projectID) == "" {
		query += ` AND c.project_id IS NULL`
	} else {
		query += ` AND c.project_id = ?`
		args = append(args, projectID)
	}
	query += ` ORDER BY c.updated_at DESC, c.id DESC LIMIT 1`
	c, err := scanConversationColumns(q.QueryRowContext(ctx, query, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find empty conversation: %w", err)
	}
	return c, nil
}

func scanConversationColumns(row interface{ Scan(...any) error }) (*Conversation, error) {
	var c Conversation
	if err := row.Scan(&c.ID, &c.Title, &c.ModelID, &c.SystemPrompt, &c.ProjectID, &c.WorkspacePath,
		&c.WorkspaceMode, &c.WorkspaceIdentity, &c.PresetID, &c.CreatedAt, &c.UpdatedAt, &c.Pinned, &c.Archived, &c.CompareGroupID); err != nil {
		return nil, err
	}
	return &c, nil
}

// refreshReusedConversation 让复用的空对话与本次新建请求的模型、预设一致，并排到列表最前。
func refreshReusedConversation(ctx context.Context, tx *sql.Tx, existing, requested *Conversation) error {
	if _, err := tx.ExecContext(ctx, `UPDATE conversations
		SET model_id = ?, preset_id = ?, updated_at = CURRENT_TIMESTAMP
		WHERE id = ?`, requested.ModelID, requested.PresetID, existing.ID); err != nil {
		return fmt.Errorf("refresh reused conversation: %w", err)
	}
	existing.ModelID = requested.ModelID
	existing.PresetID = requested.PresetID
	existing.UpdatedAt = time.Now().UTC()
	return nil
}

// SetWorkspaceIdentity 为升级前身份为空的会话回填主根身份；并发或绑定变化时拒绝静默覆盖。
func (r *ConversationRepo) SetWorkspaceIdentity(ctx context.Context, conversationID, mode, path, identity string) error {
	if identity == "" {
		return ErrWorkspaceIdentityRequired
	}
	result, err := r.db.ExecContext(ctx, `UPDATE conversations
		SET workspace_identity = ?
		WHERE id = ? AND workspace_mode = ? AND workspace_path = ? AND workspace_identity = ''`,
		identity, conversationID, mode, path)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n == 1 {
		return nil
	}
	conversation, err := r.Get(ctx, conversationID)
	if err != nil {
		return err
	}
	if conversation.WorkspaceMode != mode || conversation.WorkspacePath != path || conversation.WorkspaceIdentity != identity {
		return ErrTaskConflict
	}
	return nil
}

func insertConversation(ctx context.Context, db statementExecutor, c *Conversation) error {
	if c.ID == "" {
		c.ID = uuid.NewString()
	}
	now := time.Now().UTC()
	if c.CreatedAt.IsZero() {
		c.CreatedAt = now
	}
	c.UpdatedAt = now
	if c.PresetID == "" {
		c.PresetID = "standard"
	}
	if c.WorkspaceMode == "" {
		c.WorkspaceMode = WorkspaceUnbound
	}
	_, err := db.ExecContext(ctx, `INSERT INTO conversations
		(id, title, model_id, system_prompt, project_id, workspace_path, workspace_mode, workspace_identity, preset_id, created_at, updated_at, pinned, archived, compare_group_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.Title, c.ModelID, c.SystemPrompt, nullIfEmpty(c.ProjectID), c.WorkspacePath, c.WorkspaceMode, c.WorkspaceIdentity, c.PresetID, c.CreatedAt, c.UpdatedAt, c.Pinned, c.Archived, c.CompareGroupID)
	if err != nil {
		return fmt.Errorf("insert conversation: %w", err)
	}
	return nil
}

func nullIfEmpty(value string) any {
	if value == "" {
		return nil
	}
	return value
}

const conversationTitleLimit = 30

// ConversationTitle 取首个非空行，按 Unicode 字符截断，与命令行入口共用。
func ConversationTitle(prompt string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(prompt), "\n")
	first = strings.TrimSpace(first)
	n := 0
	for i := range first {
		if n == conversationTitleLimit {
			return first[:i] + "…"
		}
		n++
	}
	return first
}

const placeholderTitle = `c.title IN ('', '新会话', '新对话')`

// 展示标题优先取手动名称；占位标题读取首个目标或首条普通用户消息。
// 列表与搜索共用同一表达式，避免分页结果和搜索命中标题不一致。
const conversationTitleExpression = `CASE WHEN ` + placeholderTitle + ` THEN (
		SELECT substr(ltrim(prompt, char(9,10,13,32,12288)), 1, ?) FROM (
			SELECT * FROM (
				SELECT objective AS prompt, created_at FROM goals WHERE conversation_id = c.id
				ORDER BY created_at, rowid LIMIT 1
			)
			UNION ALL
			SELECT * FROM (
				SELECT COALESCE(NULLIF(p.content,''), (
					SELECT CASE WHEN COUNT(*) = 0 THEN NULL
						WHEN MIN(width) > 0 THEN '图片 · ' || COUNT(*) || ' 张'
						WHEN COUNT(*) = 1 THEN MIN(name) ELSE '附件 · ' || COUNT(*) || ' 个' END
					FROM chat_attachments WHERE message_id=m.id
				)), m.created_at FROM messages m
				JOIN message_parts p ON p.message_id = m.id
				WHERE m.conversation_id = c.id AND m.role = 'user' AND p.type = 'text'
				AND ` + visibleConversationMessageSQL + `
				ORDER BY m.created_at, m.rowid, p.seq LIMIT 1
			)
		) ORDER BY created_at LIMIT 1
	) END`

const conversationColumns = `id, title, model_id, system_prompt, COALESCE(project_id, ''), workspace_path, workspace_mode, workspace_identity,
	preset_id, created_at, updated_at, pinned, archived, compare_group_id`

const conversationSelect = `SELECT ` + conversationColumns + `,
	` + conversationTitleExpression + `
	FROM conversations c`

// conversationEmptyCondition 限定可复用的空对话：未归档、非对比影子，且没有消息、目标、会话任务、Run 或计划记录。
const conversationEmptyCondition = `c.archived = 0 AND c.compare_group_id = ''
	AND NOT EXISTS (SELECT 1 FROM messages m WHERE m.conversation_id = c.id)
	AND NOT EXISTS (SELECT 1 FROM goals g WHERE g.conversation_id = c.id)
	AND NOT EXISTS (SELECT 1 FROM conversation_tasks t WHERE t.conversation_id = c.id)
	AND NOT EXISTS (SELECT 1 FROM runs r WHERE r.conversation_id = c.id)
	AND NOT EXISTS (SELECT 1 FROM plans p WHERE p.conversation_id = c.id)`

const conversationSummarySelect = `SELECT c.id, c.title, ` + conversationTitleExpression + ` AS derived_title, c.model_id,
	COALESCE(c.project_id, ''), c.workspace_path, c.workspace_mode, c.workspace_identity, c.preset_id, c.updated_at, c.pinned,
	COALESCE(t.id, ''), COALESCE(` + conversationTaskStateExpression + `, ''), COALESCE(t.revision, 0)
	FROM conversations c
	LEFT JOIN conversation_tasks t ON t.id = (
		SELECT id FROM conversation_tasks WHERE conversation_id = c.id ORDER BY updated_at DESC, id ASC LIMIT 1
	)`

func scanConversation(row interface{ Scan(...any) error }) (*Conversation, error) {
	var c Conversation
	var prompt sql.NullString
	if err := row.Scan(&c.ID, &c.Title, &c.ModelID, &c.SystemPrompt, &c.ProjectID, &c.WorkspacePath,
		&c.WorkspaceMode, &c.WorkspaceIdentity, &c.PresetID, &c.CreatedAt, &c.UpdatedAt, &c.Pinned, &c.Archived, &c.CompareGroupID, &prompt); err != nil {
		return nil, err
	}
	if title := ConversationTitle(prompt.String); title != "" {
		c.Title = title
	}
	return &c, nil
}

// List 返回未归档会话：置顶优先，其余按更新时间倒序。
func (r *ConversationRepo) List(ctx context.Context) ([]Conversation, error) {
	rows, err := r.db.QueryContext(ctx, conversationSelect+` WHERE archived = 0 ORDER BY pinned DESC, updated_at DESC`, conversationTitleLimit+1)
	if err != nil {
		return nil, fmt.Errorf("query conversations: %w", err)
	}
	defer rows.Close()
	var out []Conversation
	for rows.Next() {
		c, err := scanConversation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

func scanConversationSummary(row interface{ Scan(...any) error }) (*Conversation, error) {
	var c Conversation
	var derivedTitle sql.NullString
	if err := row.Scan(&c.ID, &c.Title, &derivedTitle, &c.ModelID, &c.ProjectID, &c.WorkspacePath,
		&c.WorkspaceMode, &c.WorkspaceIdentity, &c.PresetID, &c.UpdatedAt, &c.Pinned,
		&c.LatestTaskID, &c.LatestTaskStatus, &c.LatestTaskRevision); err != nil {
		return nil, err
	}
	if title := ConversationTitle(derivedTitle.String); title != "" {
		c.Title = title
	}
	return &c, nil
}

// ListPage 按置顶、更新时间与 ID 的稳定游标读取会话摘要，不解析工作区。
func (r *ConversationRepo) ListPage(ctx context.Context, filter ConversationPageFilter) (ConversationPage, error) {
	limit := filter.Limit
	if limit == 0 {
		limit = DefaultConversationPageLimit
	}
	if limit < 1 || limit > MaxConversationPageLimit {
		return ConversationPage{}, fmt.Errorf("%w: limit must be between 1 and %d", ErrInvalidConversationPage, MaxConversationPageLimit)
	}

	scope := strings.TrimSpace(filter.Scope)
	projectID := strings.TrimSpace(filter.ProjectID)
	query := strings.TrimSpace(filter.Query)
	projectIDs := normalizeConversationProjectIDs(filter.ProjectIDs)
	where := ` WHERE c.archived = 0`
	args := []any{conversationTitleLimit + 1}

	switch scope {
	case ConversationPageDialogues:
		where += ` AND c.project_id IS NULL`
	case ConversationPageProject:
		if projectID == "" {
			return ConversationPage{}, fmt.Errorf("%w: project id is required", ErrInvalidConversationPage)
		}
		where += ` AND c.project_id = ?`
		args = append(args, projectID)
	case ConversationPageSearch:
		if query == "" {
			return ConversationPage{}, fmt.Errorf("%w: search query is required", ErrInvalidConversationPage)
		}
		pattern := "%" + escapeConversationLike(query) + "%"
		where += ` AND (c.title LIKE ? ESCAPE '\' OR (` + placeholderTitle + ` AND (
			EXISTS (SELECT 1 FROM goals g WHERE g.conversation_id = c.id AND g.objective LIKE ? ESCAPE '\')
			OR EXISTS (SELECT 1 FROM messages m JOIN message_parts p ON p.message_id = m.id
				WHERE m.conversation_id = c.id AND m.role = 'user' AND p.type = 'text' AND p.content LIKE ? ESCAPE '\'
				AND ` + visibleConversationMessageSQL + `)
		)))`
		args = append(args, pattern, pattern, pattern)
	case ConversationPageRecentVisible:
		where += ` AND (c.project_id IS NULL`
		if len(projectIDs) > 0 {
			where += ` OR c.project_id IN (` + conversationPlaceholders(len(projectIDs)) + `)`
			for _, id := range projectIDs {
				args = append(args, id)
			}
		}
		where += `)`
	default:
		return ConversationPage{}, fmt.Errorf("%w: unsupported scope %q", ErrInvalidConversationPage, scope)
	}

	filterKey := conversationPageFilterKey(scope, projectID, query, projectIDs)
	if strings.TrimSpace(filter.Cursor) != "" {
		cursor, err := decodeConversationPageCursor(filter.Cursor)
		if err != nil {
			return ConversationPage{}, err
		}
		if cursor.Filter != filterKey {
			return ConversationPage{}, fmt.Errorf("%w: cursor does not match query scope", ErrInvalidConversationCursor)
		}
		where += ` AND (c.pinned < ? OR (c.pinned = ? AND c.updated_at < ?)
			OR (c.pinned = ? AND c.updated_at = ? AND c.id < ?))`
		args = append(args, cursor.Pinned, cursor.Pinned, cursor.Updated, cursor.Pinned, cursor.Updated, cursor.ID)
	}

	querySQL := conversationSummarySelect + where + ` ORDER BY c.pinned DESC, c.updated_at DESC, c.id DESC LIMIT ?`
	args = append(args, limit+1)
	rows, err := r.db.QueryContext(ctx, querySQL, args...)
	if err != nil {
		return ConversationPage{}, fmt.Errorf("query conversation page: %w", err)
	}
	defer rows.Close()

	items := make([]Conversation, 0, limit+1)
	for rows.Next() {
		conversation, err := scanConversationSummary(rows)
		if err != nil {
			return ConversationPage{}, err
		}
		items = append(items, *conversation)
	}
	if err := rows.Err(); err != nil {
		return ConversationPage{}, err
	}

	page := ConversationPage{Items: items, HasMore: len(items) > limit}
	if page.HasMore {
		page.Items = items[:limit]
		last := page.Items[len(page.Items)-1]
		page.NextCursor, err = encodeConversationPageCursor(conversationPageCursor{
			Version: 1,
			Filter:  filterKey,
			Pinned:  last.Pinned,
			Updated: last.UpdatedAt,
			ID:      last.ID,
		})
		if err != nil {
			return ConversationPage{}, err
		}
	}
	return page, nil
}

func normalizeConversationProjectIDs(ids []string) []string {
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func conversationPlaceholders(count int) string {
	if count <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", count), ",")
}

func conversationPageFilterKey(scope, projectID, query string, projectIDs []string) string {
	raw := strings.Join([]string{scope, projectID, query, strings.Join(projectIDs, "\x00")}, "\x1f")
	return fmt.Sprintf("%x", sha256.Sum256([]byte(raw)))
}

func escapeConversationLike(value string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(value)
}

func encodeConversationPageCursor(cursor conversationPageCursor) (string, error) {
	payload, err := json.Marshal(cursor)
	if err != nil {
		return "", fmt.Errorf("encode conversation cursor: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(payload), nil
}

func decodeConversationPageCursor(value string) (conversationPageCursor, error) {
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(value))
	if err != nil {
		return conversationPageCursor{}, fmt.Errorf("%w: %v", ErrInvalidConversationCursor, err)
	}
	var cursor conversationPageCursor
	if err := json.Unmarshal(payload, &cursor); err != nil {
		return conversationPageCursor{}, fmt.Errorf("%w: %v", ErrInvalidConversationCursor, err)
	}
	if cursor.Version != 1 || cursor.Filter == "" || cursor.ID == "" || cursor.Updated.IsZero() {
		return conversationPageCursor{}, ErrInvalidConversationCursor
	}
	return cursor, nil
}

// ListSummaries 返回全部未归档会话的轻量摘要，仅供任务创建等显式选择场景使用。
func (r *ConversationRepo) ListSummaries(ctx context.Context) ([]Conversation, error) {
	rows, err := r.db.QueryContext(ctx, conversationSummarySelect+` WHERE c.archived = 0 ORDER BY c.pinned DESC, c.updated_at DESC, c.id DESC`, conversationTitleLimit+1)
	if err != nil {
		return nil, fmt.Errorf("query conversation summaries: %w", err)
	}
	defer rows.Close()
	out := make([]Conversation, 0)
	for rows.Next() {
		conversation, err := scanConversationSummary(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *conversation)
	}
	return out, rows.Err()
}

// Get 按 ID 查会话；不存在返回 ErrNotFound。
func (r *ConversationRepo) Get(ctx context.Context, id string) (*Conversation, error) {
	c, err := scanConversation(r.db.QueryRowContext(ctx, conversationSelect+` WHERE id = ?`, conversationTitleLimit+1, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return c, err
}

// SettingAITitle 控制新对话是否允许额外的首轮标题摘要请求。
const SettingAITitle = "chat.aiTitle"

const titleSummaryEnabled = placeholderTitle + ` AND c.archived = 0 AND EXISTS (
	SELECT 1 FROM settings WHERE key = ? AND value = 'true')`

// TitleSummaryInput 只为首个普通对话请求读取少量用户文字。没有文字时仍可概括公开回复。
func (r *ConversationRepo) TitleSummaryInput(ctx context.Context, id, runID string) (string, bool, error) {
	var text string
	err := r.db.QueryRowContext(ctx, `SELECT COALESCE((
		SELECT substr(content, 1, 512) FROM message_parts
		WHERE message_id = r.user_message_id AND type = 'text' ORDER BY seq LIMIT 1
	), '') FROM conversations c JOIN runs r ON r.conversation_id = c.id
	WHERE c.id = ? AND r.id = ? AND r.source = ? AND r.status = ?
	AND `+titleSummaryEnabled+` AND r.user_message_id = (
		SELECT m.id FROM messages m WHERE m.conversation_id = c.id AND m.role = 'user'
		AND `+visibleConversationMessageSQL+`
		ORDER BY m.created_at, m.rowid LIMIT 1
	)`, id, runID, RunSourceChat, RunDone, SettingAITitle).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return text, err == nil, err
}

// SaveSummaryTitle 写入前再次核对用户选择和占位标题，不把后台摘要算作对话活动。
func (r *ConversationRepo) SaveSummaryTitle(ctx context.Context, id, title string) (bool, error) {
	res, err := r.db.ExecContext(ctx, `UPDATE conversations AS c SET title = ? WHERE c.id = ? AND `+titleSummaryEnabled, title, id, SettingAITitle)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// Rename 重命名会话并刷新 updated_at。
func (r *ConversationRepo) Rename(ctx context.Context, id, title string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE conversations SET title = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, title, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetPinned 设置或取消置顶。
func (r *ConversationRepo) SetPinned(ctx context.Context, id string, pinned bool) error {
	res, err := r.db.ExecContext(ctx, `UPDATE conversations SET pinned = ? WHERE id = ?`, pinned, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetModel 更新会话绑定模型并刷新 updated_at（对比接力切换模型用，M5 T4）。
func (r *ConversationRepo) SetModel(ctx context.Context, id, modelRef string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE conversations SET model_id = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, modelRef, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetPreset 保存会话选择的执行预设；选择预设不改变会话的活动时间。
func (r *ConversationRepo) SetPreset(ctx context.Context, id, presetID string) error {
	result, err := r.db.ExecContext(ctx, `UPDATE conversations SET preset_id = ? WHERE id = ?`, presetID, id)
	if err != nil {
		return fmt.Errorf("update conversation preset: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("count updated conversation presets: %w", err)
	}
	if changed == 0 {
		return ErrNotFound
	}
	return nil
}

// Delete 级联删除消息与片段（foreign_keys=ON）。
// Delete 删除会话（级联删除消息与片段，依赖 foreign_keys=ON）。
func (r *ConversationRepo) Delete(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM conversations WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Touch 刷新会话更新时间。
// Touch 刷新会话更新时间（一次生成结束时调用）。
func (r *ConversationRepo) Touch(ctx context.Context, id string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE conversations SET updated_at = CURRENT_TIMESTAMP WHERE id = ?`, id)
	return err
}
