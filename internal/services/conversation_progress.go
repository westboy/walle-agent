package services

import (
	"context"
	"errors"

	"walle-agent/internal/storage"
)

// MessageProgressDTO 描述同一助手消息已提交的正文、思考和工具批次顺序。
type MessageProgressDTO struct {
	ConversationID string            `json:"conversationId"`
	RunID          string            `json:"runId"`
	MessageID      string            `json:"messageId"`
	Version        int               `json:"version"`
	Revision       int64             `json:"revision"`
	Finalized      bool              `json:"finalized"`
	Parts          []ProgressPartDTO `json:"parts"`
}

// ProgressPartDTO 是已提交的可见正文/思考片段或工具批次。
type ProgressPartDTO struct {
	ID              string            `json:"id"`
	Kind            string            `json:"kind"`
	Text            string            `json:"text"`
	Thinking        string            `json:"thinking"`
	Ordinal         int64             `json:"ordinal"`
	Revision        int64             `json:"revision"`
	CommittedLength int64             `json:"committedLength"`
	Sealed          bool              `json:"sealed"`
	BreakBefore     bool              `json:"breakBefore"`
	Calls           []ProgressCallDTO `json:"calls"`
}

// ProgressCallDTO 保留调用标识和可公开的执行状态。
type ProgressCallDTO struct {
	ID         string `json:"id"`
	Tool       string `json:"tool"`
	Label      string `json:"label"`
	Status     string `json:"status"`
	Reason     string `json:"reason"`
	Ordinal    int    `json:"ordinal"`
	Revision   int64  `json:"revision"`
	Started    bool   `json:"started"`
	Reviewable bool   `json:"reviewable,omitempty"`
	DurationMS *int64 `json:"durationMs,omitempty"`
}

// ProgressToolDetailDTO 是批次展开后可读取的有限诊断内容。
type ProgressToolDetailDTO struct {
	CallID string `json:"callId"`
	Input  string `json:"input,omitempty"`
	Output string `json:"output,omitempty"`
	Error  string `json:"error,omitempty"`
}

// GetProgressToolDetails 只查看调用标识可证明且属于所选批次的现有诊断。
func (s *RunResultService) GetProgressToolDetails(conversationID, runID, messageID, batchID string) ([]ProgressToolDetailDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	ctx := op.Context
	run, err := s.authorizeRun(ctx, conversationID, runID)
	if err != nil {
		return nil, err
	}
	if s.messageRepo == nil {
		return nil, storage.ErrNotFound
	}
	snapshot, err := s.messageRepo.GetMessageProgress(ctx, run.ConversationID, run.ID, messageID)
	if err != nil {
		return nil, err
	}
	var batch *storage.ProgressPart
	counts := make(map[string]int)
	for i := range snapshot.Parts {
		part := &snapshot.Parts[i]
		if part.ID == batchID && part.Kind == storage.ProgressPartToolBatch {
			batch = part
		}
		for _, call := range part.Calls {
			if call.UpstreamID != "" {
				counts[call.UpstreamID]++
			}
		}
	}
	if batch == nil {
		return nil, storage.ErrNotFound
	}
	out := make([]ProgressToolDetailDTO, 0)
	if _, err := s.runRepo.GetFullAccess(ctx, run.ConversationID, run.ID); err == nil {
		return out, nil
	} else if !errors.Is(err, storage.ErrNotFound) {
		return nil, err
	}

	const maxDetailedCalls = 128
	ids := make([]string, 0, min(len(batch.Calls), maxDetailedCalls))
	details := make(map[string]ProgressToolDetailDTO)
	seenIDs := make(map[string]bool)
	for _, call := range batch.Calls {
		if len(ids) == maxDetailedCalls {
			break
		}
		// 未知工具没有真实执行结果。旧轨迹可能还保存了模型编造的名称和原始参数。
		if call.Name == "unknown_tool" {
			continue
		}
		info := ProgressToolDetailDTO{CallID: call.ID}
		if !seenIDs[call.ID] {
			seenIDs[call.ID] = true
			ids = append(ids, call.ID)
			details[call.ID] = info
		}
		// 旧事件没有内部调用 ID 时，只在该上游 ID 全消息唯一时回退查询。
		if call.UpstreamID != "" && counts[call.UpstreamID] == 1 && !seenIDs[call.UpstreamID] {
			seenIDs[call.UpstreamID] = true
			ids = append(ids, call.UpstreamID)
			details[call.UpstreamID] = info
		}
	}
	recorded, err := s.trajRepo.ListToolDetails(ctx, run.ID, ids)
	if err != nil {
		return nil, err
	}
	for _, entry := range recorded {
		info := details[entry.CallID]
		if entry.Type == "tool_call" {
			info.Input = entry.Input
		} else {
			info.Output, info.Error = entry.Output, entry.Error
		}
		details[entry.CallID] = info
	}
	for _, id := range ids {
		info := details[id]
		if info.Input != "" || info.Output != "" || info.Error != "" {
			out = append(out, info)
		}
	}
	return out, nil
}

// GetMessageProgress 回查给定助手消息的有序快照。
func (s *ChatService) GetMessageProgress(conversationID, runID, messageID string) (*MessageProgressDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	progress, err := s.msgRepo.GetMessageProgress(op.Context, conversationID, runID, messageID)
	if err != nil {
		return nil, err
	}
	return toMessageProgressDTO(progress), nil
}

func toMessageProgressDTO(progress *storage.MessageProgress) *MessageProgressDTO {
	if progress == nil {
		return nil
	}
	result := &MessageProgressDTO{
		ConversationID: progress.ConversationID, RunID: progress.RunID, MessageID: progress.MessageID,
		Version: progress.Version, Revision: progress.Revision, Finalized: progress.Finalized,
		Parts: make([]ProgressPartDTO, 0, len(progress.Parts)),
	}
	for _, part := range progress.Parts {
		kind := part.Kind
		if part.IsThinking {
			kind = "thinking"
		} else if kind == storage.ProgressPartToolBatch {
			kind = "tools"
		}
		item := ProgressPartDTO{
			ID: part.ID, Kind: kind, Text: part.Text, Thinking: part.Thinking, Ordinal: part.Ordinal, Revision: part.Revision,
			CommittedLength: part.CommittedLength, Sealed: part.Sealed, BreakBefore: part.BreakBefore,
			Calls: make([]ProgressCallDTO, 0, len(part.Calls)),
		}
		for _, call := range part.Calls {
			item.Calls = append(item.Calls, ProgressCallDTO{
				ID: call.ID, Tool: call.Name, Label: progressToolLabel(call.Name), Status: call.State, Reason: call.Reason,
				Ordinal: call.Ordinal, Revision: call.Revision, Started: call.Started, DurationMS: call.DurationMS,
				Reviewable: call.State == storage.ProgressCallUnknown && call.OperationID != "",
			})
		}
		result.Parts = append(result.Parts, item)
	}
	return result
}

func progressToolLabel(name string) string {
	switch name {
	case "unknown_tool":
		return "未知工具"
	case "file_read":
		return "读取文件"
	case "dir_list":
		return "列出目录"
	case "grep":
		return "搜索文件"
	case "file_write":
		return "写入文件"
	case "shell_exec":
		return "运行命令"
	case "web_fetch":
		return "读取网页"
	default:
		return name
	}
}
