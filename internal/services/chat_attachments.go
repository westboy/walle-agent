// Package services 将桌面附件操作交给会话仓储和统一执行入口。
package services

import (
	"context"
	"encoding/base64"

	"walle-agent/internal/agent"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

// AttachmentMessageInput 表示一个可不含文字的普通对话请求。
type AttachmentMessageInput struct {
	ConversationID  string   `json:"conversationId"`
	Content         string   `json:"content"`
	ModelRef        string   `json:"modelRef"`
	PresetID        string   `json:"presetId"`
	ApprovalMode    string   `json:"approvalMode"`
	ReasoningEffort string   `json:"reasoningEffort"`
	AttachmentIDs   []string `json:"attachmentIds"`
}

// StageAttachment 只暂存用户选中的字节，绝不按传入的名称访问主机。
func (s *ChatService) StageAttachment(conversationID, name, encoded string) (storage.AttachmentInfo, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return storage.AttachmentInfo{}, err
	}
	defer op.Done()
	info, data, err := agent.DecodeAttachment(name, encoded)
	if err != nil {
		return storage.AttachmentInfo{}, err
	}
	return s.msgRepo.StageAttachment(op.Context, conversationID, info, data)
}

// GetAttachmentData 按会话读取预览数据，列表加载不携带原件。
func (s *ChatService) GetAttachmentData(conversationID, id string) (string, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return "", err
	}
	defer op.Done()
	file, err := s.msgRepo.Attachment(op.Context, conversationID, id)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(file.Data), nil
}

// DiscardAttachment 清除尚未提交的附件。
func (s *ChatService) DiscardAttachment(conversationID, id string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	return s.msgRepo.DiscardAttachment(op.Context, conversationID, id)
}

// SendWithAttachments 按草稿顺序提交附件和正文，复用普通对话的模型与审批设置。
func (s *ChatService) SendWithAttachments(in AttachmentMessageInput) (*SendResult, error) {
	return s.sendMessage(in.ConversationID, in.Content, in.ModelRef, in.PresetID, in.ReasoningEffort, tools.PermissionMode(in.ApprovalMode), in.AttachmentIDs)
}
