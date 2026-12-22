package services

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/provider"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/tools/builtin"
)

// mockOpenAIServer 模拟 OpenAI 兼容流式端点。
type mockOpenAIServer struct {
	server       *httptest.Server
	mu           sync.Mutex
	lastRequest  map[string]any
	requests     []map[string]any
	chunks       []string
	chunkDelay   time.Duration
	assertSecond func(t *testing.T, req map[string]any)
}

func newMockOpenAIServer(chunks []string) *mockOpenAIServer {
	m := &mockOpenAIServer{chunks: chunks, chunkDelay: 10 * time.Millisecond}
	m.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		body := map[string]any{}
		json.NewDecoder(r.Body).Decode(&body)
		m.lastRequest = body
		m.requests = append(m.requests, body)
		isStream, _ := body["stream"].(bool)
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		if !isStream {
			// 非流式（TestConnection 的 Generate 调用）
			resp := map[string]any{
				"choices": []any{map[string]any{"message": map[string]any{"content": "pong"}}},
			}
			b, _ := json.Marshal(resp)
			w.Write(b)
			return
		}

		// 流式
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		for _, c := range m.chunks {
			chunk := map[string]any{
				"choices": []any{map[string]any{"delta": map[string]any{"content": c}}},
			}
			b, _ := json.Marshal(chunk)
			fmt.Fprintf(w, "data: %s\n\n", b)
			if flusher != nil {
				flusher.Flush()
			}
			time.Sleep(m.chunkDelay)
		}
		fmt.Fprintf(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}))
	return m
}

func (m *mockOpenAIServer) url() string { return m.server.URL }

// setupE2E 搭建完整链路：DB + bus + registry + tools + engine + services。
func setupE2E(t *testing.T, baseURL string) (*ChatService, *ConfigService, *eventbus.Bus, *storage.DB) {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	t.Setenv("WALLE_INSECURE_MEM_KEYRING", "1")

	db, err := storage.Open()
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	bus := eventbus.New(512)
	registry, err := provider.NewRegistry(storage.NewProviderRepo(db))
	if err != nil {
		t.Fatalf("registry: %v", err)
	}

	// 工具注册表：只读工具用 mock server 的临时目录做 workspace
	toolReg := tools.NewRegistry()
	ws := t.TempDir()
	fileRead, err := builtin.NewFileRead(ws)
	if err != nil {
		t.Fatal(err)
	}
	if err := toolReg.Register(tools.Entry{Name: "file_read", Risk: tools.RiskLow, Tool: fileRead}); err != nil {
		t.Fatal(err)
	}

	convRepo := storage.NewConversationRepo(db)
	msgRepo := storage.NewMessageRepo(db)
	engine := agent.NewEngine(agent.EngineDeps{
		Bus: bus, Registry: registry, ConvRepo: convRepo, MsgRepo: msgRepo,
		ToolReg: toolReg, Approval: tools.NewApprovalManager(bus),
	})
	chat := NewChatService(engine, convRepo, msgRepo)
	config := NewConfigService(storage.NewProviderRepo(db), storage.NewSettingsRepo(db), storage.NewPresetRepo(db), registry)
	return chat, config, bus, db
}

// TestE2EChatFlow 覆盖 M1 验收主链路。
func TestE2EChatFlow(t *testing.T) {
	mock := newMockOpenAIServer([]string{"你好", "，", "世界", "！"})
	defer mock.server.Close()

	chat, config, bus, db := setupE2E(t, mock.url())

	// 1. 配置 Provider（选 DeepSeek 模板，改 base_url 指向 mock，存 Key）
	saved, err := config.SaveProvider(ProviderInput{
		Type: "openai-compatible", Name: "Mock", BaseURL: mock.url(), APIKey: "sk-mock",
		Models:  []provider.ModelMeta{{ID: "mock-model", Name: "Mock Model", ContextWindow: 32768}},
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("save provider: %v", err)
	}
	if !saved.HasKey {
		t.Fatal("expected hasKey=true after saving api key")
	}
	// Key 必须只进 Keychain
	prov, err := storage.NewProviderRepo(db).Get(context.Background(), saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(prov.ModelsJSON, "sk-mock") {
		t.Fatal("api key leaked into database")
	}

	// 2. 测试连通（mock 返回流式即可视为成功）
	res, err := config.TestProvider(saved.ID)
	if err != nil || !res.OK {
		t.Fatalf("test provider: %v %+v", err, res)
	}

	// 3. 订阅事件
	eventCh, unsub := bus.Subscribe("chat:event")
	defer unsub()

	// 4. 创建会话并发送
	conv, err := chat.CreateConversation(agent.MakeModelRef(saved.ID, "mock-model"), "")
	if err != nil {
		t.Fatalf("create conversation: %v", err)
	}

	modelRef := agent.MakeModelRef(saved.ID, "mock-model")
	// 重复发送应被拒绝（会话未在生成中时正常）
	result, err := chat.SendMessage(conv.ID, "打个招呼", modelRef, "", "")
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if title, err := chat.GetConversationTitle(conv.ID); err != nil || title != "打个招呼" {
		t.Fatalf("title after send = %q, err = %v", title, err)
	}
	if result.AssistantMessageID == "" || result.RunID == "" {
		t.Fatal("expected assistant message and run id")
	}

	// 5. 收集流式事件直到 done
	var deltas strings.Builder
	usageSeen := false
	deadline := time.After(10 * time.Second)
	for {
		select {
		case v := <-eventCh:
			ev := v.(events.StreamEvent)
			if ev.MessageID != result.AssistantMessageID {
				continue
			}
			switch ev.Type {
			case events.EventDelta:
				deltas.WriteString(ev.Payload.(events.DeltaPayload).Text)
			case events.EventUsage:
				usageSeen = true
			case events.EventDone:
				goto finished
			case events.EventError:
				t.Fatalf("unexpected error event: %+v", ev.Payload)
			}
		case <-deadline:
			t.Fatal("timed out waiting for done event")
		}
	}
finished:
	if deltas.String() != "你好，世界！" {
		t.Fatalf("unexpected delta stream: %q", deltas.String())
	}
	_ = usageSeen

	// 6. 落库验证
	msgs, err := chat.ListMessages(conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(msgs))
	}
	if msgs[0].Role != "user" || msgs[1].Role != "assistant" {
		t.Fatalf("unexpected roles: %s / %s", msgs[0].Role, msgs[1].Role)
	}
	if msgs[1].Status != "done" {
		t.Fatalf("assistant status = %s, want done", msgs[1].Status)
	}
	var text strings.Builder
	for _, p := range msgs[1].Parts {
		if p.Type == "text" {
			text.WriteString(p.Content)
		}
	}
	if text.String() != "你好，世界！" {
		t.Fatalf("persisted text = %q", text.String())
	}

	// 7. 多轮上下文：第二轮请求应包含第一轮历史
	result2, err := chat.SendMessage(conv.ID, "继续", modelRef, "", "")
	if err != nil {
		t.Fatalf("send 2: %v", err)
	}
	deadline2 := time.After(10 * time.Second)
	for {
		select {
		case v := <-eventCh:
			ev := v.(events.StreamEvent)
			if ev.MessageID == result2.AssistantMessageID && ev.Type == events.EventDone {
				goto second
			}
		case <-deadline2:
			t.Fatal("timed out waiting for second done")
		}
	}
second:
	mock.mu.Lock()
	defer mock.mu.Unlock()
	reqBody, _ := json.Marshal(mock.lastRequest)
	if !strings.Contains(string(reqBody), "打个招呼") {
		t.Fatalf("second request missing history: %s", reqBody)
	}

	// 8. 取消路径
	result3, err := chat.SendMessage(conv.ID, "取消我", modelRef, "", "")
	if err != nil {
		t.Fatalf("send 3: %v", err)
	}
	// mock 有 10ms/ chunk 延迟，发完即取消大概率来得及；至少不报错
	chat.CancelRun(result3.RunID)
}

// TestE2EConcurrentReject 覆盖"同一会话生成中再次发送被拒绝"。
func TestE2EConcurrentReject(t *testing.T) {
	mock := newMockOpenAIServer([]string{"a", "b", "c", "d", "e", "f", "g", "h"})
	mock.chunkDelay = 200 * time.Millisecond
	defer mock.server.Close()

	chat, config, _, _ := setupE2E(t, mock.url())
	saved, err := config.SaveProvider(ProviderInput{
		Type: "openai-compatible", Name: "Mock", BaseURL: mock.url(), APIKey: "sk",
		Models:  []provider.ModelMeta{{ID: "mock-model", Name: "M", ContextWindow: 1024}},
		Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	conv, err := chat.CreateConversation(agent.MakeModelRef(saved.ID, "mock-model"), "")
	if err != nil {
		t.Fatal(err)
	}
	modelRef := agent.MakeModelRef(saved.ID, "mock-model")

	if _, err := chat.SendMessage(conv.ID, "1", modelRef, "", ""); err != nil {
		t.Fatal(err)
	}
	// 立即再次发送（生成尚未完成）
	_, err = chat.SendMessage(conv.ID, "2", modelRef, "", "")
	if err == nil || !strings.Contains(err.Error(), "already generating") {
		t.Fatalf("expected busy rejection, got %v", err)
	}
	// 等待完成，避免泄漏 goroutine
	time.Sleep(500 * time.Millisecond)
}

// TestE2EReasoningEffortOverride 覆盖本次发送的推理强度穿透 Service、Engine 与 Provider 请求体。
func TestE2EReasoningEffortOverride(t *testing.T) {
	mock := newMockOpenAIServer([]string{"ok"})
	defer mock.server.Close()

	chat, config, bus, _ := setupE2E(t, mock.url())
	saved, err := config.SaveProvider(ProviderInput{
		Type: "openai-compatible", Name: "Mock", BaseURL: mock.url(), APIKey: "sk",
		Models: []provider.ModelMeta{{
			ID: "reasoner", Name: "Reasoner", ContextWindow: 32768,
			ReasoningEfforts: []string{"low", "medium", "high"}, ReasoningEffort: "medium",
		}},
		Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	conv, err := chat.CreateConversation(agent.MakeModelRef(saved.ID, "reasoner"), "")
	if err != nil {
		t.Fatal(err)
	}
	eventCh, unsub := bus.Subscribe("chat:event")
	defer unsub()

	result, err := chat.SendMessage(conv.ID, "hi", agent.MakeModelRef(saved.ID, "reasoner"), "", "high")
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	deadline := time.After(10 * time.Second)
	for {
		select {
		case value := <-eventCh:
			event := value.(events.StreamEvent)
			if event.MessageID == result.AssistantMessageID && event.Type == events.EventDone {
				mock.mu.Lock()
				got := mock.lastRequest["reasoning_effort"]
				mock.mu.Unlock()
				if got != "high" {
					t.Fatalf("reasoning_effort = %#v, want high", got)
				}
				return
			}
		case <-deadline:
			t.Fatal("timed out waiting for done event")
		}
	}
}

func TestContextErrorSurvivesMessageReload(t *testing.T) {
	chat, _, _, db := setupE2E(t, "")
	conv := &storage.Conversation{Title: "长输入"}
	if err := storage.NewConversationRepo(db).Create(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	runs := storage.NewRunRepo(db, testTaskPolicy())
	run, err := runs.Prepare(t.Context(), storage.PrepareRunInput{ConversationID: conv.ID, Content: "继续"})
	if err != nil {
		t.Fatal(err)
	}
	messages := storage.NewMessageRepo(db)
	const legacy = "private upstream body"
	if err := messages.AppendPart(t.Context(), &storage.MessagePart{MessageID: run.AssistantMessage.ID, Type: storage.PartError, Content: legacy}); err != nil {
		t.Fatal(err)
	}
	if err := runs.Finish(t.Context(), storage.FinishRunInput{RunID: run.Run.ID, ConversationID: conv.ID, AssistantMessageID: run.AssistantMessage.ID, MessageStatus: storage.StatusError, FailureCode: "context_window_exceeded"}); err != nil {
		t.Fatal(err)
	}
	got, err := chat.ListMessages(conv.ID)
	if err != nil || len(got) != 2 || got[1].FailureCode != "context_window_exceeded" || got[0].FailureCode != "" {
		t.Fatal(got, err)
	}
	if got[1].RunID != run.Run.ID || len(got[1].Parts) != 1 || got[1].Parts[0].Content == legacy {
		t.Fatal("诊断编号丢失或历史异常原文外泄")
	}
	saved, err := messages.ListParts(t.Context(), run.AssistantMessage.ID)
	if err != nil || len(saved) != 1 || saved[0].Content != legacy {
		t.Fatal("查询不应改写历史消息", err)
	}
}
