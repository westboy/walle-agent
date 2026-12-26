package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/events"
	"walle-agent/internal/provider"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/tools/builtin"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type metricsStreamModel struct{ turn int }

func (m *metricsStreamModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	return nil, errors.New("expected the streaming entry point")
}

func (m *metricsStreamModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func (m *metricsStreamModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	m.turn++
	if m.turn == 1 {
		return schema.StreamReaderFromArray([]*schema.Message{
			{
				Role:             schema.Assistant,
				ReasoningContent: "内部推理",
				ToolCalls: []schema.ToolCall{{ID: "metrics-call", Type: "function", Function: schema.FunctionCall{
					Name: "file_read", Arguments: `{"path":"test.txt"}`,
				}}},
			},
			{Role: schema.Assistant, ResponseMeta: &schema.ResponseMeta{Usage: &schema.TokenUsage{
				PromptTokens: 40, CompletionTokens: 12, TotalTokens: 52,
				PromptTokenDetails: schema.PromptTokenDetails{CachedTokens: 16},
			}}},
		}), nil
	}
	return schema.StreamReaderFromArray([]*schema.Message{
		{Role: schema.Assistant, Content: " \n"},
		{Role: schema.Assistant, Content: "已读取。"},
		{Role: schema.Assistant, ResponseMeta: &schema.ResponseMeta{Usage: &schema.TokenUsage{
			PromptTokens: 70, CompletionTokens: 8,
			PromptTokenDetails: schema.PromptTokenDetails{CachedTokens: 4},
		}}},
	}), nil
}

func TestRunMetricsFollowVisibleReplyAndAggregateModelCalls(t *testing.T) {
	ctx := context.Background()
	bus, db := newTestEnv(t)
	convRepo := storage.NewConversationRepo(db)
	conv := &storage.Conversation{Title: "运行指标"}
	if err := convRepo.Create(ctx, conv); err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "test.txt"), []byte("fixture"), 0o644); err != nil {
		t.Fatal(err)
	}
	fileRead, err := builtin.NewFileRead(workspace)
	if err != nil {
		t.Fatal(err)
	}
	registry := tools.NewRegistry()
	if err := registry.Register(tools.Entry{Name: "file_read", Tool: fileRead, Risk: tools.RiskLow}); err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: convRepo, MsgRepo: storage.NewMessageRepo(db), Workspace: workspace, ToolReg: registry,
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) { return &metricsStreamModel{}, nil },
	})
	eventsCh, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()
	_, assistant, done, err := engine.Run(ctx, conv.ID, "读取文件", MakeModelRef("p", "m"), "")
	if err != nil {
		t.Fatal(err)
	}
	var snapshots []events.RunMetricsPayload
	var firstCallCounted, replySeen bool
	var previous events.EventType
	deadline := time.After(5 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("run did not emit its terminal event")
		case event := <-eventsCh:
			ev := event.(events.StreamEvent)
			switch ev.Type {
			case events.EventDelta:
				text := ev.Payload.(events.DeltaPayload).Text
				replySeen = replySeen || strings.TrimSpace(text) != ""
			case events.EventError:
				t.Fatalf("unexpected run error: %+v", ev.Payload)
			case events.EventRunMetrics:
				payload := ev.Payload.(events.RunMetricsPayload)
				if ev.ConversationID != conv.ID || ev.RunID != assistant.RunID || ev.MessageID != assistant.ID || payload.Source != storage.RunSourceChat {
					t.Fatalf("misidentified metrics event: %+v", ev)
				}
				if (payload.FirstReplyMs != nil) != replySeen {
					t.Fatalf("first reply must be measured only after visible output: %+v", payload)
				}
				if len(snapshots) > 0 && (payload.StartedAtMs != snapshots[0].StartedAtMs || payload.ElapsedMs < snapshots[len(snapshots)-1].ElapsedMs) {
					t.Fatalf("metrics clock regressed: %+v", payload)
				}
				if payload.TotalTokens == 52 && payload.InputTokens == 40 && payload.OutputTokens == 12 &&
					payload.CacheHitTokens == 16 && payload.FirstReplyMs == nil && payload.OutputTokensPerSecond == 0 {
					firstCallCounted = true
				}
				snapshots = append(snapshots, payload)
			case events.EventDone:
				if previous != events.EventRunMetrics || len(snapshots) < 4 || !firstCallCounted {
					t.Fatalf("missing expected snapshots before completion: %+v", snapshots)
				}
				initial, final := snapshots[0], snapshots[len(snapshots)-1]
				if !initial.Running || initial.ElapsedMs != 0 || initial.TotalTokens != 0 || initial.CacheHitTokens != 0 || initial.FirstReplyMs != nil {
					t.Fatalf("invalid initial metrics: %+v", initial)
				}
				if final.Running || final.TotalTokens != 130 || final.InputTokens != 110 || final.OutputTokens != 20 ||
					final.CacheHitTokens != 20 || final.FirstReplyMs == nil || final.ElapsedMs < *final.FirstReplyMs {
					t.Fatalf("invalid terminal metrics: %+v", final)
				}
				if result := <-done; result.Status != storage.StatusDone || result.InputTokens != 110 || result.OutputTokens != 20 {
					t.Fatalf("existing usage result changed: %+v", result)
				}
				return
			}
			previous = ev.Type
		}
	}
}

func TestRunMetricsJSONRetainsZeroReplyAndOmitsMissingStats(t *testing.T) {
	started := time.Now()
	metrics := runMetrics{started: started}
	if metrics.observeReply(started, " ") || !metrics.observeReply(started, "答") {
		t.Fatal("only visible reply content should establish the measurement")
	}
	data, err := json.Marshal(metrics.snapshot(started, true))
	if err != nil {
		t.Fatal(err)
	}
	jsonText := string(data)
	if !strings.Contains(jsonText, `"firstReplyMs":0`) || strings.Contains(jsonText, `"totalTokens"`) ||
		strings.Contains(jsonText, `"inputTokens"`) || strings.Contains(jsonText, `"outputTokens"`) ||
		strings.Contains(jsonText, `"outputTokensPerSecond"`) || strings.Contains(jsonText, `"cacheHitTokens"`) {
		t.Fatalf("unexpected optional stats: %s", data)
	}
}

func TestRunMetricsCountsProjectMapAndExplorationTools(t *testing.T) {
	metrics := runMetrics{started: time.Now()}
	metrics.observeModelRound()
	metrics.observeModelRound()
	metrics.observeToolCall("dir_list", "entries", nil)
	metrics.observeToolCall("grep", "matches", nil)
	metrics.observeToolCall("file_read", "content", nil)
	metrics.observeToolCall("project_map", "cache: hit\ntruncated: false", nil)
	metrics.observeToolCall("project_map", "cache: miss\ntruncated: false", errors.New("failed"))
	got := metrics.projectContext
	if got.ModelRounds != 2 || got.ToolCalls != 5 || got.DirListCalls != 1 || got.GrepCalls != 1 || got.FileReadCalls != 1 {
		t.Fatalf("tool counts = %+v", got)
	}
	if got.MapCalls != 2 || got.MapCacheHits != 1 || got.MapOutputTokens != provider.EstimateTextTokens("cache: hit\ntruncated: false") {
		t.Fatalf("project map metrics = %+v", got)
	}
}

func TestTextStreamRateUsesOnlyPureMeasuredOutput(t *testing.T) {
	start := time.Now()
	usage := schema.TokenUsage{CompletionTokens: 20}
	var timing textStreamTiming
	timing.observe(&schema.Message{Content: " \n"}, start)
	timing.observe(&schema.Message{Content: "第一部分"}, start.Add(time.Second))
	if got := timing.tokensPerSecond(&usage); got != 0 {
		t.Fatalf("one body chunk yielded a rate: %v", got)
	}
	timing.observe(&schema.Message{Content: "第二部分"}, start.Add(2*time.Second))
	if got := timing.tokensPerSecond(&usage); got != 20 {
		t.Fatalf("observed rate = %v, want 20", got)
	}
	short := timing
	short.last = short.first.Add(99 * time.Millisecond)
	if got := short.tokensPerSecond(&usage); got != 0 {
		t.Fatalf("short buffered burst yielded a rate: %v", got)
	}
	withReasoningUsage := usage
	withReasoningUsage.CompletionTokensDetails.ReasoningTokens = 3
	if got := timing.tokensPerSecond(&withReasoningUsage); got != 0 {
		t.Fatalf("reported reasoning should prevent a text rate: %v", got)
	}
	for _, nonText := range []*schema.Message{{ReasoningContent: "推理"}, {ToolCalls: []schema.ToolCall{{ID: "tool"}}}} {
		mixed := timing
		mixed.observe(nonText, start.Add(3*time.Second))
		if got := mixed.tokensPerSecond(&usage); got != 0 {
			t.Fatalf("mixed output yielded a text rate: %v", got)
		}
	}
}
