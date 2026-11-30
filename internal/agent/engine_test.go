package agent

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/storage"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// fakeChatModel 模拟流式返回的模型（为完整链路测试预留）。
type fakeChatModel struct {
	chunks []*schema.Message
}

func (f *fakeChatModel) Generate(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	return &schema.Message{Role: schema.Assistant, Content: "full"}, nil
}

func (f *fakeChatModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return schema.StreamReaderFromArray(f.chunks), nil
}

func (f *fakeChatModel) BindTools(tools []*schema.ToolInfo) error { return nil }

func (f *fakeChatModel) WithTools(tools []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return f, nil
}

func newTestEnv(t *testing.T) (*eventbus.Bus, *storage.DB) {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return eventbus.New(256), db
}

func waitStreamEvent(t *testing.T, ch <-chan any, timeout time.Duration) events.StreamEvent {
	t.Helper()
	select {
	case v := <-ch:
		return v.(events.StreamEvent)
	case <-time.After(timeout):
		t.Fatal("timed out waiting for stream event")
		return events.StreamEvent{}
	}
}

func TestEngineBuildMessages(t *testing.T) {
	_, db := newTestEnv(t)
	convRepo := storage.NewConversationRepo(db)
	msgRepo := storage.NewMessageRepo(db)

	conv := &storage.Conversation{Title: "t", ModelID: MakeModelRef("p1", "m1"), SystemPrompt: "你是 walle"}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	e := NewEngine(EngineDeps{ConvRepo: convRepo, MsgRepo: msgRepo})

	// system 提示应作为首条
	msgs, err := e.buildMessages(context.Background(), conv, "exclude", "p1", "m1")
	if err != nil {
		t.Fatalf("buildMessages: %v", err)
	}
	if len(msgs) != 1 || msgs[0].Role != schema.System {
		t.Fatalf("expected 1 system message, got %+v", msgs)
	}

	// user 消息出现
	um := &storage.Message{ConversationID: conv.ID, Role: storage.RoleUser, Status: storage.StatusDone}
	if err := msgRepo.Create(context.Background(), um); err != nil {
		t.Fatal(err)
	}
	if err := msgRepo.AppendPart(context.Background(), &storage.MessagePart{MessageID: um.ID, Type: storage.PartText, Content: "你好"}); err != nil {
		t.Fatal(err)
	}
	// error 消息应被排除
	em := &storage.Message{ConversationID: conv.ID, Role: storage.RoleAssistant, Status: storage.StatusError}
	if err := msgRepo.Create(context.Background(), em); err != nil {
		t.Fatal(err)
	}
	msgs, err = e.buildMessages(context.Background(), conv, "exclude", "p1", "m1")
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || msgs[1].Role != schema.User {
		t.Fatalf("expected system+user, got %+v", msgs)
	}
}

func TestModelRefRoundTrip(t *testing.T) {
	ref := MakeModelRef("prov-1", "deepseek-chat")
	p, m, err := ParseModelRef(ref)
	if err != nil {
		t.Fatal(err)
	}
	if p != "prov-1" || m != "deepseek-chat" {
		t.Fatalf("unexpected parse: %s / %s", p, m)
	}
	if _, _, err := ParseModelRef("no-separator"); err == nil {
		t.Fatal("expected error for invalid ref")
	}
}

func TestEngineConcurrentReject(t *testing.T) {
	bus, db := newTestEnv(t)
	convRepo := storage.NewConversationRepo(db)
	msgRepo := storage.NewMessageRepo(db)

	conv := &storage.Conversation{Title: "t"}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}

	e := NewEngine(EngineDeps{Bus: bus, ConvRepo: convRepo, MsgRepo: msgRepo})
	// 手动占用会话
	e.mu.Lock()
	e.active[conv.ID] = "run-x"
	e.mu.Unlock()

	_, _, _, err := e.Run(context.Background(), conv.ID, "hi", MakeModelRef("p1", "m1"), "")
	if err == nil || !strings.Contains(err.Error(), "already generating") {
		t.Fatalf("expected busy error, got %v", err)
	}
}

func TestFakeChunkStream(t *testing.T) {
	f := &fakeChatModel{chunks: []*schema.Message{
		{Content: "你"},
		{Content: "好"},
	}}
	sr, err := f.Stream(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sr.Close()
	var sb strings.Builder
	for {
		c, err := sr.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		sb.WriteString(c.Content)
	}
	if sb.String() != "你好" {
		t.Fatalf("unexpected stream content: %q", sb.String())
	}
}

func TestStreamEventShape(t *testing.T) {
	ev := events.StreamEvent{
		ConversationID: "c1",
		MessageID:      "m1",
		RunID:          "r1",
		Type:           events.EventDelta,
		Seq:            1,
		Payload:        events.DeltaPayload{Text: "hi"},
		Timestamp:      1,
	}
	if ev.Type != "delta" {
		t.Fatalf("unexpected type: %s", ev.Type)
	}
}
