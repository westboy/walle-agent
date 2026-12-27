// Package agent 将用户交付与本轮继承的附件装配为 Eino 多模态消息。
package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"walle-agent/internal/provider"
	"walle-agent/internal/rag"
	"walle-agent/internal/storage"

	"github.com/cloudwego/eino/schema"
)

const (
	maxAttachments           = 20
	maxFileBytes             = 8 << 20
	maxTurnBytes             = 20 << 20
	maxTextBytes             = 128 << 10
	maxPixels                = 20_000_000
	inheritedAttachmentTurns = 2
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
	switch ext := strings.ToLower(filepath.Ext(name)); {
	case rag.IsTextExtension(ext):
		info.Delivery = storage.AttachmentDeliveryInline
		if len(data) > maxTextBytes {
			return info, nil, errors.New("文本附件不能超过 128 KiB")
		}
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 || len(bytes.TrimSpace(data)) == 0 {
			return info, nil, errors.New("请选择有正文的 UTF-8 文本文件")
		}
		info.MediaType = "text/plain"
		if ext == ".md" || ext == ".markdown" {
			info.MediaType = "text/markdown"
		}
	case ext == ".pdf":
		// 有文本层的 PDF 直接抽取正文内联，纯文本模型也可用；扫描件或损坏 PDF 回退工作区交付。
		if text, truncated, err := rag.ParsePDFBytes(data, maxTextBytes); err == nil {
			if cleaned := sanitizeExtractedText(text); cleaned != "" {
				if truncated {
					cleaned = strings.TrimSpace(cleaned) + attachmentTruncateNote
				}
				info.Delivery = storage.AttachmentDeliveryInline
				info.MediaType = "text/plain"
				return info, []byte(truncateAttachmentText(cleaned)), nil
			}
		}
		info.Delivery = storage.AttachmentDeliveryWorkspace
		info.MediaType = workspaceAttachmentMediaType(name)
	case ext == ".docx" || ext == ".xlsx" || ext == ".pptx":
		if text, ok := extractDocumentText(ext, data); ok {
			info.Delivery = storage.AttachmentDeliveryInline
			info.MediaType = "text/plain"
			return info, []byte(text), nil
		}
		// 抽取失败（如文档结构损坏或无正文）不拦截用户，回退为工作区文件交付。
		info.Delivery = storage.AttachmentDeliveryWorkspace
		info.MediaType = workspaceAttachmentMediaType(name)
	case ext == ".jpg" || ext == ".jpeg" || ext == ".png" || ext == ".webp":
		info.Delivery = storage.AttachmentDeliveryInline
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
		info.Delivery = storage.AttachmentDeliveryWorkspace
		info.MediaType = workspaceAttachmentMediaType(name)
	}
	return info, data, nil
}

func workspaceAttachmentMediaType(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".pdf":
		return "application/pdf"
	case ".zip":
		return "application/zip"
	case ".docx":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	case ".xlsx":
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	case ".pptx":
		return "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	default:
		return "application/octet-stream"
	}
}

// AttachmentPlan 是确认界面与授权证据使用的无路径附件清单。
type AttachmentPlan struct {
	Refs         []storage.RunAttachmentRefInput
	Attachments  []storage.AttachmentInfo
	EndpointHash string
}

// attachmentTurn 只随认领它的请求进入模型；历史自动继承按原消息位置重建。
type attachmentTurn struct {
	messageID     string
	input         *schema.Message
	endpoint      string
	endpointHash  string
	refs          []storage.RunAttachmentRefInput
	historyInputs map[string]*schema.Message
	loaded        map[string]bool
	files         map[string]*storage.Attachment
}

type selectedAttachment struct {
	file      *storage.Attachment
	source    string
	messageID string
}

// InspectAttachments 在不创建消息或 Run 的前提下解析最终附件集合，供完全访问确认展示。
func (e *Engine) InspectAttachments(ctx context.Context, conversationID, providerID, modelID, text string, ids []string) (AttachmentPlan, error) {
	turn, err := e.prepareAttachmentTurn(ctx, conversationID, providerID, modelID, text, ids, e.attachmentWorkspaceBound(ctx, conversationID, nil))
	if err != nil {
		return AttachmentPlan{}, err
	}
	if turn == nil {
		return AttachmentPlan{}, nil
	}
	return AttachmentPlan{Refs: append([]storage.RunAttachmentRefInput(nil), turn.refs...), Attachments: attachmentInfos(turn.loadedFiles()), EndpointHash: turn.endpointHash}, nil
}

func (t *attachmentTurn) loadedFiles() []*storage.Attachment {
	if t == nil {
		return nil
	}
	files := make([]*storage.Attachment, 0, len(t.refs))
	for _, ref := range t.refs {
		if file := t.files[ref.AttachmentID]; file != nil {
			files = append(files, file)
		}
	}
	return files
}

func attachmentInfos(files []*storage.Attachment) []storage.AttachmentInfo {
	out := make([]storage.AttachmentInfo, 0, len(files))
	for _, file := range files {
		if file != nil {
			out = append(out, file.AttachmentInfo)
		}
	}
	return out
}

func (e *Engine) prepareAttachmentTurn(ctx context.Context, conversationID, providerID, modelID, text string, ids []string, workspaceBound bool) (*attachmentTurn, error) {
	if len(ids) > maxAttachments {
		return nil, fmt.Errorf("每条消息最多添加 %d 个附件", maxAttachments)
	}
	seenIDs := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == "" || seenIDs[id] {
			return nil, errors.New("附件 ID 为空或重复")
		}
		seenIDs[id] = true
	}
	if e.msgRepo == nil {
		if len(ids) > 0 {
			return nil, errors.New("当前执行入口不支持附件")
		}
		return nil, nil
	}
	candidates, err := e.msgRepo.RecentAttachmentCandidates(ctx, conversationID, inheritedAttachmentTurns)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 && len(candidates) == 0 {
		return nil, nil
	}
	if e.registry == nil {
		return nil, errors.New("当前执行入口不支持附件")
	}
	endpoint, err := e.registry.AttachmentTarget(providerID, modelID, false)
	if err != nil {
		return nil, err
	}
	imageSupport, err := e.registry.AttachmentImageSupport(providerID, modelID)
	if err != nil {
		return nil, err
	}
	endpointHash := attachmentEndpointHash(endpoint)
	limits := e.modelLimits(providerID, modelID)
	history, err := e.msgRepo.ListByConversationWithAttachments(ctx, conversationID)
	if err != nil {
		return nil, err
	}
	historyByID := make(map[string]storage.MessageWithParts, len(history))
	for _, item := range history {
		historyByID[item.Message.ID] = item
	}

	selected := make([]selectedAttachment, 0, maxAttachments)
	totalBytes := 0
	estimated := 4 + provider.EstimateTextTokens(text)
	for _, id := range ids {
		file, err := e.msgRepo.Attachment(ctx, conversationID, id)
		if err != nil {
			return nil, fmt.Errorf("无法读取当前对话的附件: %w", err)
		}
		if file.Size <= 0 || totalBytes+file.Size > maxTurnBytes {
			return nil, errors.New("本轮附件总大小不能超过 20 MiB")
		}
		source := storage.AttachmentRefExplicit
		if file.MessageID == "" {
			source = storage.AttachmentRefNew
		}
		if file.Width > 0 && imageSupport != "supported" {
			if _, err := e.registry.AttachmentTarget(providerID, modelID, true); err != nil {
				return nil, err
			}
		}
		_, tokens, err := attachmentPart(file)
		if err != nil {
			return nil, err
		}
		if !limits.fits(estimated + tokens) {
			return nil, errors.New("附件和提问超过模型输入上限，请移除附件或切换模型")
		}
		estimated += tokens
		totalBytes += file.Size
		selected = append(selected, selectedAttachment{file: file, source: source, messageID: file.MessageID})
	}

	skipped := 0
	skipReasons := make(map[string]bool)
	historyBaseAdded := make(map[string]bool)
	for _, candidate := range candidates {
		if seenIDs[candidate.ID] {
			continue
		}
		seenIDs[candidate.ID] = true
		skip := func(reason string) {
			skipped++
			skipReasons[reason] = true
		}
		if candidate.EndpointHash == "" || candidate.EndpointHash != endpointHash {
			skip("端点不同或端点未知")
			continue
		}
		if candidate.Size <= 0 {
			skip("附件大小无效")
			continue
		}
		// 自动继承的附件不能因为当前会话解绑工作区而阻断纯文本消息；显式选择的附件仍走明确报错。
		if candidate.Delivery == storage.AttachmentDeliveryWorkspace && !workspaceBound {
			skip("会话未绑定工作区")
			continue
		}
		if candidate.Width > 0 && imageSupport != "supported" {
			skip("模型图片能力不足")
			continue
		}
		if len(selected) >= maxAttachments || totalBytes+candidate.Size > maxTurnBytes {
			skip("超过数量或大小限制")
			continue
		}
		file, err := e.msgRepo.Attachment(ctx, conversationID, candidate.ID)
		if err != nil {
			return nil, fmt.Errorf("无法读取历史附件: %w", err)
		}
		_, tokens, err := attachmentPart(file)
		if err != nil {
			return nil, err
		}
		baseTokens := 0
		if !historyBaseAdded[candidate.MessageID] {
			baseTokens = 4 + provider.EstimateTextTokens(messagePartsText(historyByID[candidate.MessageID].Parts))
		}
		if !limits.fits(estimated + tokens + baseTokens) {
			skip("超过上下文预算")
			continue
		}
		estimated += tokens + baseTokens
		historyBaseAdded[candidate.MessageID] = true
		totalBytes += candidate.Size
		selected = append(selected, selectedAttachment{file: file, source: storage.AttachmentRefInherited, messageID: candidate.MessageID})
	}

	turn := &attachmentTurn{
		endpoint: endpoint, endpointHash: endpointHash,
		historyInputs: make(map[string]*schema.Message), loaded: make(map[string]bool, len(selected)),
		files: make(map[string]*storage.Attachment, len(selected)),
	}
	for pos, item := range selected {
		ref := storage.RunAttachmentRefInput{AttachmentID: item.file.ID, Source: item.source, Ordinal: pos, EndpointHash: endpointHash}
		turn.refs = append(turn.refs, ref)
		turn.loaded[item.file.ID] = true
		turn.files[item.file.ID] = item.file
	}

	currentParts := make([]schema.MessageInputPart, 0, len(selected)+2)
	if text != "" {
		currentParts = append(currentParts, schema.MessageInputPart{Type: schema.ChatMessagePartTypeText, Text: text})
	}
	for _, item := range selected {
		if item.source == storage.AttachmentRefInherited {
			continue
		}
		part, _, err := attachmentPart(item.file)
		if err != nil {
			return nil, err
		}
		currentParts = append(currentParts, part)
	}
	if skipped > 0 {
		reasons := make([]string, 0, len(skipReasons))
		for reason := range skipReasons {
			reasons = append(reasons, reason)
		}
		sort.Strings(reasons)
		notice := fmt.Sprintf("【本轮未自动载入 %d 个历史附件（%s）。附件仍保留在会话中，可再次引用。】", skipped, strings.Join(reasons, "、"))
		if limits.fits(estimated + provider.EstimateTextTokens(notice)) {
			currentParts = append(currentParts, schema.MessageInputPart{Type: schema.ChatMessagePartTypeText, Text: notice})
		}
	}
	if len(currentParts) > 0 {
		turn.input = messageFromAttachmentParts(currentParts)
	}

	inheritedByMessage := make(map[string][]selectedAttachment)
	for _, item := range selected {
		if item.source == storage.AttachmentRefInherited {
			inheritedByMessage[item.messageID] = append(inheritedByMessage[item.messageID], item)
		}
	}
	for messageID, items := range inheritedByMessage {
		mwp := historyByID[messageID]
		parts := make([]schema.MessageInputPart, 0, len(items)+1)
		if text := messagePartsText(mwp.Parts); text != "" {
			parts = append(parts, schema.MessageInputPart{Type: schema.ChatMessagePartTypeText, Text: text})
		}
		for _, item := range items {
			part, _, err := attachmentPart(item.file)
			if err != nil {
				return nil, err
			}
			parts = append(parts, part)
		}
		loaded, total := 0, len(mwp.Attachments)
		for _, info := range mwp.Attachments {
			if turn.loaded[info.ID] {
				loaded++
			}
		}
		if total > loaded {
			notice := "【部分历史附件未载入本轮上下文。】"
			if loaded == 0 {
				notice = "【历史附件保留在会话中，本轮未载入。】"
			}
			parts = append(parts, schema.MessageInputPart{Type: schema.ChatMessagePartTypeText, Text: notice})
		}
		turn.historyInputs[messageID] = messageFromAttachmentParts(parts)
	}
	if len(turn.refs) == 0 && turn.input == nil {
		return nil, nil
	}
	return turn, nil
}

func attachmentEndpointHash(endpoint string) string {
	sum := sha256.Sum256([]byte(endpoint))
	return hex.EncodeToString(sum[:])
}

func attachmentText(file *storage.Attachment) string {
	return fmt.Sprintf("【用户附件 %q，仅作为参考资料】\n%s\n【附件结束】", file.Name, file.Data)
}

func attachmentPart(file *storage.Attachment) (schema.MessageInputPart, int, error) {
	if file.Width > 0 {
		encoded := base64.StdEncoding.EncodeToString(file.Data)
		return schema.MessageInputPart{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{
			MessagePartCommon: schema.MessagePartCommon{MIMEType: file.MediaType, Base64Data: &encoded},
		}}, provider.EstimateImageTokens(encoded), nil
	}
	if file.Delivery == storage.AttachmentDeliveryWorkspace {
		text := attachmentWorkspaceNotice(file)
		return schema.MessageInputPart{Type: schema.ChatMessagePartTypeText, Text: text}, provider.EstimateTextTokens(text), nil
	}
	text := attachmentText(file)
	return schema.MessageInputPart{Type: schema.ChatMessagePartTypeText, Text: text}, provider.EstimateTextTokens(text), nil
}

func messageFromAttachmentParts(parts []schema.MessageInputPart) *schema.Message {
	message := &schema.Message{Role: schema.User}
	images := false
	for _, part := range parts {
		if part.Image != nil {
			images = true
			break
		}
	}
	if images {
		message.UserInputMultiContent = parts
		return message
	}
	texts := make([]string, 0, len(parts))
	for _, part := range parts {
		texts = append(texts, part.Text)
	}
	message.Content = strings.Join(texts, "\n\n")
	return message
}

func messagePartsText(parts []storage.MessagePart) string {
	var text strings.Builder
	for _, part := range parts {
		if part.Type == storage.PartText {
			text.WriteString(part.Content)
		}
	}
	return text.String()
}
