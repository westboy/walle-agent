package agent

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type retryTestModel struct {
	mu       sync.Mutex
	calls    int
	failures int
	err      error
	partial  bool
}

func (m *retryTestModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	return nil, errors.New("expected streaming model")
}

func (m *retryTestModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func (m *retryTestModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	m.mu.Lock()
	m.calls++
	call := m.calls
	m.mu.Unlock()
	if call <= m.failures {
		if !m.partial {
			return nil, m.err
		}
		reader, writer := schema.Pipe[*schema.Message](2)
		go func() {
			_ = writer.Send(&schema.Message{Role: schema.Assistant, Content: "部分内容"}, nil)
			_ = writer.Send(nil, m.err)
			writer.Close()
		}()
		return reader, nil
	}
	return schema.StreamReaderFromArray([]*schema.Message{{Role: schema.Assistant, Content: "恢复成功"}}), nil
}

func (m *retryTestModel) callCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

type retryEventPayload struct {
	ID      string `json:"id"`
	Attempt int    `json:"attempt"`
	Error   string `json:"error"`
	Code    string `json:"code"`
}

func TestModelRetryRecordsTransientFailuresAndRecovers(t *testing.T) {
	bus, db := newTestEnv(t)
	conversations := storage.NewConversationRepo(db)
	messages := storage.NewMessageRepo(db)
	conversation := &storage.Conversation{Title: "模型重试"}
	if err := conversations.Create(t.Context(), conversation); err != nil {
		t.Fatal(err)
	}
	chatModel := &retryTestModel{failures: 2, err: errors.New("dial tcp connection reset by peer")}
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: messages, ToolReg: tools.NewRegistry(),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) { return chatModel, nil },
	})
	changes, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()
	_, assistant, done, err := engine.Run(t.Context(), conversation.ID, "测试重试", MakeModelRef("p", "m"), "")
	if err != nil {
		t.Fatal(err)
	}

	var retries []events.StreamEvent
	deadline := time.After(5 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("run did not finish")
		case raw := <-changes:
			event := raw.(events.StreamEvent)
			switch event.Type {
			case events.EventType("model_retry"):
				retries = append(retries, event)
			case events.EventError:
				t.Fatalf("unexpected run error: %+v", event.Payload)
			case events.EventDone:
				if result := <-done; result.Status != storage.StatusDone {
					t.Fatalf("run result = %+v", result)
				}
				goto verify
			}
		}
	}

verify:
	if chatModel.callCount() != 3 {
		t.Fatalf("model calls = %d, want 3", chatModel.callCount())
	}
	if len(retries) != 2 {
		t.Fatalf("retry events = %d, want 2", len(retries))
	}
	ids := make([]string, 0, len(retries))
	for index, event := range retries {
		payload, ok := event.Payload.(retryEventPayload)
		if !ok {
			payload = retryEventPayload{}
			encoded, err := json.Marshal(event.Payload)
			if err != nil || json.Unmarshal(encoded, &payload) != nil {
				t.Fatalf("retry payload = %#v", event.Payload)
			}
		}
		if payload.ID == "" || payload.Attempt != index+1 || payload.Error == "" || payload.Code != "provider_network" {
			t.Fatalf("retry payload %d = %+v", index, payload)
		}
		for _, id := range ids {
			if id == payload.ID {
				t.Fatalf("duplicate retry id %q", payload.ID)
			}
		}
		ids = append(ids, payload.ID)
	}
	parts, err := messages.ListParts(t.Context(), assistant.ID)
	if err != nil {
		t.Fatal(err)
	}
	var persisted []retryEventPayload
	for _, part := range parts {
		if part.Type != "retry" {
			continue
		}
		var payload retryEventPayload
		if err := json.Unmarshal([]byte(part.Content), &payload); err != nil {
			t.Fatalf("persisted retry part = %q: %v", part.Content, err)
		}
		persisted = append(persisted, payload)
	}
	if len(persisted) != 2 || persisted[0].ID != ids[0] || persisted[1].ID != ids[1] {
		t.Fatalf("persisted retries = %+v", persisted)
	}
}

func TestModelRetrySkipsNonRetryableFailure(t *testing.T) {
	bus, db := newTestEnv(t)
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{Title: "不重试"}
	if err := conversations.Create(t.Context(), conversation); err != nil {
		t.Fatal(err)
	}
	chatModel := &retryTestModel{failures: 1, err: errors.New("HTTP 401 Unauthorized")}
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db), ToolReg: tools.NewRegistry(),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) { return chatModel, nil },
	})
	changes, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()
	_, _, done, err := engine.Run(t.Context(), conversation.ID, "测试不重试", MakeModelRef("p", "m"), "")
	if err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case raw := <-changes:
			event := raw.(events.StreamEvent)
			if event.Type == events.EventType("model_retry") {
				t.Fatal("non-retryable failure emitted a retry event")
			}
			if event.Type == events.EventError {
				<-done
				if chatModel.callCount() != 1 {
					t.Fatalf("model calls = %d, want 1", chatModel.callCount())
				}
				return
			}
		case <-time.After(5 * time.Second):
			t.Fatal("run did not fail")
		}
	}
}

func TestModelRetrySkipsPartialOutput(t *testing.T) {
	bus, db := newTestEnv(t)
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{Title: "部分输出不重试"}
	if err := conversations.Create(t.Context(), conversation); err != nil {
		t.Fatal(err)
	}
	chatModel := &retryTestModel{failures: 1, err: errors.New("connection reset by peer"), partial: true}
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db), ToolReg: tools.NewRegistry(),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) { return chatModel, nil },
	})
	changes, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()
	_, _, done, err := engine.Run(t.Context(), conversation.ID, "测试部分输出", MakeModelRef("p", "m"), "")
	if err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case raw := <-changes:
			event := raw.(events.StreamEvent)
			if event.Type == events.EventType("model_retry") {
				t.Fatal("partial output emitted a retry event")
			}
			if event.Type == events.EventError {
				<-done
				if chatModel.callCount() != 1 {
					t.Fatalf("model calls = %d, want 1", chatModel.callCount())
				}
				return
			}
		case <-time.After(5 * time.Second):
			t.Fatal("run did not fail")
		}
	}
}
