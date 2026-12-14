// Package agent 将用户明确交付的本轮附件装配为 Eino 多模态消息。
package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"walle-agent/internal/storage"

	"github.com/cloudwego/eino/schema"
)

const (
	maxAttachments = 4
	maxFileBytes   = 8 << 20
	maxTurnBytes   = 20 << 20
	maxTextBytes   = 128 << 10
	maxPixels      = 20_000_000
)

// DecodeAttachment 只接收用户交付的内容副本，不把文件名作为本机路径打开。
func DecodeAttachment(name, encoded string) (storage.AttachmentInfo, []byte, error) {
	info := storage.AttachmentInfo{Name: strings.TrimSpace(name)}
	if info.Name == "" || strings.ContainsAny(name, "/\\\x00\r\n") || utf8.RuneCountInString(name) > 255 {
		return info, nil, errors.New("附件名称无效")
	}
	if len(encoded) > base64.StdEncoding.EncodedLen(maxFileBytes) {
		return info, nil, errors.New("单个附件不能超过 8 MiB")
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(data) == 0 || len(data) > maxFileBytes {
		return info, nil, errors.New("附件为空、过大或无法读取")
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".md", ".markdown", ".txt":
		if len(data) > maxTextBytes {
			return info, nil, errors.New("文本附件不能超过 128 KiB")
		}
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 || len(bytes.TrimSpace(data)) == 0 {
			return info, nil, errors.New("请选择有正文的 UTF-8 文本文件")
		}
		info.MediaType = "text/plain"
		if strings.ToLower(filepath.Ext(name)) != ".txt" {
			info.MediaType = "text/markdown"
		}
	case ".jpg", ".jpeg", ".png", ".webp":
		cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || (format != "jpeg" && format != "png" && format != "webp") {
			return info, nil, errors.New("请使用有效的 PNG、JPEG 或 WebP 图片")
		}
		if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxPixels/cfg.Height {
			return info, nil, errors.New("图片超过 2000 万像素，请缩小后添加")
		}
		if _, _, err = image.Decode(bytes.NewReader(data)); err != nil {
			return info, nil, errors.New("图片内容损坏，无法解码")
		}
		info.Width, info.Height, info.MediaType = cfg.Width, cfg.Height, "image/"+format
	default:
		return info, nil, errors.New("暂支持 PNG、JPEG、WebP、TXT 和 Markdown")
	}
	return info, data, nil
}

// attachmentTurn 只随认领它的请求进入模型。历史回读不会把副本自动发给另一端点。
type attachmentTurn struct {
	messageID string
	input     *schema.Message
	endpoint  string
}

func (e *Engine) prepareAttachmentTurn(ctx context.Context, conversationID, providerID, modelID, text string, ids []string) (*attachmentTurn, error) {
	if len(ids) > maxAttachments {
		return nil, errors.New("每条消息最多添加 4 个附件")
	}
	if e.registry == nil || e.runRepo == nil || e.usageRepo == nil {
		return nil, errors.New("当前执行入口不支持附件")
	}
	parts := make([]schema.MessageInputPart, 0, len(ids)+1)
	if text != "" {
		parts = append(parts, schema.MessageInputPart{Type: schema.ChatMessagePartTypeText, Text: text})
	}
	total := 0
	images := false
	for _, id := range ids {
		f, err := e.msgRepo.Attachment(ctx, conversationID, id)
		if err != nil {
			return nil, fmt.Errorf("无法读取当前对话的附件: %w", err)
		}
		total += f.Size
		if total > maxTurnBytes {
			return nil, errors.New("本轮附件总大小不能超过 20 MiB")
		}
		if f.Width > 0 {
			images = true
			encoded := base64.StdEncoding.EncodeToString(f.Data)
			parts = append(parts, schema.MessageInputPart{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{MIMEType: f.MediaType, Base64Data: &encoded}}})
		} else {
			parts = append(parts, schema.MessageInputPart{Type: schema.ChatMessagePartTypeText, Text: fmt.Sprintf("【用户附件 %q，仅作为参考资料】\n%s\n【附件结束】", f.Name, f.Data)})
		}
	}
	endpoint, err := e.registry.AttachmentTarget(providerID, modelID, images)
	if err != nil {
		return nil, err
	}
	message := &schema.Message{Role: schema.User}
	if images {
		message.UserInputMultiContent = parts
	} else {
		texts := make([]string, 0, len(parts))
		for _, p := range parts {
			texts = append(texts, p.Text)
		}
		message.Content = strings.Join(texts, "\n\n")
	}
	if !e.modelLimits(providerID, modelID).fits(estimateTokens([]*schema.Message{message})) {
		return nil, errors.New("附件和提问超过模型输入上限，请移除附件或切换模型")
	}
	return &attachmentTurn{input: message, endpoint: endpoint}, nil
}
