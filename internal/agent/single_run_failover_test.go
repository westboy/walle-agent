package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"walle-agent/internal/provider"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

func TestSingleRunSegmentResetsFailoverAndMetersActualEndpoints(t *testing.T) {
	bus, db := newTestEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var primaryCalls atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		primaryCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		fmt.Fprint(w, `{"error":{"message":"fixture 503"}}`)
	}))
	t.Cleanup(primary.Close)
	var backupCalls atomic.Int32
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		call := backupCalls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: "+`{"choices":[{"index":0,"delta":{"role":"assistant","content":"backup-%d"},"finish_reason":"stop"}]}`+"\n\n", call)
		fmt.Fprint(w, "data: "+`{"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`+"\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(backup.Close)
	providers := storage.NewProviderRepo(db)
	addUsageTestProvider(t, providers, primary, "segment-primary", "primary", 32768)
	addUsageTestProvider(t, providers, backup, "segment-backup", "backup", 4096)
	registry, err := provider.NewRegistry(providers)
	if err != nil {
		t.Fatal(err)
	}
	settings := storage.NewSettingsRepo(db)
	if err := settings.Set(ctx, settingFailoverChain, `["segment-primary::primary","segment-backup::backup"]`); err != nil {
		t.Fatal(err)
	}
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{Title: "段级故障转移"}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	usage := storage.NewUsageRepo(db)
	engine := NewEngine(EngineDeps{
		Bus: bus, Registry: registry, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db),
		RunRepo: storage.NewRunRepo(db, testTaskPolicy()), UsageRepo: usage, ToolReg: tools.NewRegistry(), Settings: settings,
	})
	disableModelRetryBackoff(engine)
	preset := &Preset{ID: "segment-failover", SystemPrompt: "FAILOVER", Tools: []string{}, PermissionMode: tools.PermAuto}
	controller := &runSegmentController{MaxSegments: 2, ShouldContinue: func(_ context.Context, input segmentDecisionInput) (bool, error) {
		return input.Segment == 1, nil
	}}
	_, assistant, done, err := engine.RunWithPresetAndOptions(ctx, conversation.ID, "分段重试", MakeModelRef("segment-primary", "primary"), preset, RunOptions{segmentController: controller, maxIterations: 2 * (modelMaxRetries + 2)})
	if err != nil {
		t.Fatal(err)
	}
	var result RunResult
	select {
	case result = <-done:
	case <-time.After(60 * time.Second):
		t.Fatal("task run did not finish")
	}
	if result.Status != storage.StatusDone || result.Err != nil {
		t.Fatalf("result = %+v", result)
	}
	wantPrimaryCalls := 2 * (modelMaxRetries + 1)
	wantBackupCalls := 2
	if int(primaryCalls.Load()) != wantPrimaryCalls || int(backupCalls.Load()) != wantBackupCalls {
		t.Fatalf("physical calls primary=%d backup=%d; want primary=%d backup=%d", primaryCalls.Load(), backupCalls.Load(), wantPrimaryCalls, wantBackupCalls)
	}
	attempts, err := usage.ListConversationRequests(ctx, conversation.ID, 32, 0)
	if err != nil || len(attempts) != wantPrimaryCalls+wantBackupCalls {
		t.Fatalf("usage attempts = %+v, %v", attempts, err)
	}
	byModel := make(map[string]int)
	for _, attempt := range attempts {
		byModel[attempt.Model]++
		if attempt.RunID != assistant.RunID {
			t.Fatalf("attempt lost Run ownership: %+v", attempt)
		}
	}
	if byModel["primary"] != wantPrimaryCalls || byModel["backup"] != wantBackupCalls {
		t.Fatalf("usage by model = %v", byModel)
	}
}
