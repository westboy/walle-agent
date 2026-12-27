package agent

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"strings"
	"testing"

	"walle-agent/internal/provider"
	"walle-agent/internal/storage"

	"github.com/cloudwego/eino/schema"
)

func TestInspectAttachmentsEnforcesTwentyLimit(t *testing.T) {
	engine := NewEngine(EngineDeps{})
	ids := make([]string, maxAttachments)
	for index := range ids {
		ids[index] = fmt.Sprintf("attachment-%d", index)
	}
	if _, err := engine.InspectAttachments(t.Context(), "conversation", "provider", "model", "", ids); err == nil || err.Error() != "当前执行入口不支持附件" {
		t.Fatalf("%d attachments should pass the count check: %v", maxAttachments, err)
	}
	ids = append(ids, "extra")
	if _, err := engine.InspectAttachments(t.Context(), "conversation", "provider", "model", "", ids); err == nil || err.Error() != "每条消息最多添加 20 个附件" {
		t.Fatalf("%d attachments should be rejected: %v", len(ids), err)
	}
}

func TestDecodeAttachmentValidatesContentAndBounds(t *testing.T) {
	encode := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	for _, c := range []struct{ name, data string }{
		{"bad.png", encode("not an image")}, {"bad.txt", encode("a\x00b")}, {"blank.md", encode("   ")},
		{"..\\path.txt", encode("sample")}, {"empty.txt", ""}, {"bad.json", encode("a\x00b")},
		{"large.txt", encode(strings.Repeat("a", maxTextBytes+1))},
	} {
		if _, _, err := DecodeAttachment(c.name, c.data); err == nil {
			t.Errorf("accepted %s", c.name)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 750, 600)), nil); err != nil {
		t.Fatal(err)
	}
	data := base64.StdEncoding.EncodeToString(buf.Bytes())
	info, got, err := DecodeAttachment("测试.jpg", data)
	if err != nil || info.MediaType != "image/jpeg" || info.Height != 600 || !bytes.Equal(got, buf.Bytes()) {
		t.Fatal(info, err)
	}
	input := &schema.Message{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{
		{Type: schema.ChatMessagePartTypeText, Text: "测试"},
		{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{Base64Data: &data, MIMEType: info.MediaType}}},
	}}
	if count := estimateTokens([]*schema.Message{input}); count != 4+2+1024 {
		t.Fatalf("context estimate %d", count)
	}
}

func TestAttachmentInheritanceSkipsOverBudgetWithoutDroppingFile(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	ctx := t.Context()
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	models, err := json.Marshal([]provider.ModelMeta{{ID: "tiny", ContextWindow: 100, InputTokenLimit: 50}})
	if err != nil {
		t.Fatal(err)
	}
	providers := storage.NewProviderRepo(db)
	if err := providers.Create(ctx, &storage.Provider{ID: "p", Type: "openai-compatible", Name: "tiny", BaseURL: "https://example.test/v1", ModelsJSON: string(models), Enabled: true}); err != nil {
		t.Fatal(err)
	}
	registry, err := provider.NewRegistry(providers)
	if err != nil {
		t.Fatal(err)
	}
	conversations := storage.NewConversationRepo(db)
	messages := storage.NewMessageRepo(db)
	runs := storage.NewRunRepo(db)
	conversation := &storage.Conversation{Title: "预算", ModelID: "p::tiny"}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	attachment, err := messages.StageAttachment(ctx, conversation.ID, storage.AttachmentInfo{Name: "large.txt", MediaType: "text/plain"}, []byte(strings.Repeat("a", 300)))
	if err != nil {
		t.Fatal(err)
	}
	endpoint := attachmentEndpointHash("p|https://example.test/v1")
	if _, err := runs.Prepare(ctx, storage.PrepareRunInput{ConversationID: conversation.ID, ModelRef: conversation.ModelID, Content: "first", AttachmentIDs: []string{attachment.ID}, AttachmentEndpointHash: endpoint}); err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(EngineDeps{Registry: registry, MsgRepo: messages, RunRepo: runs})
	turn, err := engine.prepareAttachmentTurn(ctx, conversation.ID, "p", "tiny", "continue", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if turn == nil || len(turn.refs) != 0 || turn.input == nil || !strings.Contains(turn.input.Content, "超过上下文预算") {
		t.Fatalf("over-budget inheritance = %+v", turn)
	}
	if _, err := messages.Attachment(ctx, conversation.ID, attachment.ID); err != nil {
		t.Fatalf("skipped attachment was removed: %v", err)
	}
}
