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

func disableModelRetryBackoff(engine *Engine) {
	engine.modelRetryDelay = func(int, time.Duration) (time.Duration, bool) { return 0, true }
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
	disableModelRetryBackoff(engine)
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

func TestModelRetryStopsAtConfiguredLimit(t *testing.T) {
	bus, db := newTestEnv(t)
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{Title: "模型重试上限"}
	if err := conversations.Create(t.Context(), conversation); err != nil {
		t.Fatal(err)
	}
	chatModel := &retryTestModel{failures: 99, err: errors.New("HTTP 503 Service Unavailable")}
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db), ToolReg: tools.NewRegistry(),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) { return chatModel, nil },
	})
	engine.retrySleep = func(context.Context, time.Duration) error { return nil }
	engine.retryJitter = func(delay time.Duration) time.Duration { return delay }
	disableModelRetryBackoff(engine)
	changes, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()
	_, _, done, err := engine.Run(t.Context(), conversation.ID, "测试重试上限", MakeModelRef("p", "m"), "")
	if err != nil {
		t.Fatal(err)
	}
	retries := 0
	for {
		select {
		case raw := <-changes:
			event := raw.(events.StreamEvent)
			switch event.Type {
			case events.EventType("model_retry"):
				retries++
			case events.EventError:
				result := <-done
				if result.Status != storage.StatusError {
					t.Fatalf("run result = %+v", result)
				}
				if chatModel.callCount() != 10 || retries != 9 {
					t.Fatalf("model calls = %d, retries = %d; want 10 calls and 9 retries", chatModel.callCount(), retries)
				}
				return
			}
		case <-time.After(5 * time.Second):
			t.Fatal("run did not fail")
		}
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

func TestModelRetryDelayUsesServerHintAsLowerBound(t *testing.T) {
	delay, ok := modelRetryDelay(1, 10*time.Second)
	if !ok || delay < 10*time.Second || delay >= 15*time.Second {
		t.Fatalf("delay = %v, ok = %v", delay, ok)
	}
	if _, ok := modelRetryDelay(1, maxModelRetryDelay+time.Second); ok {
		t.Fatal("overlong server wait must not be shortened into an early retry")
	}
}

func TestDesktopSegmentRetryReentersAfterRequestRetries(t *testing.T) {
	bus, db := newTestEnv(t)
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{Title: "段级重试"}
	if err := conversations.Create(t.Context(), conversation); err != nil {
		t.Fatal(err)
	}
	chatModel := &retryTestModel{failures: modelMaxRetries + 1, err: errors.New("HTTP 503 Service Unavailable")}
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db), RunRepo: storage.NewRunRepo(db, testTaskPolicy()),
		ToolReg: tools.NewRegistry(), ModelFactory: func(string, string) (model.ToolCallingChatModel, error) { return chatModel, nil },
	})
	var delays []time.Duration
	engine.retrySleep = func(_ context.Context, delay time.Duration) error {
		delays = append(delays, delay)
		return nil
	}
	engine.retryJitter = func(delay time.Duration) time.Duration { return delay }
	disableModelRetryBackoff(engine)
	preset := &Preset{ID: "segment-retry", SystemPrompt: "RETRY", Tools: []string{}, PermissionMode: tools.PermAuto}
	_, assistant, done, err := engine.RunWithPresetAndOptions(t.Context(), conversation.ID, "重试", "p::m", preset, RunOptions{
		origin: originDesktop, maxIterations: 5,
		segmentController: &runSegmentController{MaxSegments: 1, RetryFirstGeneration: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.Status != storage.StatusDone || result.Err != nil {
		t.Fatalf("result = %+v", result)
	}
	wantCalls := modelMaxRetries + 2
	if chatModel.callCount() != wantCalls || len(delays) != 1 || delays[0] != 2*time.Second {
		t.Fatalf("calls = %d, delays = %v; want %d calls and one segment delay", chatModel.callCount(), delays, wantCalls)
	}
	runs, err := engine.runRepo.ListByConversation(t.Context(), conversation.ID)
	if err != nil || len(runs) != 1 || runs[0].ID != assistant.RunID {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}
}

func TestDesktopSegmentRetryBudgetResetsForEachSegment(t *testing.T) {
	bus, db := newTestEnv(t)
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{Title: "分段独立重试"}
	if err := conversations.Create(t.Context(), conversation); err != nil {
		t.Fatal(err)
	}
	attemptsPerGeneration := modelMaxRetries + 1
	modelScript := &segmentScriptModel{script: func(turn int) (*schema.Message, error) {
		switch {
		case turn <= attemptsPerGeneration:
			return nil, errors.New("HTTP 503 Service Unavailable")
		case turn == attemptsPerGeneration+1:
			return schema.AssistantMessage("第一阶段完成。", nil), nil
		case turn <= 2*attemptsPerGeneration+1:
			return nil, errors.New("HTTP 503 Service Unavailable")
		default:
			return schema.AssistantMessage("第二阶段完成。", nil), nil
		}
	}}
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db), RunRepo: storage.NewRunRepo(db, testTaskPolicy()),
		ToolReg: tools.NewRegistry(), ModelFactory: func(string, string) (model.ToolCallingChatModel, error) { return modelScript, nil },
	})
	var delays []time.Duration
	engine.retrySleep = func(_ context.Context, delay time.Duration) error {
		delays = append(delays, delay)
		return nil
	}
	engine.retryJitter = func(delay time.Duration) time.Duration { return delay }
	disableModelRetryBackoff(engine)
	preset := &Preset{ID: "segment-retry-reset", SystemPrompt: "RETRY", Tools: []string{}, PermissionMode: tools.PermAuto}
	controller := &runSegmentController{MaxSegments: 2, RetryFirstGeneration: true, ShouldContinue: func(_ context.Context, input segmentDecisionInput) (bool, error) {
		return input.Segment == 1, nil
	}}
	_, assistant, done, err := engine.RunWithPresetAndOptions(t.Context(), conversation.ID, "分段重试", "p::m", preset, RunOptions{
		origin: originDesktop, maxIterations: 2*attemptsPerGeneration + 2, segmentController: controller,
	})
	if err != nil {
		t.Fatal(err)
	}
	var result RunResult
	select {
	case result = <-done:
	case <-time.After(45 * time.Second):
		t.Fatal("task run did not finish")
	}
	if result.Status != storage.StatusDone || result.Err != nil {
		t.Fatalf("result = %+v", result)
	}
	wantCalls := 2*attemptsPerGeneration + 2
	if modelScript.calls() != wantCalls || len(delays) != 2 || delays[0] != 2*time.Second || delays[1] != 2*time.Second {
		t.Fatalf("calls = %d, delays = %v; want %d calls and two segment delays", modelScript.calls(), delays, wantCalls)
	}
	runs, err := engine.runRepo.ListByConversation(t.Context(), conversation.ID)
	if err != nil || len(runs) != 1 || runs[0].ID != assistant.RunID {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}
}

func TestDesktopSegmentDoesNotReenterForRateLimit(t *testing.T) {
	bus, db := newTestEnv(t)
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{Title: "限流不重入"}
	if err := conversations.Create(t.Context(), conversation); err != nil {
		t.Fatal(err)
	}
	chatModel := &retryTestModel{failures: 99, err: errors.New("HTTP 429 Too Many Requests")}
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db), RunRepo: storage.NewRunRepo(db, testTaskPolicy()),
		ToolReg: tools.NewRegistry(), ModelFactory: func(string, string) (model.ToolCallingChatModel, error) { return chatModel, nil },
	})
	engine.retrySleep = func(context.Context, time.Duration) error {
		t.Fatal("429 must not trigger segment backoff")
		return nil
	}
	disableModelRetryBackoff(engine)
	preset := &Preset{ID: "rate-limit", SystemPrompt: "RATE", Tools: []string{}, PermissionMode: tools.PermAuto}
	_, _, done, err := engine.RunWithPresetAndOptions(t.Context(), conversation.ID, "限流", "p::m", preset, RunOptions{
		origin: originDesktop, maxIterations: 5,
		segmentController: &runSegmentController{MaxSegments: 1, RetryFirstGeneration: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	wantCalls := modelMaxRetries + 1
	if result.Status != storage.StatusError || result.FailureCode != storage.RunFailureProviderRateLimit || chatModel.callCount() != wantCalls {
		t.Fatalf("result = %+v, calls = %d; want %d calls", result, chatModel.callCount(), wantCalls)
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

func TestModelRetryDisplayPersistenceFailureDoesNotBlockRetry(t *testing.T) {
	bus, db := newTestEnv(t)
	conversations := storage.NewConversationRepo(db)
	messages := storage.NewMessageRepo(db)
	conversation := &storage.Conversation{Title: "模型重试展示降级"}
	if err := conversations.Create(t.Context(), conversation); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL.Exec(`CREATE TRIGGER fail_retry_part BEFORE INSERT ON message_parts
		WHEN NEW.type = 'retry'
		BEGIN SELECT RAISE(ABORT, 'injected retry display failure'); END`); err != nil {
		t.Fatal(err)
	}
	chatModel := &retryTestModel{failures: 2, err: errors.New("dial tcp connection reset by peer")}
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: messages, ToolReg: tools.NewRegistry(),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) { return chatModel, nil },
	})
	disableModelRetryBackoff(engine)
	changes, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()
	_, assistant, done, err := engine.Run(t.Context(), conversation.ID, "测试重试展示降级", MakeModelRef("p", "m"), "")
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.Status != storage.StatusDone || result.Err != nil {
		t.Fatalf("result = %+v", result)
	}
	if chatModel.callCount() != 3 {
		t.Fatalf("model calls = %d, want 3", chatModel.callCount())
	}
	retries := 0
	deadline := time.After(2 * time.Second)
	for retries < 2 {
		select {
		case raw := <-changes:
			event := raw.(events.StreamEvent)
			if event.Type == events.EventType("model_retry") {
				retries++
			}
			if event.Type == events.EventError {
				t.Fatalf("unexpected run error: %+v", event.Payload)
			}
		case <-deadline:
			t.Fatalf("retry events = %d, want 2", retries)
		}
	}
	parts, err := messages.ListParts(t.Context(), assistant.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range parts {
		if part.Type == storage.PartRetry {
			t.Fatalf("failed retry display write produced a persisted part: %+v", part)
		}
	}
}
