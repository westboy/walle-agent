package storage

import (
	"context"
	"database/sql"
	"fmt"
)

// GetMessageProgress returns one consistent snapshot for an explicitly identified assistant message.
func (r *MessageRepo) GetMessageProgress(ctx context.Context, conversationID, runID, messageID string) (*MessageProgress, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	progress, err := getProgressManifest(ctx, tx, ProgressOwner{ConversationID: conversationID, RunID: runID, MessageID: messageID})
	if err != nil {
		return nil, err
	}
	if progress.Version == ProgressVersionOrdered {
		if err := loadMessageProgressBlocks(ctx, tx, conversationID, messageID, map[string]*MessageProgress{messageID: progress}); err != nil {
			return nil, err
		}
	}
	return progress, tx.Commit()
}

// ListByConversationWithProgress loads canonical parts and ordered progress with a bounded number of SQL queries.
func (r *MessageRepo) ListByConversationWithProgress(ctx context.Context, conversationID string) ([]MessageWithParts, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	items, ordered, err := listProgressConversationMessages(ctx, tx, conversationID)
	if err != nil {
		return nil, err
	}
	if err := loadConversationMessageParts(ctx, tx, conversationID, items); err != nil {
		return nil, err
	}
	if len(ordered) > 0 {
		if err := loadMessageProgressBlocks(ctx, tx, conversationID, "", ordered); err != nil {
			return nil, err
		}
	}
	return items, tx.Commit()
}

func listProgressConversationMessages(ctx context.Context, tx *sql.Tx, conversationID string) ([]MessageWithParts, map[string]*MessageProgress, error) {
	rows, err := tx.QueryContext(ctx, `SELECT m.id,m.conversation_id,m.role,m.status,m.parent_id,COALESCE(m.run_id,''),m.created_at,
		COALESCE(p.version,0),COALESCE(p.revision,0),COALESCE(p.finalized,0),
		COALESCE((SELECT NULLIF(rf.failure_code,'')
			FROM run_finalizations rf WHERE rf.run_id=r.id AND rf.conversation_id=m.conversation_id),COALESCE(r.failure_code,'')),
		EXISTS(SELECT 1 FROM run_finalizations pf WHERE pf.run_id=r.id AND pf.conversation_id=m.conversation_id AND pf.failure_code <> ''),
		COALESCE(r.source,''),COALESCE(r.plan_id,''),COALESCE(r.plan_version,0),COALESCE(r.user_message_id,''),
		COALESCE(orun.goal_id,''),COALESCE(gr.turn,0),
		CASE WHEN orun.source = ? AND COALESCE(gr.turn,0) > 1 THEN 1 ELSE 0 END,
		COALESCE(g.objective,''),
		EXISTS(SELECT 1 FROM conversation_task_resume_requests s WHERE s.run_id=r.id AND s.conversation_id=m.conversation_id
			AND s.task_id=r.conversation_task_id AND s.request_id='auto:' || s.task_id || ':' || r.continuation_of_run_id)
		FROM messages m
		LEFT JOIN runs r ON m.role='assistant' AND r.id=m.run_id AND r.conversation_id=m.conversation_id
		LEFT JOIN runs orun ON orun.conversation_id=m.conversation_id
			AND ((m.role='assistant' AND orun.id=m.run_id) OR (m.role='user' AND orun.user_message_id=m.id))
		LEFT JOIN goals g ON g.id = orun.goal_id AND g.conversation_id = m.conversation_id
		LEFT JOIN (
			SELECT id, ROW_NUMBER() OVER (PARTITION BY goal_id ORDER BY created_at,rowid) AS turn
			FROM runs WHERE source = ? AND goal_id IS NOT NULL AND goal_id != ''
		) gr ON gr.id = orun.id
		LEFT JOIN message_progress p ON p.message_id = m.id AND p.conversation_id = m.conversation_id AND p.run_id = m.run_id
		WHERE m.conversation_id = ? AND `+visibleConversationMessageSQL+` ORDER BY m.created_at,m.rowid`, RunSourceGoal, RunSourceGoal, conversationID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	items := []MessageWithParts{}
	ordered := map[string]*MessageProgress{}
	// 用户消息本身没有 run_id。认领时保存的 user_message_id 才能定位实施指令。
	confirmations := map[string]int{}
	autoInputs := map[string]bool{}
	for rows.Next() {
		var message Message
		var failureCode, source, planID, userMessageID, goalID, goalObjective string
		var planVersion, goalTurn int
		var goalSystemTurn, auto, finalizationPending bool
		progress := &MessageProgress{Parts: []ProgressPart{}}
		if err := rows.Scan(&message.ID, &message.ConversationID, &message.Role, &message.Status, &message.ParentID, &message.RunID,
			&message.CreatedAt, &progress.Version, &progress.Revision, &progress.Finalized, &failureCode, &finalizationPending,
			&source, &planID, &planVersion, &userMessageID, &goalID, &goalTurn, &goalSystemTurn, &goalObjective, &auto); err != nil {
			return nil, nil, err
		}
		item := MessageWithParts{Message: message, FailureCode: failureCode, GoalID: goalID, GoalTurn: goalTurn, GoalSystemTurn: goalSystemTurn, GoalObjective: goalObjective}
		if finalizationPending {
			item.Message.Status = StatusError
			if item.FailureCode == "" {
				item.FailureCode = string(RunFailureTerminalPersistence)
			}
		}
		if auto {
			autoInputs[userMessageID] = true
		}
		switch source {
		case RunSourcePlanGeneration:
			item.PlanGenerationID = planID
		case RunSourcePlanImplementation:
			confirmations[userMessageID] = planVersion
		}
		if message.Role == RoleAssistant {
			progress.ConversationID, progress.RunID, progress.MessageID = message.ConversationID, message.RunID, message.ID
			item.Progress = progress
			if progress.Version == ProgressVersionOrdered {
				ordered[message.ID] = progress
			}
		}
		items = append(items, item)
	}
	for i := range items {
		if items[i].Message.Role == RoleUser {
			items[i].PlanImplementationVersion = confirmations[items[i].Message.ID]
			items[i].AutoContinuation = autoInputs[items[i].Message.ID]
		}
	}
	return items, ordered, rows.Err()
}

func loadConversationMessageParts(ctx context.Context, tx *sql.Tx, conversationID string, items []MessageWithParts) error {
	if len(items) == 0 {
		return nil
	}
	positions := make(map[string]int, len(items))
	for i := range items {
		positions[items[i].Message.ID] = i
	}
	if err := loadAttachmentInfo(ctx, tx, conversationID, items, positions); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT p.id,p.message_id,p.seq,p.type,p.content,p.created_at
		FROM message_parts p JOIN messages m ON p.message_id = m.id WHERE m.conversation_id = ?
		AND `+visibleConversationMessageSQL+` AND p.type <> ?
		ORDER BY p.message_id,p.seq,p.rowid`, conversationID, PartThinkingFallback)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var part MessagePart
		if err := rows.Scan(&part.ID, &part.MessageID, &part.Seq, &part.Type, &part.Content, &part.CreatedAt); err != nil {
			return err
		}
		index, ok := positions[part.MessageID]
		if !ok {
			return fmt.Errorf("message part %s has no visible owner", part.ID)
		}
		items[index].Parts = append(items[index].Parts, part)
	}
	return rows.Err()
}

type progressPartLocation struct {
	message *MessageProgress
	index   int
}

func loadMessageProgressBlocks(ctx context.Context, tx *sql.Tx, conversationID, messageID string, messages map[string]*MessageProgress) error {
	locations, err := loadProgressPositions(ctx, tx, conversationID, messageID, messages)
	if err != nil {
		return err
	}
	if len(locations) == 0 {
		return nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+progressCallColumns+` FROM message_progress_calls c
		JOIN message_progress_parts p ON p.id = c.batch_id JOIN message_progress m ON m.message_id = p.message_id
		WHERE m.conversation_id = ? AND (? = '' OR m.message_id = ?) ORDER BY p.message_id,p.ordinal,c.ordinal`, conversationID, messageID, messageID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		call, err := scanProgressCall(rows)
		if err != nil {
			return err
		}
		location, exists := locations[call.BatchID]
		if !exists {
			return &ProgressConflictError{Kind: ProgressConflictIdentityMismatch, Stage: "progress.read", BatchID: safeProgressID(call.BatchID), CallID: safeProgressID(call.ID)}
		}
		part := &location.message.Parts[location.index]
		part.Calls = append(part.Calls, *call)
	}
	return rows.Err()
}

func loadProgressPositions(ctx context.Context, tx *sql.Tx, conversationID, messageID string, messages map[string]*MessageProgress) (map[string]progressPartLocation, error) {
	rows, err := tx.QueryContext(ctx, `SELECT p.message_id,p.id,p.kind,p.ordinal,p.revision,p.committed_length,p.sealed,p.break_before,p.is_thinking,
		COALESCE((SELECT GROUP_CONCAT(content,'') FROM (SELECT content FROM message_parts b WHERE b.progress_part_id = p.id
		AND b.message_id = p.message_id AND b.type = 'text' ORDER BY b.seq,b.id)),''),
		COALESCE((SELECT GROUP_CONCAT(content,'') FROM (SELECT content FROM message_parts b WHERE b.progress_part_id = p.id
		AND b.message_id = p.message_id AND b.type = 'thinking' ORDER BY b.seq,b.id)),''),
		COALESCE((SELECT GROUP_CONCAT(content,'') FROM (SELECT content FROM message_parts b WHERE b.progress_part_id = p.id
		AND b.message_id = p.message_id AND b.type = 'thinking_fallback' ORDER BY b.seq,b.id)),'')
		FROM message_progress_parts p JOIN message_progress m ON m.message_id = p.message_id
		WHERE m.conversation_id = ? AND (? = '' OR m.message_id = ?) ORDER BY p.message_id,p.ordinal`, conversationID, messageID, messageID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	locations := map[string]progressPartLocation{}
	for rows.Next() {
		var ownerID, thinkingFallback string
		part := ProgressPart{Calls: []ProgressCall{}}
		if err := rows.Scan(&ownerID, &part.ID, &part.Kind, &part.Ordinal, &part.Revision, &part.CommittedLength, &part.Sealed,
			&part.BreakBefore, &part.IsThinking, &part.Text, &part.Thinking, &thinkingFallback); err != nil {
			return nil, err
		}
		if part.IsThinking && !part.Sealed && thinkingFallback != "" {
			part.Thinking = thinkingFallback
		}
		progress, exists := messages[ownerID]
		if !exists {
			return nil, &ProgressConflictError{Kind: ProgressConflictOwnerMismatch, Stage: "progress.read", PartID: safeProgressID(part.ID)}
		}
		if int64(len(part.Text)) != part.CommittedLength {
			return nil, &ProgressConflictError{Kind: ProgressConflictLengthMismatch, Stage: "progress.read.length", PartID: safeProgressID(part.ID), ExpectedLength: part.CommittedLength, ActualLength: int64(len(part.Text))}
		}
		if part.Kind == ProgressPartToolBatch {
			locations[part.ID] = progressPartLocation{message: progress, index: len(progress.Parts)}
		}
		progress.Parts = append(progress.Parts, part)
	}
	return locations, rows.Err()
}
