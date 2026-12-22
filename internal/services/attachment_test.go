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

type attachmentTurnResult struct {
	runID string
	raw   string
}

func attachmentRequestAt(t *testing.T, mock *mockOpenAIServer, index int) string {
	t.Helper()
	mock.mu.Lock()
	defer mock.mu.Unlock()
	if len(mock.requests) <= index {
		t.Fatalf("missing model request %d", index)
	}
	raw, err := json.Marshal(mock.requests[index]["messages"])
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func waitAttachmentRequest(t *testing.T, ch <-chan any, mock *mockOpenAIServer, runID string, requestIndex int) string {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case <-timeout:
			t.Fatal("no terminal event")
		case value := <-ch:
			event := value.(events.StreamEvent)
			if event.RunID != runID {
				continue
			}
			if event.Type == events.EventError {
				t.Fatalf("run: %+v", event.Payload)
			}
			if event.Type == events.EventDone {
				return attachmentRequestAt(t, mock, requestIndex)
			}
		}
	}
}

func TestChatAttachmentsEndToEnd(t *testing.T) {
	mock := newMockOpenAIServer([]string{"图表中的销售趋势"})
	defer mock.server.Close()
	chat, cfg, bus, db := setupE2E(t, mock.url())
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
	chat = NewChatService(engine, convs, msgs)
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
	send := func(model, content string, ids ...string) attachmentTurnResult {
		t.Helper()
		mock.mu.Lock()
		requestIndex := len(mock.requests)
		mock.mu.Unlock()
		run, err := chat.SendWithAttachments(AttachmentMessageInput{ConversationID: conv.ID, Content: content, ModelRef: ref(model), AttachmentIDs: ids})
		if err != nil {
			t.Fatal(err)
		}
		return attachmentTurnResult{runID: run.RunID, raw: waitAttachmentRequest(t, ch, mock, run.RunID, requestIndex)}
	}

	first := send("vision", "", photo.ID)
	if !strings.Contains(first.raw, "data:image/png;base64,"+b64) {
		t.Fatal("image-only payload missing")
	}
	if strings.Contains(first.raw, db.DataDir()) || strings.Contains(first.raw, "storage_key") {
		t.Fatal("model request exposed attachment storage metadata")
	}
	second := send("vision", "总结")
	if !strings.Contains(second.raw, "data:image/png;base64,"+b64) {
		t.Fatal("second turn did not inherit the image")
	}
	third := send("vision", "继续")
	if !strings.Contains(third.raw, "data:image/png;base64,"+b64) {
		t.Fatal("third turn did not inherit the image")
	}
	fourth := send("vision", "再继续")
	if strings.Contains(fourth.raw, "data:image/png;base64,") || !strings.Contains(fourth.raw, "历史附件保留在会话中") {
		t.Fatal("attachment remained in context beyond the inheritance window")
	}
	explicit := send("vision", "重新看", photo.ID)
	if !strings.Contains(explicit.raw, "data:image/png;base64,"+b64) {
		t.Fatal("explicit historical reference missing")
	}

	rows, err := chat.ListMessages(conv.ID)
	if err != nil || len(rows) != 10 || len(rows[0].Attachments) != 1 {
		t.Fatal(rows, err)
	}
	encoded, _ := json.Marshal(rows)
	if bytes.Contains(encoded, []byte(b64)) {
		t.Fatal("list includes file bytes")
	}
	receipts, err := usage.ListConversationRequests(t.Context(), conv.ID, 20, 0)
	if err != nil {
		t.Fatal(err)
	}
	foundImageReceipt := false
	for _, receipt := range receipts {
		if receipt.Context.EstimateSource == "image_tiles" {
			foundImageReceipt = true
			break
		}
	}
	if !foundImageReceipt {
		t.Fatal("missing image-tile context receipt")
	}

	runs := storage.NewRunRepo(db, testTaskPolicy())
	for _, test := range []struct {
		runID string
		want  string
	}{
		{second.runID, storage.AttachmentRefInherited},
		{third.runID, storage.AttachmentRefInherited},
		{explicit.runID, storage.AttachmentRefExplicit},
	} {
		refs, err := runs.ListAttachmentRefs(t.Context(), conv.ID, test.runID)
		if err != nil || len(refs) != 1 || refs[0].Source != test.want || refs[0].AttachmentID != photo.ID {
			t.Fatalf("run %s refs = %+v, %v", test.runID, refs, err)
		}
	}
	if refs, err := runs.ListAttachmentRefs(t.Context(), conv.ID, fourth.runID); err != nil || len(refs) != 0 {
		t.Fatalf("attachment outside inheritance window recorded refs: %+v, %v", refs, err)
	}

	doc, err := chat.StageAttachment(conv.ID, "notes.md", base64.StdEncoding.EncodeToString([]byte("UNIQUE_FILE_TEXT")))
	if err != nil {
		t.Fatal(err)
	}
	docFirst := send("text", "读文档", doc.ID)
	if !strings.Contains(docFirst.raw, "UNIQUE_FILE_TEXT") {
		t.Fatal("text attachment missing")
	}
	docNext := send("text", "继续总结")
	if !strings.Contains(docNext.raw, "UNIQUE_FILE_TEXT") {
		t.Fatal("second turn did not inherit the text attachment")
	}
}

func TestChatAttachmentInheritanceRespectsEndpointCapabilityAndLegacyMetadata(t *testing.T) {
	mock := newMockOpenAIServer([]string{"ok"})
	defer mock.server.Close()
	chat, cfg, bus, db := setupE2E(t, mock.url())
	models := []provider.ModelMeta{
		{ID: "vision", ContextWindow: 32000, InputModalities: []string{"text", "image"}},
		{ID: "old", ContextWindow: 32000},
	}
	firstProvider, err := cfg.SaveProvider(ProviderInput{Name: "first", Type: "openai-compatible", BaseURL: mock.url(), APIKey: "fixture", Enabled: true, Models: models})
	if err != nil {
		t.Fatal(err)
	}
	secondProvider, err := cfg.SaveProvider(ProviderInput{Name: "second", Type: "openai-compatible", BaseURL: mock.url(), APIKey: "fixture", Enabled: true, Models: models})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := provider.NewRegistry(storage.NewProviderRepo(db))
	if err != nil {
		t.Fatal(err)
	}
	convs, msgs := storage.NewConversationRepo(db), storage.NewMessageRepo(db)
	engine := agent.NewEngine(agent.EngineDeps{
		Bus: bus, Registry: reg, ConvRepo: convs, MsgRepo: msgs, RunRepo: storage.NewRunRepo(db, testTaskPolicy()),
		UsageRepo: storage.NewUsageRepo(db), Settings: storage.NewSettingsRepo(db), ToolReg: tools.NewRegistry(), EnableConversationProgress: true,
	})
	chat = NewChatService(engine, convs, msgs)
	ref := func(providerID, modelID string) string { return agent.MakeModelRef(providerID, modelID) }
	conv, err := chat.CreateConversation(ref(firstProvider.ID, "vision"), "")
	if err != nil {
		t.Fatal(err)
	}
	var pngBytes bytes.Buffer
	if err := png.Encode(&pngBytes, image.NewRGBA(image.Rect(0, 0, 32, 32))); err != nil {
		t.Fatal(err)
	}
	photo, err := chat.StageAttachment(conv.ID, "sample.png", base64.StdEncoding.EncodeToString(pngBytes.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	ch, stop := bus.Subscribe("chat:event")
	defer stop()
	send := func(modelRef, content string, ids ...string) string {
		t.Helper()
		mock.mu.Lock()
		requestIndex := len(mock.requests)
		mock.mu.Unlock()
		run, err := chat.SendWithAttachments(AttachmentMessageInput{ConversationID: conv.ID, Content: content, ModelRef: modelRef, AttachmentIDs: ids})
		if err != nil {
			t.Fatal(err)
		}
		return waitAttachmentRequest(t, ch, mock, run.RunID, requestIndex)
	}
	first := send(ref(firstProvider.ID, "vision"), "首轮", photo.ID)
	if !strings.Contains(first, "data:image/png;base64,") {
		t.Fatal("initial image missing")
	}
	unknown := send(ref(firstProvider.ID, "old"), "继续")
	if strings.Contains(unknown, "data:image/png;base64,") || !strings.Contains(unknown, "模型图片能力不足") {
		t.Fatal("unknown image capability was not skipped")
	}
	crossEndpoint := send(ref(secondProvider.ID, "vision"), "换端点")
	if strings.Contains(crossEndpoint, "data:image/png;base64,") || !strings.Contains(crossEndpoint, "端点不同") {
		t.Fatal("cross-endpoint inheritance was not blocked")
	}
	explicit := send(ref(secondProvider.ID, "vision"), "显式引用", photo.ID)
	if !strings.Contains(explicit, "data:image/png;base64,") {
		t.Fatal("explicit cross-endpoint reference was blocked")
	}

	legacyConv, err := chat.CreateConversation(ref(firstProvider.ID, "vision"), "")
	if err != nil {
		t.Fatal(err)
	}
	legacyPhoto, err := chat.StageAttachment(legacyConv.ID, "legacy.png", base64.StdEncoding.EncodeToString(pngBytes.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	sendLegacy := func(content string, ids ...string) string {
		t.Helper()
		mock.mu.Lock()
		requestIndex := len(mock.requests)
		mock.mu.Unlock()
		run, err := chat.SendWithAttachments(AttachmentMessageInput{ConversationID: legacyConv.ID, Content: content, ModelRef: ref(firstProvider.ID, "vision"), AttachmentIDs: ids})
		if err != nil {
			t.Fatal(err)
		}
		return waitAttachmentRequest(t, ch, mock, run.RunID, requestIndex)
	}
	sendLegacy("首轮", legacyPhoto.ID)
	if _, err := db.SQL.ExecContext(t.Context(), `UPDATE chat_attachments SET endpoint_hash='' WHERE id=?`, legacyPhoto.ID); err != nil {
		t.Fatal(err)
	}
	legacyNext := sendLegacy("继续")
	if strings.Contains(legacyNext, "data:image/png;base64,") || !strings.Contains(legacyNext, "端点不同或端点未知") {
		t.Fatal("legacy attachment with unknown endpoint was auto-inherited")
	}
}
