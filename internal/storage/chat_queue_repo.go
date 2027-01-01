package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ChatInputQueueRepo 负责对话输入队列、顺序、租约和附件归属的持久化；不发布事件（§5.2、§5.12）。
type ChatInputQueueRepo struct {
	db      *sql.DB
	msgRepo *MessageRepo
}

// NewChatInputQueueRepo 创建队列仓储；msgRepo 用于复用已配置的附件对象存储清理。
func NewChatInputQueueRepo(db *DB, msgRepo *MessageRepo) *ChatInputQueueRepo {
	if msgRepo == nil {
		msgRepo = NewMessageRepo(db)
	}
	return &ChatInputQueueRepo{db: db.SQL, msgRepo: msgRepo}
}

const chatQueueItemColumns = `id,conversation_id,request_id,request_digest,delivery,steer_batch_id,state,position,revision,
	content,model_ref,preset_id,reasoning_effort,approval_mode,full_access_session_id,target_run_id,task_id,task_action,
	expected_task_revision,lease_token,COALESCE(run_id,''),reason_code,created_at,updated_at`

func scanChatQueueItem(row interface{ Scan(...any) error }) (ChatQueueItem, error) {
	var item ChatQueueItem
	err := row.Scan(&item.ID, &item.ConversationID, &item.RequestID, &item.RequestDigest, &item.Delivery, &item.SteerBatchID,
		&item.State, &item.Position, &item.Revision, &item.Content, &item.ModelRef, &item.PresetID, &item.ReasoningEffort,
		&item.ApprovalMode, &item.FullAccessSessionID, &item.TargetRunID, &item.TaskID, &item.TaskAction,
		&item.ExpectedTaskRevision, &item.LeaseToken, &item.RunID, &item.ReasonCode, &item.CreatedAt, &item.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return item, ErrNotFound
	}
	return item, err
}

type chatQueueRequestPayload struct {
	ConversationID       string   `json:"conversationId"`
	Delivery             string   `json:"delivery"`
	SteerBatchID         string   `json:"steerBatchId"`
	TargetRunID          string   `json:"targetRunId"`
	Content              string   `json:"content"`
	ModelRef             string   `json:"modelRef"`
	PresetID             string   `json:"presetId"`
	ReasoningEffort      string   `json:"reasoningEffort"`
	ApprovalMode         string   `json:"approvalMode"`
	FullAccessSessionID  string   `json:"fullAccessSessionId"`
	TaskID               string   `json:"taskId"`
	TaskAction           string   `json:"taskAction"`
	ExpectedTaskRevision int64    `json:"expectedTaskRevision"`
	Attachments          []string `json:"attachments"`
}

func chatQueueRequestPayloadFor(input SubmitChatQueueItemInput) chatQueueRequestPayload {
	delivery := normalizeChatQueueDelivery(input.Delivery)
	batchID := input.SteerBatchID
	if delivery == string(ChatQueueDeliverySteer) && batchID == "" {
		batchID = input.TargetRunID
	}
	return chatQueueRequestPayload{
		ConversationID: input.ConversationID, Delivery: delivery, SteerBatchID: batchID, TargetRunID: input.TargetRunID,
		Content: input.Content, ModelRef: input.ModelRef, PresetID: input.PresetID, ReasoningEffort: input.ReasoningEffort,
		ApprovalMode: input.ApprovalMode, FullAccessSessionID: input.FullAccessSessionID, TaskID: input.TaskID,
		TaskAction: input.TaskAction, ExpectedTaskRevision: input.ExpectedTaskRevision,
		Attachments: append([]string{}, input.AttachmentIDs...),
	}
}

// ChatQueueRequestDigest 计算入队请求的规范化 SHA-256 摘要，用于 RequestID 幂等冲突识别。
func ChatQueueRequestDigest(input SubmitChatQueueItemInput) string {
	data, _ := json.Marshal(chatQueueRequestPayloadFor(input))
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ChatQueueRequestInputDigest 只绑定用户原始输入，不绑定会话默认模型或预设的后续变化。
func ChatQueueRequestInputDigest(input SubmitChatQueueItemInput) string {
	data, _ := json.Marshal(chatQueueRequestPayloadFor(input))
	sum := sha256.Sum256(append([]byte("v2:"), data...))
	return "v2:" + hex.EncodeToString(sum[:])
}

func normalizeChatQueueDelivery(delivery string) string {
	if strings.TrimSpace(delivery) == "" {
		return string(ChatQueueDeliveryAuto)
	}
	return strings.TrimSpace(delivery)
}

func validateChatQueueSubmitInput(input *SubmitChatQueueItemInput) error {
	input.ConversationID = strings.TrimSpace(input.ConversationID)
	input.RequestID = strings.TrimSpace(input.RequestID)
	if input.ConversationID == "" || input.RequestID == "" || len(input.RequestID) > 128 {
		return ErrQueueInvalid
	}
	input.Delivery = normalizeChatQueueDelivery(input.Delivery)
	if input.Delivery != string(ChatQueueDeliveryAuto) && input.Delivery != string(ChatQueueDeliverySteer) {
		return ErrQueueInvalid
	}
	if input.Delivery == string(ChatQueueDeliverySteer) {
		input.TargetRunID = strings.TrimSpace(input.TargetRunID)
		if input.TargetRunID == "" {
			return ErrQueueInvalid
		}
		if input.SteerBatchID == "" {
			input.SteerBatchID = input.TargetRunID
		}
	}
	if strings.TrimSpace(input.Content) == "" && len(input.AttachmentIDs) == 0 {
		return ErrQueueInvalid
	}
	if input.TaskAction == string(TaskContinuationActionSupplement) && strings.TrimSpace(input.Content) == "" {
		return ErrQueueInvalid
	}
	if input.TaskAction != "" && input.TaskAction != string(TaskContinuationActionContinue) && input.TaskAction != string(TaskContinuationActionSupplement) && input.TaskAction != "new" {
		return ErrQueueInvalid
	}
	if input.ExpectedTaskRevision < 0 || len(input.AttachmentIDs) > MaxChatQueueAttachments {
		return ErrQueueInvalid
	}
	return nil
}

// Submit 幂等接收入队请求；同 RequestID 同摘要直接返回现有队项，不同摘要返回 ErrQueueRequestConflict。
func (r *ChatInputQueueRepo) Submit(ctx context.Context, input SubmitChatQueueItemInput) (*ChatQueueSubmitResult, error) {
	if err := validateChatQueueSubmitInput(&input); err != nil {
		return nil, err
	}
	digest := input.RequestDigest
	if digest == "" {
		digest = ChatQueueRequestDigest(input)
	}
	now := time.Now().UTC()

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := ensureChatQueueRowOnly(ctx, tx, input.ConversationID, now); err != nil {
		return nil, err
	}
	qrow, err := queryChatQueueRow(ctx, tx, input.ConversationID)
	if err != nil {
		return nil, err
	}
	existing, err := queryChatQueueItemByRequest(ctx, tx, input.ConversationID, input.RequestID)
	if err == nil {
		if existing.RequestDigest != digest {
			return nil, ErrQueueRequestConflict
		}
		if err := attachChatQueueRefs(ctx, tx, []*ChatQueueItem{&existing}); err != nil {
			return nil, err
		}
		snap, err := snapshotChatQueue(ctx, tx, input.ConversationID)
		if err != nil {
			return nil, err
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return &ChatQueueSubmitResult{Item: existing, Snapshot: snap, Existing: true}, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	// 只有用户主动提交的新消息才解除重启暂停；同请求重试只回读，不恢复队列。
	if input.Delivery == string(ChatQueueDeliveryAuto) && qrow.paused && qrow.pauseReason == "restart" {
		if _, err := tx.ExecContext(ctx, `UPDATE chat_input_queues SET paused=0,pause_reason='' WHERE conversation_id=?`, input.ConversationID); err != nil {
			return nil, err
		}
	}

	var pendingCount int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_input_queue_items
		WHERE conversation_id=? AND state IN ('queued','interrupting','starting','blocked')`, input.ConversationID).Scan(&pendingCount); err != nil {
		return nil, err
	}
	if pendingCount >= MaxChatQueuePendingItems {
		return nil, ErrQueueFull
	}

	waiting, err := queryWaitingChatQueueItems(ctx, tx, input.ConversationID)
	if err != nil {
		return nil, err
	}
	itemID := uuid.NewString()
	item := ChatQueueItem{
		ID: itemID, ConversationID: input.ConversationID, RequestID: input.RequestID, RequestDigest: digest,
		Delivery: ChatQueueDelivery(input.Delivery), SteerBatchID: input.SteerBatchID, State: ChatQueueItemQueued,
		Revision: 1, Content: input.Content, ModelRef: input.ModelRef, PresetID: input.PresetID,
		ReasoningEffort: input.ReasoningEffort, ApprovalMode: input.ApprovalMode,
		FullAccessSessionID: input.FullAccessSessionID, TargetRunID: input.TargetRunID, TaskID: input.TaskID,
		TaskAction: input.TaskAction, ExpectedTaskRevision: input.ExpectedTaskRevision,
		CreatedAt: now, UpdatedAt: now,
	}
	insertPos := len(waiting)
	if item.Delivery == ChatQueueDeliverySteer {
		insertPos = 0
		for insertPos < len(waiting) && waiting[insertPos].Delivery == ChatQueueDeliverySteer {
			insertPos++
		}
	}
	item.Position = insertPos + 1
	_, err = tx.ExecContext(ctx, `INSERT INTO chat_input_queue_items
		(id,conversation_id,request_id,request_digest,delivery,steer_batch_id,state,position,revision,content,model_ref,
		 preset_id,reasoning_effort,approval_mode,full_access_session_id,target_run_id,task_id,task_action,
		 expected_task_revision,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		item.ID, item.ConversationID, item.RequestID, item.RequestDigest, item.Delivery, item.SteerBatchID, item.State, item.Position,
		item.Revision, item.Content, item.ModelRef, item.PresetID, item.ReasoningEffort, item.ApprovalMode, item.FullAccessSessionID,
		item.TargetRunID, item.TaskID, item.TaskAction, item.ExpectedTaskRevision, item.CreatedAt, item.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("insert chat queue item: %w", err)
	}
	refs, err := bindChatQueueAttachments(ctx, tx, itemID, input.ConversationID, input.AttachmentIDs)
	if err != nil {
		return nil, err
	}
	item.AttachmentCount = len(refs)
	ordered := append([]ChatQueueItem{}, waiting[:insertPos]...)
	ordered = append(ordered, item)
	ordered = append(ordered, waiting[insertPos:]...)
	if err := writeChatQueueOrder(ctx, tx, ordered); err != nil {
		return nil, err
	}
	if err := bumpChatQueueRevision(ctx, tx, input.ConversationID, now); err != nil {
		return nil, err
	}
	snap, err := snapshotChatQueue(ctx, tx, input.ConversationID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	item.Position = insertPos + 1
	for i := range ordered {
		if ordered[i].ID == item.ID {
			item.Position = i + 1
		}
	}
	item.Attachments = refs
	return &ChatQueueSubmitResult{Item: item, Snapshot: snap}, nil
}

// GetSnapshot 返回会话队列控制状态与所有待执行/交接中队项的一致快照。
func (r *ChatInputQueueRepo) GetSnapshot(ctx context.Context, conversationID string) (*ChatQueueSnapshot, error) {
	return snapshotChatQueue(ctx, r.db, conversationID)
}

// GetByRequestID 按会话与请求标识读取原队项，用于在准入校验前识别幂等重试。
func (r *ChatInputQueueRepo) GetByRequestID(ctx context.Context, conversationID, requestID string) (*ChatQueueItem, error) {
	item, err := scanChatQueueItem(r.db.QueryRowContext(ctx, `SELECT `+chatQueueItemColumns+` FROM chat_input_queue_items WHERE conversation_id=? AND request_id=?`, conversationID, requestID))
	if err != nil {
		return nil, err
	}
	return &item, nil
}

// GetQueueStatus 一次查询返回调度与通知所需的窄状态，不加载队列正文和附件。
func (r *ChatInputQueueRepo) GetQueueStatus(ctx context.Context, conversationID, itemID string) (*ChatQueueStatus, error) {
	var status ChatQueueStatus
	err := r.db.QueryRowContext(ctx, `SELECT q.revision,q.paused,q.pause_reason,COALESCE(i.state,''),COALESCE(i.lease_token,''),COALESCE(i.target_run_id,''),COALESCE(i.run_id,''),COALESCE(i.reason_code,'')
		FROM chat_input_queues q LEFT JOIN chat_input_queue_items i ON i.conversation_id=q.conversation_id AND i.id=?
		WHERE q.conversation_id=?`, itemID, conversationID).
		Scan(&status.Revision, &status.Paused, &status.PauseReason, &status.ItemState, &status.LeaseToken, &status.TargetRunID, &status.RunID, &status.ReasonCode)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &status, err
}

// GetItem 按会话归属读取队项；跨会话 ID 只返回 ErrNotFound。
func (r *ChatInputQueueRepo) GetItem(ctx context.Context, conversationID, itemID string) (*ChatQueueItem, error) {
	item, err := scanChatQueueItem(r.db.QueryRowContext(ctx, `SELECT `+chatQueueItemColumns+` FROM chat_input_queue_items WHERE conversation_id=? AND id=?`, conversationID, itemID))
	if err != nil {
		return nil, err
	}
	items := []*ChatQueueItem{&item}
	if err := attachChatQueueRefs(ctx, r.db, items); err != nil {
		return nil, err
	}
	return &item, nil
}

// GetItemDetail 在一致读事务中返回队项完整正文、附件和队列修订。
func (r *ChatInputQueueRepo) GetItemDetail(ctx context.Context, conversationID, itemID string) (*ChatQueueItemDetail, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	item, err := getChatQueueItemTx(ctx, tx, conversationID, itemID)
	if err != nil {
		return nil, err
	}
	queueRow, err := queryChatQueueRow(ctx, tx, conversationID)
	if err != nil {
		return nil, err
	}
	if err := attachChatQueueRefs(ctx, tx, []*ChatQueueItem{&item}); err != nil {
		return nil, err
	}
	return &ChatQueueItemDetail{Item: item, Content: item.Content, Attachments: item.Attachments, QueueRevision: queueRow.revision}, nil
}

// FindItemByRun 返回由队列物化且绑定指定 Run 的队项。
func (r *ChatInputQueueRepo) FindItemByRun(ctx context.Context, conversationID, runID string) (*ChatQueueItem, error) {
	item, err := scanChatQueueItem(r.db.QueryRowContext(ctx, `SELECT `+chatQueueItemColumns+` FROM chat_input_queue_items WHERE conversation_id=? AND run_id=? ORDER BY created_at DESC LIMIT 1`, conversationID, runID))
	if err != nil {
		return nil, err
	}
	return &item, nil
}

// SupersededRunMap 返回因插话被接替的源 Run 与对应新 Run 映射，供消息展示使用。
func (r *ChatInputQueueRepo) SupersededRunMap(ctx context.Context, conversationID string) (map[string]string, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT target_run_id,COALESCE(run_id,'') FROM chat_input_queue_items
		WHERE conversation_id=? AND delivery='steer' AND state='started' AND target_run_id<>'' AND run_id IS NOT NULL`, conversationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var from, to string
		if err := rows.Scan(&from, &to); err != nil {
			return nil, err
		}
		if _, exists := out[from]; !exists {
			out[from] = to
		}
	}
	return out, rows.Err()
}

// UpdateItem 编辑未启动项；命中 blocked 项时重置为 queued，队列仍保持原暂停状态等待恢复。
func (r *ChatInputQueueRepo) UpdateItem(ctx context.Context, input UpdateChatQueueItemInput) (*ChatQueueSnapshot, error) {
	if strings.TrimSpace(input.Content) == "" && len(input.AttachmentIDs) == 0 || len(input.AttachmentIDs) > MaxChatQueueAttachments {
		return nil, ErrQueueInvalid
	}
	now := time.Now().UTC()
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	q, err := ensureChatQueueRow(ctx, tx, input.ConversationID, now)
	if err != nil {
		return nil, err
	}
	if input.ExpectedQueueRevision > 0 && q.revision != input.ExpectedQueueRevision {
		return nil, ErrQueueRevision
	}
	item, err := getChatQueueItemTx(ctx, tx, input.ConversationID, input.ItemID)
	if err != nil {
		return nil, err
	}
	if input.ExpectedItemRevision > 0 && item.Revision != input.ExpectedItemRevision {
		return nil, ErrQueueRevision
	}
	if item.State != ChatQueueItemQueued && item.State != ChatQueueItemBlocked {
		return nil, ErrQueueItemLocked
	}
	nextModelRef := item.ModelRef
	if strings.TrimSpace(input.ModelRef) != "" {
		nextModelRef = input.ModelRef
	}
	nextPresetID := item.PresetID
	if strings.TrimSpace(input.PresetID) != "" {
		nextPresetID = input.PresetID
	}
	nextReasoningEffort := item.ReasoningEffort
	if input.ReasoningEffortSet {
		nextReasoningEffort = input.ReasoningEffort
	}
	nextApprovalMode := item.ApprovalMode
	if input.ApprovalModeSet {
		nextApprovalMode = input.ApprovalMode
	}
	var cleanup []attachmentCleanup
	if input.AttachmentIDs != nil {
		cleanup, err = releaseChatQueueAttachmentsKeeping(ctx, tx, item.ID, input.AttachmentIDs)
		if err != nil {
			return nil, err
		}
		if _, err := bindChatQueueAttachments(ctx, tx, item.ID, input.ConversationID, input.AttachmentIDs); err != nil {
			return nil, err
		}
	}
	nextState := string(item.State)
	if item.State == ChatQueueItemBlocked {
		nextState = string(ChatQueueItemQueued)
	}
	res, err := tx.ExecContext(ctx, `UPDATE chat_input_queue_items SET content=?,model_ref=?,preset_id=?,reasoning_effort=?,
		approval_mode=?,state=?,reason_code='',revision=revision+1,updated_at=?
		WHERE id=? AND conversation_id=? AND revision=?`, input.Content, nextModelRef, nextPresetID, nextReasoningEffort,
		nextApprovalMode, nextState, now, item.ID, input.ConversationID, item.Revision)
	if err != nil {
		return nil, err
	}
	if err := requireOneQueueRow(res); err != nil {
		return nil, err
	}
	if err := bumpChatQueueRevision(ctx, tx, input.ConversationID, now); err != nil {
		return nil, err
	}
	snap, err := snapshotChatQueue(ctx, tx, input.ConversationID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	r.cleanupReleasedAttachments(ctx, cleanup)
	return snap, nil
}

// MoveItem 调整未启动项在所属优先级组内的位置，普通置顶不能越过插话项。
func (r *ChatInputQueueRepo) MoveItem(ctx context.Context, input MoveChatQueueItemInput) (*ChatQueueSnapshot, error) {
	now := time.Now().UTC()
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	q, err := ensureChatQueueRow(ctx, tx, input.ConversationID, now)
	if err != nil {
		return nil, err
	}
	if input.ExpectedQueueRevision > 0 && q.revision != input.ExpectedQueueRevision {
		return nil, ErrQueueRevision
	}
	item, err := getChatQueueItemTx(ctx, tx, input.ConversationID, input.ItemID)
	if err != nil {
		return nil, err
	}
	if input.ExpectedItemRevision > 0 && item.Revision != input.ExpectedItemRevision {
		return nil, ErrQueueRevision
	}
	if item.State != ChatQueueItemQueued && item.State != ChatQueueItemBlocked {
		return nil, ErrQueueItemLocked
	}
	waiting, err := queryWaitingChatQueueItems(ctx, tx, input.ConversationID)
	if err != nil {
		return nil, err
	}
	ordered := make([]ChatQueueItem, 0, len(waiting))
	for _, delivery := range []ChatQueueDelivery{ChatQueueDeliverySteer, ChatQueueDeliveryAuto} {
		var group []ChatQueueItem
		groupIndex := -1
		for _, w := range waiting {
			if w.Delivery != delivery {
				continue
			}
			if w.ID == item.ID {
				groupIndex = len(group)
			}
			group = append(group, w)
		}
		if groupIndex < 0 {
			ordered = append(ordered, group...)
			continue
		}
		switch input.Direction {
		case "up":
			if groupIndex > 0 {
				group[groupIndex-1], group[groupIndex] = group[groupIndex], group[groupIndex-1]
			}
		case "down":
			if groupIndex+1 < len(group) {
				group[groupIndex+1], group[groupIndex] = group[groupIndex], group[groupIndex+1]
			}
		case "top":
			topItem := group[groupIndex]
			group = append(group[:groupIndex], group[groupIndex+1:]...)
			group = append([]ChatQueueItem{topItem}, group...)
		default:
			return nil, ErrQueueInvalid
		}
		ordered = append(ordered, group...)
	}
	if err := writeChatQueueOrder(ctx, tx, ordered); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE chat_input_queue_items SET revision=revision+1,updated_at=? WHERE id=?`, now, item.ID); err != nil {
		return nil, err
	}
	if err := bumpChatQueueRevision(ctx, tx, input.ConversationID, now); err != nil {
		return nil, err
	}
	snap, err := snapshotChatQueue(ctx, tx, input.ConversationID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return snap, nil
}

// DeleteItem 将可编辑队项标为 cancelled 墓碑并释放独占附件。
func (r *ChatInputQueueRepo) DeleteItem(ctx context.Context, input DeleteChatQueueItemInput) (*ChatQueueSnapshot, error) {
	now := time.Now().UTC()
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	q, err := ensureChatQueueRow(ctx, tx, input.ConversationID, now)
	if err != nil {
		return nil, err
	}
	if input.ExpectedQueueRevision > 0 && q.revision != input.ExpectedQueueRevision {
		return nil, ErrQueueRevision
	}
	item, err := getChatQueueItemTx(ctx, tx, input.ConversationID, input.ItemID)
	if err != nil {
		return nil, err
	}
	if input.ExpectedItemRevision > 0 && item.Revision != input.ExpectedItemRevision {
		return nil, ErrQueueRevision
	}
	if item.State != ChatQueueItemQueued && item.State != ChatQueueItemBlocked {
		return nil, ErrQueueItemLocked
	}
	cleanup, err := releaseChatQueueAttachments(ctx, tx, item.ID)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE chat_input_queue_items SET state='cancelled',lease_token='',finished_at=?,revision=revision+1,updated_at=?
		WHERE id=? AND conversation_id=?`, now, now, item.ID, input.ConversationID); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE chat_input_queues SET active_item_id='' WHERE conversation_id=? AND active_item_id=?`, input.ConversationID, item.ID); err != nil {
		return nil, err
	}
	waiting, err := queryWaitingChatQueueItems(ctx, tx, input.ConversationID)
	if err != nil {
		return nil, err
	}
	if err := writeChatQueueOrder(ctx, tx, waiting); err != nil {
		return nil, err
	}
	if err := bumpChatQueueRevision(ctx, tx, input.ConversationID, now); err != nil {
		return nil, err
	}
	snap, err := snapshotChatQueue(ctx, tx, input.ConversationID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	r.cleanupReleasedAttachments(ctx, cleanup)
	return snap, nil
}

// Clear 取消所有可编辑等待项；正在认领或交接的项不伪造取消。
func (r *ChatInputQueueRepo) Clear(ctx context.Context, input ClearChatQueueInput) (*ChatQueueSnapshot, error) {
	now := time.Now().UTC()
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	q, err := ensureChatQueueRow(ctx, tx, input.ConversationID, now)
	if err != nil {
		return nil, err
	}
	if input.ExpectedQueueRevision > 0 && q.revision != input.ExpectedQueueRevision {
		return nil, ErrQueueRevision
	}
	var cleanups [][]attachmentCleanup
	rows, err := tx.QueryContext(ctx, `SELECT id FROM chat_input_queue_items WHERE conversation_id=? AND state IN ('queued','blocked')`, input.ConversationID)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, id := range ids {
		cleanup, err := releaseChatQueueAttachments(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		cleanups = append(cleanups, cleanup)
		if _, err := tx.ExecContext(ctx, `UPDATE chat_input_queue_items SET state='cancelled',finished_at=?,revision=revision+1,updated_at=?
			WHERE id=? AND conversation_id=? AND state IN ('queued','blocked')`, now, now, id, input.ConversationID); err != nil {
			return nil, err
		}
	}
	waiting, err := queryWaitingChatQueueItems(ctx, tx, input.ConversationID)
	if err != nil {
		return nil, err
	}
	if err := writeChatQueueOrder(ctx, tx, waiting); err != nil {
		return nil, err
	}
	if err := bumpChatQueueRevision(ctx, tx, input.ConversationID, now); err != nil {
		return nil, err
	}
	snap, err := snapshotChatQueue(ctx, tx, input.ConversationID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	for _, cleanup := range cleanups {
		r.cleanupReleasedAttachments(ctx, cleanup)
	}
	return snap, nil
}

// SetPaused 设置自动派发暂停状态；恢复时把 blocked 项重置为 queued 以便重新准入检查。
func (r *ChatInputQueueRepo) SetPaused(ctx context.Context, input SetChatQueuePausedInput) (*ChatQueueSnapshot, error) {
	now := time.Now().UTC()
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	q, err := ensureChatQueueRow(ctx, tx, input.ConversationID, now)
	if err != nil {
		return nil, err
	}
	if !input.Force && input.ExpectedQueueRevision > 0 && q.revision != input.ExpectedQueueRevision {
		return nil, ErrQueueRevision
	}
	paused := 0
	reason := ""
	if input.Paused {
		paused = 1
		reason = strings.TrimSpace(input.Reason)
		if reason == "" {
			reason = "manual"
		}
	}
	changed := q.paused != (paused != 0) || q.pauseReason != reason
	if !input.Paused {
		res, err := tx.ExecContext(ctx, `UPDATE chat_input_queue_items SET state='queued',reason_code='',revision=revision+1,updated_at=?
			WHERE conversation_id=? AND state='blocked'`, now, input.ConversationID)
		if err != nil {
			return nil, err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return nil, err
		}
		changed = changed || affected > 0
	}
	if changed {
		if _, err := tx.ExecContext(ctx, `UPDATE chat_input_queues SET paused=?,pause_reason=?,revision=revision+1,updated_at=? WHERE conversation_id=?`,
			paused, reason, now, input.ConversationID); err != nil {
			return nil, err
		}
	}
	snap, err := snapshotChatQueue(ctx, tx, input.ConversationID)
	if err != nil {
		return nil, err
	}
	snap.Changed = changed
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return snap, nil
}

func hasWaitingChatQueueItemsTx(ctx context.Context, tx *sql.Tx, conversationID string) (bool, error) {
	var waiting int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_input_queue_items WHERE conversation_id=? AND state IN ('queued','interrupting','starting','blocked')`, conversationID).Scan(&waiting); err != nil {
		return false, err
	}
	return waiting > 0, nil
}

// PauseIfWaiting 在用户停止当前生成时为非空队列设置暂停；队列已空则不写持久暂停。
func (r *ChatInputQueueRepo) PauseIfWaiting(ctx context.Context, conversationID, reason string) (*ChatQueueSnapshot, error) {
	now := time.Now().UTC()
	if strings.TrimSpace(reason) == "" {
		reason = "user_cancelled"
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	q, err := ensureChatQueueRow(ctx, tx, conversationID, now)
	if err != nil {
		return nil, err
	}
	hasWaiting, err := hasWaitingChatQueueItemsTx(ctx, tx, conversationID)
	if err != nil {
		return nil, err
	}
	if hasWaiting && (!q.paused || q.pauseReason != reason) {
		if _, err := tx.ExecContext(ctx, `UPDATE chat_input_queues SET paused=1,pause_reason=?,revision=revision+1,updated_at=? WHERE conversation_id=?`,
			reason, now, conversationID); err != nil {
			return nil, err
		}
	}
	snap, err := snapshotChatQueue(ctx, tx, conversationID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return snap, nil
}

// LatestStartedItem 返回会话最近一条已绑定 Run 的队项，用于重启或派发异常后的终态对账。
func (r *ChatInputQueueRepo) LatestStartedItem(ctx context.Context, conversationID string) (*ChatQueueItem, error) {
	item, err := scanChatQueueItem(r.db.QueryRowContext(ctx, `SELECT `+chatQueueItemColumns+` FROM chat_input_queue_items
		WHERE conversation_id=? AND state='started' AND run_id IS NOT NULL ORDER BY started_at DESC,updated_at DESC LIMIT 1`, conversationID))
	if err != nil {
		return nil, err
	}
	return &item, nil
}

// PauseAfterStartedFailure 在确认队项已绑定 Run 且终态已持久化后，仅为剩余等待项写入失败暂停。
func (r *ChatInputQueueRepo) PauseAfterStartedFailure(ctx context.Context, conversationID, itemID, runID, reason string) (bool, error) {
	if reason == "" {
		reason = "run_failed"
	}
	now := time.Now().UTC()
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if err := ensureChatQueueRowOnly(ctx, tx, conversationID, now); err != nil {
		return false, err
	}
	var state, boundRunID string
	if err := tx.QueryRowContext(ctx, `SELECT state,COALESCE(run_id,'') FROM chat_input_queue_items WHERE conversation_id=? AND id=?`, conversationID, itemID).
		Scan(&state, &boundRunID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, ErrQueueState
		}
		return false, err
	}
	if state != string(ChatQueueItemStarted) || boundRunID != runID {
		return false, ErrQueueState
	}
	var runConversationID, runStatus string
	if err := tx.QueryRowContext(ctx, `SELECT conversation_id,status FROM runs WHERE id=?`, runID).Scan(&runConversationID, &runStatus); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, ErrQueueState
		}
		return false, err
	}
	if runConversationID != conversationID || runStatus == string(RunRunning) {
		return false, ErrQueueState
	}
	if runStatus == string(RunDone) {
		return false, nil
	}
	var waiting int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_input_queue_items WHERE conversation_id=? AND state IN ('queued','interrupting','starting','blocked')`, conversationID).Scan(&waiting); err != nil {
		return false, err
	}
	if waiting == 0 {
		return false, nil
	}
	queueRow, err := queryChatQueueRow(ctx, tx, conversationID)
	if err != nil {
		return false, err
	}
	if queueRow.paused {
		return true, tx.Commit()
	}
	res, err := tx.ExecContext(ctx, `UPDATE chat_input_queues SET paused=1,pause_reason=?,revision=revision+1,updated_at=? WHERE conversation_id=?`,
		reason, now, conversationID)
	if err != nil {
		return false, err
	}
	if err := requireOneQueueRow(res); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// PauseForFailure 在队列仍存在非终态等待项时写入失败/异常暂停原因并返回 true；没有剩余等待项时不写暂停并返回 false。
func (r *ChatInputQueueRepo) PauseForFailure(ctx context.Context, conversationID, reason string) (bool, error) {
	now := time.Now().UTC()
	if reason == "" {
		reason = "run_failed"
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	q, err := ensureChatQueueRow(ctx, tx, conversationID, now)
	if err != nil {
		return false, err
	}
	hasWaiting, err := hasWaitingChatQueueItemsTx(ctx, tx, conversationID)
	if err != nil {
		return false, err
	}
	if !hasWaiting {
		return false, tx.Commit()
	}
	// 用户停止、手动暂停或既有阻塞决定优先，失败收尾不得覆盖已生效的暂停原因。
	if !q.paused {
		if _, err := tx.ExecContext(ctx, `UPDATE chat_input_queues SET paused=1,pause_reason=?,revision=revision+1,updated_at=? WHERE conversation_id=?`,
			reason, now, conversationID); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// ClaimItem 将 queued 项原子认领为 interrupting 或 starting，并绑定队列活动项指针；可选校验队列修订。
func (r *ChatInputQueueRepo) ClaimItem(ctx context.Context, conversationID, itemID string, expectedItemRevision int64, targetState ChatQueueItemState, leaseToken string, expectedQueueRevision ...int64) (*ChatQueueClaim, error) {
	if targetState != ChatQueueItemInterrupting && targetState != ChatQueueItemStarting || leaseToken == "" {
		return nil, ErrQueueInvalid
	}
	now := time.Now().UTC()
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	q, err := ensureChatQueueRow(ctx, tx, conversationID, now)
	if err != nil {
		return nil, err
	}
	if q.activeItemID != "" && q.activeItemID != itemID {
		return nil, ErrQueueState
	}
	if q.paused || len(expectedQueueRevision) > 0 && expectedQueueRevision[0] > 0 && q.revision != expectedQueueRevision[0] {
		return nil, ErrQueueState
	}
	head, err := queryWaitingChatQueueItems(ctx, tx, conversationID)
	if err != nil {
		return nil, err
	}
	if len(head) == 0 || head[0].ID != itemID {
		return nil, ErrQueueState
	}
	item, err := getChatQueueItemTx(ctx, tx, conversationID, itemID)
	if err != nil {
		return nil, err
	}
	if item.State != ChatQueueItemQueued || expectedItemRevision > 0 && item.Revision != expectedItemRevision {
		return nil, ErrQueueState
	}
	res, err := tx.ExecContext(ctx, `UPDATE chat_input_queue_items SET state=?,lease_token=?,reason_code='',revision=revision+1,updated_at=?
		WHERE id=? AND conversation_id=? AND state='queued'`, targetState, leaseToken, now, itemID, conversationID)
	if err != nil {
		return nil, err
	}
	if err := requireOneQueueRow(res); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE chat_input_queues SET active_item_id=?,revision=revision+1,updated_at=? WHERE conversation_id=?`,
		itemID, now, conversationID); err != nil {
		return nil, err
	}
	item.State = targetState
	item.LeaseToken = leaseToken
	item.Revision++
	item.UpdatedAt = now
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &ChatQueueClaim{ConversationID: conversationID, ItemID: itemID, LeaseToken: leaseToken, Item: item}, nil
}

// PromoteClaim 在目标 Run 已让位后把 interrupting 租约推进为 starting。
func (r *ChatInputQueueRepo) PromoteClaim(ctx context.Context, conversationID, itemID, leaseToken string) (*ChatQueueClaim, error) {
	return r.transitionClaim(ctx, conversationID, itemID, leaseToken, ChatQueueItemInterrupting, ChatQueueItemStarting, "", true)
}

// ReleaseClaim 释放租约；toBlocked=true 时队头进入 blocked 并暂停队列，否则退回 queued。
func (r *ChatInputQueueRepo) ReleaseClaim(ctx context.Context, conversationID, itemID, leaseToken string, toBlocked bool, reasonCode string) error {
	toState := ChatQueueItemQueued
	pauseReason := ""
	if toBlocked {
		toState = ChatQueueItemBlocked
		pauseReason = "item_blocked"
	}
	_, err := r.transitionClaim(ctx, conversationID, itemID, leaseToken, "", toState, reasonCode, false, pauseReason)
	return err
}

func (r *ChatInputQueueRepo) transitionClaim(ctx context.Context, conversationID, itemID, leaseToken string, fromState ChatQueueItemState, toState ChatQueueItemState, reasonCode string, promote bool, pauseReason ...string) (*ChatQueueClaim, error) {
	now := time.Now().UTC()
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	item, err := getChatQueueItemTx(ctx, tx, conversationID, itemID)
	if err != nil {
		return nil, err
	}
	if item.LeaseToken != leaseToken || leaseToken == "" || fromState != "" && item.State != fromState {
		return nil, ErrQueueState
	}
	if promote {
		queueRow, err := queryChatQueueRow(ctx, tx, item.ConversationID)
		if err != nil {
			return nil, err
		}
		if queueRow.paused || queueRow.activeItemID != item.ID {
			return nil, ErrQueueState
		}
	}
	if !promote {
		item.State = toState
		item.ReasonCode = reasonCode
		if _, err := tx.ExecContext(ctx, `UPDATE chat_input_queue_items SET state=?,lease_token='',reason_code=?,revision=revision+1,updated_at=?
			WHERE id=? AND lease_token=?`, toState, reasonCode, now, itemID, leaseToken); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE chat_input_queues SET active_item_id=CASE WHEN active_item_id=? THEN '' ELSE active_item_id END,revision=revision+1,updated_at=? WHERE conversation_id=?`,
			itemID, now, conversationID); err != nil {
			return nil, err
		}
		if toState == ChatQueueItemBlocked {
			reason := "item_blocked"
			if len(pauseReason) > 0 && pauseReason[0] != "" {
				reason = pauseReason[0]
			}
			if _, err := tx.ExecContext(ctx, `UPDATE chat_input_queues SET paused=1,pause_reason=CASE WHEN paused=1 THEN pause_reason ELSE ? END WHERE conversation_id=?`, reason, conversationID); err != nil {
				return nil, err
			}
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return nil, nil
	}
	res, err := tx.ExecContext(ctx, `UPDATE chat_input_queue_items SET state=?,revision=revision+1,updated_at=? WHERE id=? AND lease_token=? AND state=?`,
		toState, now, itemID, leaseToken, fromState)
	if err != nil {
		return nil, err
	}
	if err := requireOneQueueRow(res); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE chat_input_queues SET revision=revision+1,updated_at=? WHERE conversation_id=?`, now, conversationID); err != nil {
		return nil, err
	}
	item.State = toState
	item.Revision++
	item.UpdatedAt = now
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &ChatQueueClaim{ConversationID: conversationID, ItemID: itemID, LeaseToken: leaseToken, Item: item}, nil
}

// BlockInterruptingClaim 仅在本项仍持有同一插话租约且目标未释放时，原子转为阻塞并暂停后续等待项。
func (r *ChatInputQueueRepo) BlockInterruptingClaim(ctx context.Context, conversationID, itemID, leaseToken, targetRunID, reasonCode string) (bool, error) {
	if leaseToken == "" || targetRunID == "" {
		return false, ErrQueueState
	}
	if reasonCode == "" {
		reasonCode = "steer_target_timeout"
	}
	now := time.Now().UTC()
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	item, err := getChatQueueItemTx(ctx, tx, conversationID, itemID)
	if err != nil {
		return false, err
	}
	queueRow, err := queryChatQueueRow(ctx, tx, conversationID)
	if err != nil {
		return false, err
	}
	if queueRow.paused || queueRow.activeItemID != itemID || item.State != ChatQueueItemInterrupting ||
		item.LeaseToken != leaseToken || item.TargetRunID != targetRunID || item.RunID != "" {
		return false, nil
	}
	res, err := tx.ExecContext(ctx, `UPDATE chat_input_queue_items SET state='blocked',reason_code=?,lease_token='',revision=revision+1,updated_at=?
		WHERE id=? AND conversation_id=? AND state='interrupting' AND lease_token=? AND target_run_id=? AND run_id IS NULL`,
		reasonCode, now, itemID, conversationID, leaseToken, targetRunID)
	if err != nil {
		return false, err
	}
	if err := requireOneQueueRow(res); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE chat_input_queues SET active_item_id='',paused=1,pause_reason='item_blocked',revision=revision+1,updated_at=? WHERE conversation_id=?`,
		now, conversationID); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// BlockQueuedItem 将尚未认领的队头直接标为阻塞并暂停队列（如 Plan/Goal 或配置拒绝）；可选校验队列修订。
func (r *ChatInputQueueRepo) BlockQueuedItem(ctx context.Context, conversationID, itemID, reasonCode string, expectedQueueRevision ...int64) error {
	now := time.Now().UTC()
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	queueRow, err := ensureChatQueueRow(ctx, tx, conversationID, now)
	if err != nil {
		return err
	}
	if len(expectedQueueRevision) > 0 && expectedQueueRevision[0] > 0 && queueRow.revision != expectedQueueRevision[0] {
		return ErrQueueRevision
	}
	head, err := queryWaitingChatQueueItems(ctx, tx, conversationID)
	if err != nil {
		return err
	}
	if len(head) == 0 || head[0].ID != itemID || head[0].State != ChatQueueItemQueued {
		return ErrQueueState
	}
	res, err := tx.ExecContext(ctx, `UPDATE chat_input_queue_items SET state='blocked',reason_code=?,revision=revision+1,updated_at=?
		WHERE id=? AND conversation_id=? AND state IN ('queued','blocked')`, reasonCode, now, itemID, conversationID)
	if err != nil {
		return err
	}
	if err := requireOneQueueRow(res); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE chat_input_queues SET active_item_id=CASE WHEN active_item_id=? THEN '' ELSE active_item_id END,
		paused=1,pause_reason=CASE WHEN paused=1 THEN pause_reason ELSE 'item_blocked' END,revision=revision+1,updated_at=? WHERE conversation_id=?`, itemID, now, conversationID); err != nil {
		return err
	}
	return tx.Commit()
}

// Recover 在启动恢复阶段收敛遗留认领并暂停所有非空队列；绝不触发任何执行。
func (r *ChatInputQueueRepo) Recover(ctx context.Context) (*ChatQueueRecoveryReport, error) {
	now := time.Now().UTC()
	report := &ChatQueueRecoveryReport{}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE chat_input_queue_items SET state='queued',lease_token='',reason_code='',revision=revision+1,updated_at=?
		WHERE state IN ('interrupting','starting') AND run_id IS NULL`, now)
	if err != nil {
		return nil, err
	}
	report.ResetClaims, _ = res.RowsAffected()
	res, err = tx.ExecContext(ctx, `UPDATE chat_input_queue_items SET state='blocked',reason_code='full_access_session_unavailable',revision=revision+1,updated_at=?
		WHERE state='queued' AND full_access_session_id<>''`, now)
	if err != nil {
		return nil, err
	}
	report.BlockedFullAccess, _ = res.RowsAffected()
	res, err = tx.ExecContext(ctx, `UPDATE chat_input_queues SET active_item_id='',revision=revision+1,updated_at=? WHERE active_item_id<>''`, now)
	if err != nil {
		return nil, err
	}
	res, err = tx.ExecContext(ctx, `UPDATE chat_input_queues SET paused=1,pause_reason='restart',revision=revision+1,updated_at=?
		WHERE EXISTS(SELECT 1 FROM chat_input_queue_items i WHERE i.conversation_id=chat_input_queues.conversation_id
		AND i.state IN ('queued','interrupting','starting','blocked'))`, now)
	if err != nil {
		return nil, err
	}
	report.PausedQueues, _ = res.RowsAffected()
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return report, nil
}

func bindChatQueueRun(ctx context.Context, tx *sql.Tx, claim *ChatQueueRunClaim, runID string, now time.Time) error {
	if claim == nil {
		return nil
	}
	item, err := scanChatQueueItem(tx.QueryRowContext(ctx, `SELECT `+chatQueueItemColumns+` FROM chat_input_queue_items WHERE id=? AND conversation_id=?`, claim.ItemID, claim.ConversationID))
	if err != nil {
		return err
	}
	if item.State == ChatQueueItemStarted && item.RunID == runID {
		return nil
	}
	if item.State != ChatQueueItemStarting || claim.LeaseToken == "" || item.LeaseToken != claim.LeaseToken {
		return ErrQueueState
	}
	res, err := tx.ExecContext(ctx, `UPDATE chat_input_queue_items SET state='started',run_id=?,lease_token='',started_at=?,finished_at=?,revision=revision+1,updated_at=?
		WHERE id=? AND conversation_id=? AND state='starting' AND lease_token=?`, runID, now, now, now, claim.ItemID, claim.ConversationID, claim.LeaseToken)
	if err != nil {
		return err
	}
	if err := requireOneQueueRow(res); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE chat_input_queues SET active_item_id=CASE WHEN active_item_id=? THEN '' ELSE active_item_id END,
		revision=revision+1,updated_at=? WHERE conversation_id=?`, claim.ItemID, now, claim.ConversationID); err != nil {
		return err
	}
	return nil
}

type chatQueueRow struct {
	revision     int64
	paused       bool
	pauseReason  string
	activeItemID string
}

func ensureChatQueueRow(ctx context.Context, tx *sql.Tx, conversationID string, now time.Time) (chatQueueRow, error) {
	if err := ensureChatQueueRowOnly(ctx, tx, conversationID, now); err != nil {
		return chatQueueRow{}, err
	}
	return queryChatQueueRow(ctx, tx, conversationID)
}

func ensureChatQueueRowOnly(ctx context.Context, tx *sql.Tx, conversationID string, now time.Time) error {
	if conversationID == "" {
		return ErrQueueInvalid
	}
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversations WHERE id=?)`, conversationID).Scan(&exists); err != nil {
		return err
	}
	if exists != 1 {
		return ErrNotFound
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO chat_input_queues(conversation_id,revision,paused,pause_reason,active_item_id,updated_at)
		VALUES(?,1,0,'','',?) ON CONFLICT(conversation_id) DO NOTHING`, conversationID, now)
	return err
}

func queryChatQueueRow(ctx context.Context, q taskQueryer, conversationID string) (chatQueueRow, error) {
	var row chatQueueRow
	var paused int
	err := q.QueryRowContext(ctx, `SELECT revision,paused,pause_reason,active_item_id FROM chat_input_queues WHERE conversation_id=?`, conversationID).
		Scan(&row.revision, &paused, &row.pauseReason, &row.activeItemID)
	if errors.Is(err, sql.ErrNoRows) {
		return chatQueueRow{revision: 1}, nil
	}
	row.paused = paused != 0
	return row, err
}

func bumpChatQueueRevision(ctx context.Context, tx *sql.Tx, conversationID string, now time.Time) error {
	_, err := tx.ExecContext(ctx, `UPDATE chat_input_queues SET revision=revision+1,updated_at=? WHERE conversation_id=?`, now, conversationID)
	return err
}

func requireOneQueueRow(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrQueueState
	}
	return nil
}

func queryChatQueueItemByRequest(ctx context.Context, q taskQueryer, conversationID, requestID string) (ChatQueueItem, error) {
	return scanChatQueueItem(q.QueryRowContext(ctx, `SELECT `+chatQueueItemColumns+` FROM chat_input_queue_items WHERE conversation_id=? AND request_id=?`, conversationID, requestID))
}

func getChatQueueItemTx(ctx context.Context, q taskQueryer, conversationID, itemID string) (ChatQueueItem, error) {
	return scanChatQueueItem(q.QueryRowContext(ctx, `SELECT `+chatQueueItemColumns+` FROM chat_input_queue_items WHERE conversation_id=? AND id=?`, conversationID, itemID))
}

func queryWaitingChatQueueItems(ctx context.Context, q taskQueryer, conversationID string) ([]ChatQueueItem, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+chatQueueItemColumns+` FROM chat_input_queue_items
		WHERE conversation_id=? AND state IN ('queued','interrupting','starting','blocked')
		ORDER BY position ASC,created_at ASC,id ASC`, conversationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]ChatQueueItem, 0)
	for rows.Next() {
		item, err := scanChatQueueItem(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func writeChatQueueOrder(ctx context.Context, tx *sql.Tx, ordered []ChatQueueItem) error {
	now := time.Now().UTC()
	for i, item := range ordered {
		if _, err := tx.ExecContext(ctx, `UPDATE chat_input_queue_items SET position=?,updated_at=? WHERE id=?`, i+1, now, item.ID); err != nil {
			return err
		}
	}
	return nil
}

func snapshotChatQueue(ctx context.Context, q taskQueryer, conversationID string) (*ChatQueueSnapshot, error) {
	queueRow, err := queryChatQueueRow(ctx, q, conversationID)
	if err != nil {
		return nil, err
	}
	items, err := queryWaitingChatQueueItems(ctx, q, conversationID)
	if err != nil {
		return nil, err
	}
	if err := attachChatQueueRefs(ctx, q, itemsPtrs(items)); err != nil {
		return nil, err
	}
	return &ChatQueueSnapshot{
		ConversationID: conversationID, Revision: queueRow.revision, Paused: queueRow.paused,
		PauseReason: queueRow.pauseReason, ActiveItemID: queueRow.activeItemID, Items: items,
	}, nil
}

func itemsPtrs(items []ChatQueueItem) []*ChatQueueItem {
	ptrs := make([]*ChatQueueItem, len(items))
	for i := range items {
		ptrs[i] = &items[i]
	}
	return ptrs
}

func attachChatQueueRefs(ctx context.Context, q taskQueryer, items []*ChatQueueItem) error {
	if len(items) == 0 {
		return nil
	}
	index := make(map[string]*ChatQueueItem, len(items))
	placeholders := make([]string, 0, len(items))
	args := make([]any, 0, len(items))
	for _, item := range items {
		index[item.ID] = item
		placeholders = append(placeholders, "?")
		args = append(args, item.ID)
	}
	rows, err := q.QueryContext(ctx, `SELECT r.item_id,a.id,a.name,a.media_type,a.byte_size,r.source,r.ordinal
		FROM chat_queue_attachment_refs r JOIN chat_attachments a ON a.id=r.attachment_id
		WHERE r.item_id IN (`+strings.Join(placeholders, ",")+`) ORDER BY r.item_id,r.ordinal`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var itemID string
		var ref ChatQueueAttachment
		if err := rows.Scan(&itemID, &ref.ID, &ref.Name, &ref.MediaType, &ref.Size, &ref.Source, &ref.Ordinal); err != nil {
			return err
		}
		if item := index[itemID]; item != nil {
			item.Attachments = append(item.Attachments, ref)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, item := range items {
		item.AttachmentCount = len(item.Attachments)
	}
	return nil
}

func bindChatQueueAttachments(ctx context.Context, tx *sql.Tx, itemID, conversationID string, ids []string) ([]ChatQueueAttachment, error) {
	seen := make(map[string]bool, len(ids))
	refs := make([]ChatQueueAttachment, 0, len(ids))
	for ordinal, id := range ids {
		if id == "" || seen[id] {
			return nil, ErrQueueInvalid
		}
		seen[id] = true
		var msgID sql.NullString
		var name, mediaType string
		var size int
		if err := tx.QueryRowContext(ctx, `SELECT message_id,name,media_type,byte_size FROM chat_attachments WHERE id=? AND conversation_id=?`, id, conversationID).
			Scan(&msgID, &name, &mediaType, &size); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, ErrQueueAttachment
			}
			return nil, err
		}
		source := AttachmentRefExplicit
		if !msgID.Valid || msgID.String == "" {
			source = AttachmentRefNew
			res, err := tx.ExecContext(ctx, `UPDATE chat_attachments SET queue_item_id=? WHERE id=? AND conversation_id=?
				AND message_id IS NULL AND (queue_item_id IS NULL OR queue_item_id='' OR queue_item_id=?)`, itemID, id, conversationID, itemID)
			if err != nil {
				return nil, err
			}
			if err := requireOneQueueRow(res); err != nil {
				return nil, ErrQueueAttachment
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO chat_queue_attachment_refs(item_id,ordinal,attachment_id,source) VALUES(?,?,?,?)`,
			itemID, ordinal, id, source); err != nil {
			return nil, err
		}
		refs = append(refs, ChatQueueAttachment{ID: id, Name: name, MediaType: mediaType, Size: size, Source: source, Ordinal: ordinal})
	}
	return refs, nil
}

type attachmentCleanup struct {
	provider, root, key string
}

func releaseChatQueueAttachments(ctx context.Context, tx *sql.Tx, itemID string) ([]attachmentCleanup, error) {
	return releaseChatQueueAttachmentsKeeping(ctx, tx, itemID, nil)
}

func releaseChatQueueAttachmentsKeeping(ctx context.Context, tx *sql.Tx, itemID string, keepIDs []string) ([]attachmentCleanup, error) {
	keep := make(map[string]bool, len(keepIDs))
	for _, id := range keepIDs {
		keep[id] = true
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,storage_provider,storage_root,COALESCE(storage_key,'') FROM chat_attachments
		WHERE queue_item_id=? AND message_id IS NULL`, itemID)
	if err != nil {
		return nil, err
	}
	var removeIDs []string
	var cleanup []attachmentCleanup
	for rows.Next() {
		var id string
		var c attachmentCleanup
		if err := rows.Scan(&id, &c.provider, &c.root, &c.key); err != nil {
			rows.Close()
			return nil, err
		}
		if !keep[id] {
			removeIDs = append(removeIDs, id)
			cleanup = append(cleanup, c)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM chat_queue_attachment_refs WHERE item_id=?`, itemID); err != nil {
		return nil, err
	}
	for _, id := range removeIDs {
		if _, err := tx.ExecContext(ctx, `DELETE FROM chat_attachments WHERE id=? AND queue_item_id=? AND message_id IS NULL`, id, itemID); err != nil {
			return nil, err
		}
	}
	return cleanup, nil
}

func (r *ChatInputQueueRepo) cleanupReleasedAttachments(ctx context.Context, cleanup []attachmentCleanup) {
	for _, c := range cleanup {
		if c.provider != AttachmentProviderLocal || c.key == "" {
			continue
		}
		store, _ := r.msgRepo.attachmentStorage()
		if store == nil {
			store = NewLocalAttachmentStore()
		}
		_ = r.msgRepo.deleteObjectIfUnreferenced(ctx, store, c.provider, c.root, c.key)
	}
}
