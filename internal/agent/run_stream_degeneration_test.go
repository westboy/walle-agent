package agent

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type staticAgentEventIterator struct {
	event *adk.AgentEvent
	done  bool
}

func (i *staticAgentEventIterator) Next() (*adk.AgentEvent, bool) {
	if i.done {
		return nil, false
	}
	i.done = true
	return i.event, true
}

func TestRunStreamStopsRepeatedTextAndClosesUpstream(t *testing.T) {
	sentence := "这是一个足够长的模型回复句子，用于验证流式重复输出会停止接收。"
	chunks := []string{sentence + "\n", sentence + "\n", sentence + "\n", "这句话不应该继续接收"}

	reader, writer := schema.Pipe[*schema.Message](0)
	var sent atomic.Int32
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		defer writer.Close()
		for _, content := range chunks {
			if writer.Send(&schema.Message{Role: schema.Assistant, Content: content}, nil) {
				return
			}
			sent.Add(1)
		}
	}()

	var emitted strings.Builder
	var stats outputDegenerationStats
	stream := newRunStream(runStreamConfig{
		ctx:        context.Background(),
		flushBytes: 4096,
		emit:       func(events.EventType, any) {},
		emitDelta: func(_ string, _ schema.RoleType, text string) error {
			emitted.WriteString(text)
			return nil
		},
		appendPart: func(*storage.MessagePart) error { return nil },
		onOutputDegenerated: func(got outputDegenerationStats) {
			stats = got
		},
		fail: func(string, string, error) RunResult {
			t.Fatal("consumeAttempt must not finalize the run")
			return RunResult{}
		},
		cancelRun: func() RunResult {
			t.Fatal("repeated text must not be classified as cancellation")
			return RunResult{}
		},
	})
	stream.beginSegment("segment-degeneration")
	attempt := stream.consumeAttempt(&staticAgentEventIterator{event: &adk.AgentEvent{Output: &adk.AgentOutput{
		MessageOutput: &adk.MessageVariant{IsStreaming: true, MessageStream: reader, Role: schema.Assistant},
	}}})

	if attempt.Status != storage.StatusError || attempt.Code != "run_error" || attempt.At != "model.stream.recv" {
		t.Fatalf("attempt = %+v", attempt)
	}
	if !errors.Is(attempt.Err, errNoProgress) {
		t.Fatalf("attempt error = %v, want no_progress", attempt.Err)
	}
	var degeneration *outputDegenerationError
	if !errors.As(attempt.Err, &degeneration) {
		t.Fatalf("attempt error type = %T, want outputDegenerationError", attempt.Err)
	}
	if attempt.NoEffects {
		t.Fatal("partial model output must disable segment retry")
	}
	if _, failureCode := classifyTaskFailureAt(attempt.Code, attempt.At, attempt.Err, false); failureCode != storage.RunFailureNoProgress {
		t.Fatalf("failure code = %s, want no_progress", failureCode)
	}
	if stats.RepeatCount != 3 || stats.PatternHash == "" {
		t.Fatalf("logged stats = %+v", stats)
	}
	wantText := strings.Join(chunks[:3], "")
	if emitted.String() != wantText || stream.text() != wantText {
		t.Fatalf("preserved text = %q / %q, want %q", emitted.String(), stream.text(), wantText)
	}
	if strings.Contains(stream.text(), chunks[3]) {
		t.Fatalf("stream consumed text after degeneration: %q", stream.text())
	}
	select {
	case <-writerDone:
	case <-time.After(time.Second):
		t.Fatal("upstream stream was not closed")
	}
	if got := sent.Load(); got != 3 {
		t.Fatalf("upstream chunks sent = %d, want 3", got)
	}
}

type repeatedTextModel struct {
	calls  atomic.Int32
	chunks []*schema.Message
}

func (m *repeatedTextModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	return nil, errors.New("unexpected non-streaming generation")
}

func (m *repeatedTextModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	m.calls.Add(1)
	return schema.StreamReaderFromArray(m.chunks), nil
}

func (m *repeatedTextModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func TestEngineRepeatedTextStopsWithoutModelRetry(t *testing.T) {
	bus, db := newTestEnv(t)
	conversations := storage.NewConversationRepo(db)
	messages := storage.NewMessageRepo(db)
	runs := storage.NewRunRepo(db, testTaskPolicy())
	sentence := "这是一个足够长的模型回复句子，用于验证引擎会停止重复输出且不会重试。"
	repeating := &repeatedTextModel{chunks: []*schema.Message{
		{Role: schema.Assistant, Content: sentence + "\n"},
		{Role: schema.Assistant, Content: sentence + "\n"},
		{Role: schema.Assistant, Content: sentence + "\n"},
		{Role: schema.Assistant, Content: "这句话不应该继续接收"},
	}}
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: messages, RunRepo: runs, ToolReg: tools.NewRegistry(),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) { return repeating, nil },
	})
	conversation := &storage.Conversation{Title: "重复输出", ModelID: MakeModelRef("p", "m")}
	if err := conversations.Create(t.Context(), conversation); err != nil {
		t.Fatal(err)
	}
	_, assistant, done, err := engine.Run(t.Context(), conversation.ID, "请回答", MakeModelRef("p", "m"), "")
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.Status != storage.StatusError || result.StopReason != storage.RunStopNoProgress || result.FailureCode != storage.RunFailureNoProgress {
		t.Fatalf("result = %+v", result)
	}
	if !errors.Is(result.Err, errNoProgress) {
		t.Fatalf("result error = %v", result.Err)
	}
	if result.notice != errNoProgress.Error() {
		t.Fatalf("notice = %q, want %q", result.notice, errNoProgress.Error())
	}
	if got := repeating.calls.Load(); got != 1 {
		t.Fatalf("model stream calls = %d, want 1", got)
	}
	run, err := runs.Get(t.Context(), assistant.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if run.FailureCode != string(storage.RunFailureNoProgress) || run.FailurePhase != "model.stream.recv" || run.StopReason != storage.RunStopNoProgress {
		t.Fatalf("stored run = %+v", run)
	}
	parts, err := messages.ListParts(t.Context(), assistant.ID)
	if err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	for _, part := range parts {
		if part.Type == storage.PartText {
			text.WriteString(part.Content)
		}
	}
	if got := text.String(); got != strings.Repeat(sentence+"\n", 3) {
		t.Fatalf("persisted text = %q", got)
	}
}
