package services

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/events"
	"walle-agent/internal/provider"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

func TestChatAttachmentsEndToEnd(t *testing.T) {
	mock := newMockOpenAIServer([]string{"图表中的销售趋势"})
	defer mock.server.Close()
	_, cfg, bus, db := setupE2E(t, mock.url())
	saved, err := cfg.SaveProvider(ProviderInput{Name: "mock", Type: "openai-compatible", BaseURL: mock.url(), APIKey: "fixture", Enabled: true, Models: []provider.ModelMeta{
		{ID: "vision", ContextWindow: 32000, InputModalities: []string{"text", "image"}},
		{ID: "text", ContextWindow: 32000, InputModalities: []string{"text"}},
		{ID: "old", ContextWindow: 32000},
	}})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := provider.NewRegistry(storage.NewProviderRepo(db))
	if err != nil {
		t.Fatal(err)
	}
	convs, msgs, usage := storage.NewConversationRepo(db), storage.NewMessageRepo(db), storage.NewUsageRepo(db)
	engine := agent.NewEngine(agent.EngineDeps{
		Bus: bus, Registry: reg, ConvRepo: convs, MsgRepo: msgs, RunRepo: storage.NewRunRepo(db, testTaskPolicy()),
		UsageRepo: usage, Settings: storage.NewSettingsRepo(db), ToolReg: tools.NewRegistry(), EnableConversationProgress: true,
	})
	chat := NewChatService(engine, convs, msgs)
	ref := func(id string) string { return agent.MakeModelRef(saved.ID, id) }
	conv, err := chat.CreateConversation(ref("vision"), "")
	if err != nil {
		t.Fatal(err)
	}
	var pngBytes bytes.Buffer
	if err := png.Encode(&pngBytes, image.NewRGBA(image.Rect(0, 0, 720, 640))); err != nil {
		t.Fatal(err)
	}
	b64 := base64.StdEncoding.EncodeToString(pngBytes.Bytes())
	photo, err := chat.StageAttachment(conv.ID, "sample.png", b64)
	if err != nil {
		t.Fatal(err)
	}
	if photo.Width != 720 || photo.Height != 640 {
		t.Fatal(photo)
	}
	for _, name := range []string{"text", "old"} {
		if _, err := chat.SendWithAttachments(AttachmentMessageInput{ConversationID: conv.ID, ModelRef: ref(name), AttachmentIDs: []string{photo.ID}}); err == nil {
			t.Fatal("wrong model accepted")
		}
	}
	if rows, err := chat.ListMessages(conv.ID); err != nil || len(rows) != 0 {
		t.Fatal("failed submission created a turn", err)
	}
	ch, stop := bus.Subscribe("chat:event")
	defer stop()
	send := func(model, content string, ids ...string) string {
		t.Helper()
		run, err := chat.SendWithAttachments(AttachmentMessageInput{ConversationID: conv.ID, Content: content, ModelRef: ref(model), AttachmentIDs: ids})
		if err != nil {
			t.Fatal(err)
		}
		timeout := time.After(5 * time.Second)
		for {
			select {
			case <-timeout:
				t.Fatal("no terminal event")
			case v := <-ch:
				ev := v.(events.StreamEvent)
				if ev.RunID != run.RunID {
					continue
				}
				if ev.Type == events.EventError {
					t.Fatalf("run: %+v", ev.Payload)
				}
				if ev.Type == events.EventDone {
					mock.mu.Lock()
					defer mock.mu.Unlock()
					raw, err := json.Marshal(mock.lastRequest["messages"])
					if err != nil {
						t.Fatal(err)
					}
					return string(raw)
				}
			}
		}
	}
	raw := send("vision", "", photo.ID)
	if !strings.Contains(raw, "data:image/png;base64,"+b64) {
		t.Fatal("image-only payload missing")
	}
	rows, err := chat.ListMessages(conv.ID)
	if err != nil || len(rows) != 2 || len(rows[0].Attachments) != 1 {
		t.Fatal(rows, err)
	}
	encoded, _ := json.Marshal(rows)
	if bytes.Contains(encoded, []byte(b64)) {
		t.Fatal("list includes file bytes")
	}
	receipts, err := usage.ListConversationRequests(t.Context(), conv.ID, 10, 0)
	if err != nil || len(receipts) != 1 || receipts[0].Context.EstimateSource != "image_tiles" {
		t.Fatal(receipts, err)
	}
	doc, err := chat.StageAttachment(conv.ID, "notes.md", base64.StdEncoding.EncodeToString([]byte("UNIQUE_FILE_TEXT")))
	if err != nil {
		t.Fatal(err)
	}
	next := send("text", "总结", doc.ID)
	if !strings.Contains(next, "附件未随本轮发送") {
		t.Fatal("missing attachment-only history turn")
	}
	if strings.Contains(next, "base64,") || !strings.Contains(next, "UNIQUE_FILE_TEXT") {
		t.Fatal("history leaked raw image or document missing")
	}
	photo2, err := chat.StageAttachment(conv.ID, "a.png", b64)
	if err != nil {
		t.Fatal(err)
	}
	mixed := send("vision", "看看这里", photo2.ID)
	if strings.Contains(mixed, "UNIQUE_FILE_TEXT") || !strings.Contains(mixed, "看看这里") || strings.Count(mixed, "data:image/png;base64,") != 1 {
		t.Fatal("wrong mixed payload")
	}
}
