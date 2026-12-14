package agent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"walle-agent/internal/events"
	"walle-agent/internal/provider"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

func TestConversationTitleUsesFirstReplyWithoutBlockingChat(t *testing.T) {
	bus, db := newTestEnv(t)
	ctx := t.Context()
	t.Setenv("WALLE_INSECURE_MEM_KEYRING", "1")
	started, release := make(chan struct{}, 2), make(chan struct{})
	var summaries atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Stream   bool
			Model    string
			Tools    []any
			Messages []struct{ Role, Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		if req.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: "+`{"choices":[{"index":0,"delta":{"role":"assistant","content":"截图展示了季度销售趋势。","reasoning_content":"PRIVATE_THOUGHT"},"finish_reason":"stop"}]}`+"\n\ndata: "+`{"choices":[],"usage":{"prompt_tokens":20,"completion_tokens":6}}`+"\n\ndata: [DONE]\n\n")
			return
		}
		summaries.Add(1)
		if req.Model != "model" || len(req.Tools) != 0 || len(req.Messages) != 2 {
			t.Errorf("unexpected summary request: %+v", req)
			return
		}
		for _, m := range req.Messages {
			if strings.Contains(m.Content, "PRIVATE_") {
				t.Error("private context sent to title model")
			}
		}
		if !strings.Contains(req.Messages[len(req.Messages)-1].Content, "季度销售趋势") {
			t.Error("missing visible reply")
		}
		if strings.Contains(req.Messages[1].Content, "保留本地标题") {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		started <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"季度销售趋势分析"},"finish_reason":"stop"}],"usage":{"prompt_tokens":42,"completion_tokens":5}}`)
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	repo := storage.NewProviderRepo(db)
	addUsageTestProvider(t, repo, server, "title-fixture", "model", 8192)
	reg, err := provider.NewRegistry(repo)
	if err != nil {
		t.Fatal(err)
	}
	settings, convs, usage := storage.NewSettingsRepo(db), storage.NewConversationRepo(db), storage.NewUsageRepo(db)
	engine := NewEngine(EngineDeps{Bus: bus, Registry: reg, ConvRepo: convs, MsgRepo: storage.NewMessageRepo(db), Settings: settings, RunRepo: storage.NewRunRepo(db, testTaskPolicy()), UsageRepo: usage, ToolReg: tools.NewRegistry()})
	send := func(c *storage.Conversation, text string) string {
		t.Helper()
		if c.ID == "" {
			if err := convs.Create(ctx, c); err != nil {
				t.Fatal(err)
			}
		}
		_, msg, done, err := engine.RunWithPresetAndOptions(ctx, c.ID, text, "title-fixture::model", &Preset{ID: "work", SystemPrompt: "PRIVATE_PROMPT", MaxIterations: 3}, RunOptions{AllowTitleSummary: true})
		if err != nil {
			t.Fatal(err)
		}
		select {
		case result := <-done:
			if result.Status != storage.StatusDone {
				t.Fatal(result.Err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("title blocked the main reply")
		}
		return msg.RunID
	}
	testChat := func() *storage.Conversation {
		return &storage.Conversation{Title: "新对话", ModelID: "title-fixture::model"}
	}
	disabled := testChat()
	send(disabled, "保留首行")
	if summaries.Load() != 0 {
		t.Fatal("default must be off")
	}
	if err := settings.Set(ctx, "chat.aiTitle", "true"); err != nil {
		t.Fatal(err)
	}
	send(disabled, "不补发旧会话")
	ch, stop := bus.Subscribe("chat:event")
	defer stop()
	chat := testChat()
	runID := send(chat, "请看图")
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("missing summary")
	}
	if c, err := convs.Get(ctx, chat.ID); err != nil || c.Title != "请看图" {
		t.Fatalf("fallback %v %v", c, err)
	}
	close(release)
	for {
		ev := waitStreamEvent(t, ch, 3*time.Second)
		if ev.Type == events.EventConversationTitleChanged {
			if ev.ConversationID != chat.ID || ev.RunID != runID {
				t.Fatal("wrong title owner")
			}
			break
		}
	}
	if c, err := convs.Get(ctx, chat.ID); err != nil || c.Title != "季度销售趋势分析" {
		t.Fatalf("saved %v %v", c, err)
	}
	rows, err := usage.ListConversationRequests(ctx, chat.ID, 10, 0)
	if err != nil || len(rows) != 2 || rows[0].Purpose != storage.UsagePurposeHistorySummary || rows[0].RunID != runID || rows[1].Purpose != storage.UsagePurposeWork {
		t.Fatalf("receipts: %+v %v", rows, err)
	}
	history, err := storage.NewMessageRepo(db).ListByConversation(ctx, chat.ID)
	if err != nil || len(history) != 2 {
		t.Fatal("summary must not add messages")
	}
	send(chat, "下一轮")
	if summaries.Load() != 1 {
		t.Fatal("unexpected extra title request")
	}
	// 模拟非文字输入已被主模型理解的情形，标题模型只拿到公开回答。
	noText := testChat()
	send(noText, "")
	for {
		ev := waitStreamEvent(t, ch, 3*time.Second)
		if ev.Type == events.EventConversationTitleChanged {
			if ev.ConversationID != noText.ID {
				t.Fatal("repeated summary on follow-up")
			}
			break
		}
	}
	if c, err := convs.Get(ctx, noText.ID); err != nil || c.Title != "季度销售趋势分析" {
		t.Fatalf("no user text: %v %v", c, err)
	}
	failed := testChat()
	send(failed, "保留本地标题")
	deadline := time.Now().Add(3 * time.Second)
	for {
		attempts, err := usage.ListConversationRequests(ctx, failed.ID, 10, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(attempts) == 2 && attempts[0].Purpose == storage.UsagePurposeHistorySummary && attempts[0].State == storage.UsageAttemptFailed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("missing failed summary receipt: %+v", attempts)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if c, err := convs.Get(ctx, failed.ID); err != nil || c.Title != "保留本地标题" {
		t.Fatalf("failed summary changed local title: %v %v", c, err)
	}
}
