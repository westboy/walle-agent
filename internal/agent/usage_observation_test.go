package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"walle-agent/internal/events"
	"walle-agent/internal/provider"
	"walle-agent/internal/secret"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/tools/builtin"
	"walle-agent/internal/workitem"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
)

func addUsageTestProvider(t *testing.T, repo *storage.ProviderRepo, server *httptest.Server, id, model string, window int) {
	t.Helper()
	models, err := json.Marshal([]provider.ModelMeta{{ID: model, Name: model, ContextWindow: window}})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(context.Background(), &storage.Provider{ID: id, Name: id, BaseURL: server.URL + "/v1", ModelsJSON: string(models), Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := secret.SetProviderKey(id, "fixture-only"); err != nil {
		t.Fatal(err)
	}
}

func TestGoalContextSummaryMeteredOnPinnedModel(t *testing.T) {
	bus, db := newTestEnv(t)
	ctx := t.Context()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Stream   bool   `json:"stream"`
			Model    string `json:"model"`
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Model != "model" {
			t.Errorf("请求模型异常: %+v %v", req.Model, err)
			return
		}
		var contents strings.Builder
		for _, m := range req.Messages {
			contents.WriteString(m.Content)
		}
		text := contents.String()
		if !req.Stream {
			if strings.Contains(text, "CURRENT") || strings.Contains(text, "SYSTEM") || !strings.Contains(text, "OLD") {
				t.Error("摘要未隔离历史")
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"history-result"},"finish_reason":"stop"}],"usage":{"prompt_tokens":111,"completion_tokens":10}}`)
			return
		}
		for _, marker := range []string{"CURRENT", "SYSTEM", "history-result"} {
			if !strings.Contains(text, marker) {
				t.Errorf("主模型未收到 %s", marker)
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: "+`{"choices":[{"index":0,"delta":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`+"\n\ndata: "+`{"choices":[],"usage":{"prompt_tokens":120,"completion_tokens":2}}`+"\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(server.Close)
	repo := storage.NewProviderRepo(db)
	addUsageTestProvider(t, repo, server, "context-fixture", "model", 4096)
	registry, err := provider.NewRegistry(repo)
	if err != nil {
		t.Fatal(err)
	}
	convs := storage.NewConversationRepo(db)
	messages := storage.NewMessageRepo(db)
	conv := &storage.Conversation{Title: "压缩计量", ModelID: "context-fixture::model"}
	if err := convs.Create(ctx, conv); err != nil {
		t.Fatal(err)
	}
	for range 8 {
		addTextMessage(t, messages, conv.ID, storage.RoleUser, "OLD"+strings.Repeat("早", 300))
		addTextMessage(t, messages, conv.ID, storage.RoleAssistant, strings.Repeat("答", 300))
	}
	settings := storage.NewSettingsRepo(db)
	if err := settings.Set(ctx, settingContextSummarizeModel, "disallowed::other"); err != nil {
		t.Fatal(err)
	}
	usage := storage.NewUsageRepo(db)
	engine := NewEngine(EngineDeps{Bus: bus, Registry: registry, RunRepo: storage.NewRunRepo(db, testTaskPolicy()), UsageRepo: usage, Settings: settings, ConvRepo: convs, MsgRepo: messages, ToolReg: tools.NewRegistry()})
	budget := &goalTokenBudget{limit: 20000}
	_, msg, done, err := engine.RunWithPresetAndOptions(ctx, conv.ID, "CURRENT", conv.ModelID, &Preset{ID: "work", SystemPrompt: "SYSTEM"}, RunOptions{Source: storage.RunSourceGoal, PinModel: true, EndpointID: "context-fixture|" + server.URL + "/v1", tokenBudget: budget, maxIterations: 3})
	if err != nil {
		t.Fatal(err)
	}
	if result := <-done; result.Status != storage.StatusDone {
		t.Fatal(result.Err)
	}
	rows, err := usage.ListConversationRequests(ctx, conv.ID, 20, 0)
	if err != nil || len(rows) != 2 || rows[0].Purpose != "work" || rows[1].Purpose != "history_summary" || rows[0].RunID != msg.RunID || rows[1].RunID != msg.RunID || rows[0].Context.Compression != "applied" {
		t.Fatalf("错误的用量记录: %+v %v", rows, err)
	}
	if in, out := budget.totals(); in != 231 || out != 12 {
		t.Fatalf("目标累计用量=%d / %d", in, out)
	}
}

func TestRunUsageObservesActualFailoverAttemptsWithOneLogicalRequest(t *testing.T) {
	bus, db := newTestEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	failed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"error":{"message":"fixture rate limit"}}`)
	}))
	t.Cleanup(failed.Close)
	firstVisible := make(chan struct{})
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var request map[string]any
		if err := json.NewDecoder(req.Body).Decode(&request); err != nil || request["model"] != "backup" {
			t.Error("incorrect fallback model request")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"role":"assistant","content":"第一个片段。"}}]}`+"\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-firstVisible:
		case <-req.Context().Done():
			return
		}
		time.Sleep(150 * time.Millisecond)
		fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"content":"第二个片段。"},"finish_reason":"stop"}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[],"usage":{"prompt_tokens":80,"completion_tokens":19,"total_tokens":99,"prompt_tokens_details":{"cached_tokens":0}}}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
		w.(http.Flusher).Flush()
	}))
	t.Cleanup(backup.Close)
	providers := storage.NewProviderRepo(db)
	addUsageTestProvider(t, providers, failed, "metered-primary", "primary", 32768)
	addUsageTestProvider(t, providers, backup, "metered-backup", "backup", 4096)
	registry, err := provider.NewRegistry(providers)
	if err != nil {
		t.Fatal(err)
	}
	settings := storage.NewSettingsRepo(db)
	if err := settings.Set(ctx, settingFailoverChain, `["metered-primary::primary","metered-backup::backup"]`); err != nil {
		t.Fatal(err)
	}
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{Title: "请求级计量"}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	usageRepo := storage.NewUsageRepo(db)
	engine := NewEngine(EngineDeps{
		Bus: bus, Registry: registry, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db),
		RunRepo: storage.NewRunRepo(db, testTaskPolicy()), UsageRepo: usageRepo, ToolReg: tools.NewRegistry(), Settings: settings,
	})
	disableModelRetryBackoff(engine)
	eventCh, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()
	_, assistant, done, err := engine.Run(ctx, conversation.ID, "记一轮请求", MakeModelRef("metered-primary", "primary"), "")
	if err != nil {
		t.Fatal(err)
	}
	completed := false
	released := false
	for !completed {
		select {
		case raw := <-eventCh:
			event := raw.(events.StreamEvent)
			if event.Type == events.EventDelta && !released && strings.Contains(event.Payload.(events.DeltaPayload).Text, "第一个片段") {
				released = true
				close(firstVisible)
			}
		case result := <-done:
			if result.Err != nil || !strings.Contains(result.Text, "第二个片段") {
				t.Fatalf("run result = %+v", result)
			}
			completed = true
		case <-ctx.Done():
			t.Fatal("run did not finish")
		}
	}
	attempts, err := usageRepo.ListConversationRequests(ctx, conversation.ID, 20, 0)
	wantPrimaryAttempts := modelMaxRetries + 1
	if err != nil || len(attempts) != wantPrimaryAttempts+1 {
		t.Fatalf("actual requests = %+v, %v", attempts, err)
	}
	byModel := make(map[string][]storage.UsageAttempt)
	for _, attempt := range attempts {
		byModel[attempt.Model] = append(byModel[attempt.Model], attempt)
	}
	primaryAttempts, backupAttempts := byModel["primary"], byModel["backup"]
	if len(primaryAttempts) != wantPrimaryAttempts || len(backupAttempts) != 1 {
		t.Fatalf("attempts by model = primary:%d backup:%d", len(primaryAttempts), len(backupAttempts))
	}
	first, second := primaryAttempts[0], backupAttempts[0]
	if first.ID == second.ID || first.LogicalRequestID != second.LogicalRequestID || first.EndpointID == second.EndpointID ||
		first.State != storage.UsageAttemptFailed || second.State != storage.UsageAttemptCompleted || second.RunID != assistant.RunID ||
		first.Context.Window == nil || *first.Context.Window != 32768 || second.Context.Window == nil || *second.Context.Window != 4096 ||
		second.Tokens.Input == nil || *second.Tokens.Input != 80 || second.Tokens.CacheRead == nil || *second.Tokens.CacheRead != 0 ||
		second.Tokens.CacheWrite != nil || second.Speed == nil || second.Speed.Source != "stream" {
		t.Fatalf("bad failover accounting: first=%+v second=%+v", first, second)
	}
	for _, attempt := range primaryAttempts[1:] {
		if attempt.ID == first.ID || attempt.LogicalRequestID != first.LogicalRequestID || attempt.State != storage.UsageAttemptFailed {
			t.Fatalf("retry lost physical request identity or logical ownership: %+v", attempt)
		}
	}
	snapshot, err := usageRepo.GetConversationObservability(ctx, conversation.ID, assistant.RunID)
	if err != nil || snapshot.Run == nil || snapshot.Run.TTFTMS == nil || snapshot.Run.ElapsedMS == nil ||
		snapshot.Context == nil || snapshot.Context.Model != "backup" {
		t.Fatalf("durable Run timing or current actual model unavailable: %+v, %v", snapshot, err)
	}
}

func TestFallbackCompressionMetersAuthorizedSummaryAndKeepsToolPairs(t *testing.T) {
	bus, db := newTestEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body json.RawMessage
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil || !strings.Contains(string(body), "history-marker") || strings.Contains(string(body), "active-tool-result") || strings.Contains(string(body), "fixed-system-marker") {
			t.Error("summary request did not isolate the compressible history")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"保留旧对话结论。"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1100,"completion_tokens":10}}`)
	}))
	t.Cleanup(server.Close)
	providers := storage.NewProviderRepo(db)
	addUsageTestProvider(t, providers, server, "metered-compaction", "backup", 1024)
	registry, err := provider.NewRegistry(providers)
	if err != nil {
		t.Fatal(err)
	}
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{Title: "备用模型压缩"}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	settings := storage.NewSettingsRepo(db)
	if err := settings.Set(ctx, settingContextKeepTurns, "1"); err != nil {
		t.Fatal(err)
	}
	runs := storage.NewRunRepo(db, testTaskPolicy())
	usage := storage.NewUsageRepo(db)
	prepared, err := runs.Prepare(ctx, storage.PrepareRunInput{ConversationID: conversation.ID, Content: "继续"})
	if err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(EngineDeps{Bus: bus, Registry: registry, RunRepo: runs, UsageRepo: usage, Settings: settings})
	scope, observed := engine.beginUsageObservation(ctx, ctx, prepared.Run.ID, "", "", engine.logger)
	firstSystem := schema.SystemMessage("fixed-system-marker one")
	secondSystem := schema.SystemMessage("fixed-system-marker two")
	request := schema.AssistantMessage("执行读取", []schema.ToolCall{{ID: "keep-call", Type: "function", Function: schema.FunctionCall{Name: "file_read", Arguments: `{}`}}})
	result := &schema.Message{Role: schema.Tool, ToolCallID: "keep-call", Content: "active-tool-result"}
	input := []*schema.Message{
		firstSystem, secondSystem, schema.UserMessage(strings.Repeat("history-marker ", 140)), schema.AssistantMessage("早期回复", nil),
		schema.UserMessage("近期问题"), schema.AssistantMessage("近期回复", nil), request, result,
	}
	output := engine.prepareFailoverHistory(scope, "metered-compaction", "backup", input)
	if len(output) != 7 || output[0] != firstSystem || output[1] != secondSystem || !strings.Contains(output[2].Content, "保留旧对话结论") ||
		output[len(output)-2] != request || output[len(output)-1] != result || observed.nextCompression.Load() == nil {
		t.Fatalf("compaction lost system instructions or tool-call pairing: %+v", output)
	}
	attempts, err := usage.ListConversationRequests(ctx, conversation.ID, 20, 0)
	if err != nil || len(attempts) != 1 || attempts[0].Purpose != "history_summary" || attempts[0].Model != "backup" ||
		attempts[0].Tokens.Input == nil || *attempts[0].Tokens.Input != 1100 {
		t.Fatalf("auxiliary dispatch wasn't metered in the same Run: %+v, %v", attempts, err)
	}
}

func TestGoalJudgeUsageKeepsCompletedWorkRunOwnership(t *testing.T) {
	t.Run("unlimited", func(t *testing.T) { checkGoalJudgeUsage(t, GoalBudget{}) })
	t.Run("explicit limits", func(t *testing.T) {
		checkGoalJudgeUsage(t, GoalBudget{MaxTurns: 1, MaxTokens: 5000, MaxDurationMs: 5000})
	})
}

func checkGoalJudgeUsage(t *testing.T, budget GoalBudget) {
	t.Helper()
	// 给预设和运行上下文留出空间，同时让模型窗口小于显式 Goal 预算。
	const goalWindow = 4096
	bus, db := newTestEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Stream              bool  `json:"stream"`
			MaxTokens           int64 `json:"max_tokens"`
			MaxCompletionTokens int64 `json:"max_completion_tokens"`
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Error("model request unavailable")
			return
		}
		if outputLimit := max(body.MaxTokens, body.MaxCompletionTokens); outputLimit <= 0 || outputLimit >= goalWindow {
			t.Errorf("Goal output reservation = %d, want 0 < limit < %d", outputLimit, goalWindow)
		}
		if !body.Stream {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"YES 可以验收"},"finish_reason":"stop"}],"usage":{"prompt_tokens":13,"completion_tokens":5}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"role":"assistant","content":"工作结果。"},"finish_reason":"stop"}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[],"usage":{"prompt_tokens":31,"completion_tokens":7}}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(server.Close)
	providers := storage.NewProviderRepo(db)
	addUsageTestProvider(t, providers, server, "metered-goal", "goal-model", goalWindow)
	registry, err := provider.NewRegistry(providers)
	if err != nil {
		t.Fatal(err)
	}
	modelRef := MakeModelRef("metered-goal", "goal-model")
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{Title: "目标计量", ModelID: modelRef}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	usage := storage.NewUsageRepo(db)
	engine := NewEngine(EngineDeps{
		Bus: bus, Registry: registry, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db),
		RunRepo: storage.NewRunRepo(db, testTaskPolicy()), UsageRepo: usage, ToolReg: tools.NewRegistry(),
	})
	goals := storage.NewGoalRepo(db)
	goalEngine := NewGoalEngine(engine, goals, nil)
	goal, err := goalEngine.StartWithOptions(ctx, conversation.ID, "完成一个模拟任务", "有结果", budget, GoalOptions{ModelRef: modelRef})
	if err != nil {
		t.Fatal(err)
	}
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		current, err := goals.Get(ctx, goal.ID)
		if err != nil || current.Status == storage.GoalFailed || current.Status == storage.GoalPaused || current.Status == storage.GoalBlocked {
			t.Fatalf("Goal did not reach review: %+v, %v", current, err)
		}
		if current.Status == storage.GoalAwaitingReview {
			progress := goalEngine.loadProgress(current)
			if progressInt(progress, "inputTokens") != 44 || progressInt(progress, "outputTokens") != 12 {
				t.Fatalf("goal must include execution and review usage: %s", current.ProgressJSON)
			}
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("Goal did not finish its judge")
		case <-ticker.C:
		}
	}
	rows, err := usage.ListConversationRequests(ctx, conversation.ID, 20, 0)
	if err != nil || len(rows) != 2 || rows[0].Purpose != "goal_judge" || rows[1].Purpose != "work" || rows[0].RunID != rows[1].RunID ||
		rows[0].Tokens.Input == nil || *rows[0].Tokens.Input != 13 || rows[0].State != storage.UsageAttemptCompleted {
		t.Fatalf("Goal judge usage did not retain its work Run: %+v, %v", rows, err)
	}
}

func TestUsagePersistenceFailureAfterToolBatchStopsWithoutContinuation(t *testing.T) {
	bus, db := newTestEnv(t)
	ctx := t.Context()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if requests.Add(1) > 1 {
			t.Error("provider received another request after metering failed")
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		arguments := `{"subject":"计量失败后停止"}`
		fmt.Fprintf(w, "data: "+`{"id":"fixture","object":"chat.completion.chunk","created":1,"model":"model","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"create-task","type":"function","function":{"name":"TaskCreate","arguments":%q}}]},"finish_reason":null}]}`+"\n\n", arguments)
		fmt.Fprint(w, "data: "+`{"id":"fixture","object":"chat.completion.chunk","created":1,"model":"model","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":2}}`+"\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(server.Close)
	providers := storage.NewProviderRepo(db)
	addUsageTestProvider(t, providers, server, "usage-failure", "model", 4096)
	registry, err := provider.NewRegistry(providers)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL.Exec(`CREATE TRIGGER fail_second_model_usage_attempt BEFORE INSERT ON model_usage_attempts
		WHEN (SELECT COUNT(*) FROM model_usage_attempts) >= 1
		BEGIN SELECT RAISE(ABORT, 'injected usage ledger failure'); END`); err != nil {
		t.Fatal(err)
	}
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{Title: "计量失败回归", ModelID: MakeModelRef("usage-failure", "model"), WorkspaceMode: storage.WorkspaceUnbound}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	runRepo := storage.NewRunRepo(db, testTaskPolicy())
	taskRepo := storage.NewConversationTaskRepo(db, testTaskPolicy())
	manager := workitem.NewManager(storage.NewWorkItemRepo(db, testTaskPolicy()), bus)
	toolReg := tools.NewRegistry()
	create, err := builtin.NewTaskCreate(manager)
	if err != nil {
		t.Fatal(err)
	}
	if err := toolReg.Register(tools.Entry{Name: "TaskCreate", Tool: create, Risk: tools.RiskLow, Effect: tools.EffectNone}); err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(EngineDeps{
		Bus: bus, Registry: registry, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db), RunRepo: runRepo,
		UsageRepo: storage.NewUsageRepo(db), WorkTasks: manager, TaskRepo: taskRepo, ToolReg: toolReg,
		Approval: tools.NewApprovalManager(bus), EnableConversationProgress: true,
	})
	preset := &Preset{ID: "usage-failure", Tools: []string{"TaskCreate"}, PermissionMode: tools.PermAuto}
	eventCh, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()
	_, assistant, done, err := engine.RunWithPresetAndOptions(ctx, conversation.ID, "创建待办后失败", conversation.ModelID, preset, RunOptions{maxIterations: 3})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.Status != storage.StatusError || result.FailureCode != storage.RunFailureUsagePersistence || !errors.Is(result.Err, provider.ErrUsagePersistence) {
		t.Fatalf("result = %+v", result)
	}
	if requests.Load() != 1 {
		t.Fatalf("provider requests = %d", requests.Load())
	}
	runs, err := runRepo.ListByConversation(ctx, conversation.ID)
	if err != nil || len(runs) != 1 || runs[0].ID != assistant.RunID {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}
	run, err := runRepo.Get(ctx, assistant.RunID)
	if err != nil || run.FailureCode != string(storage.RunFailureUsagePersistence) || run.FailurePhase != "adk.event" ||
		run.StopReason != storage.RunStopTemporaryFailure {
		t.Fatalf("persisted run = %+v, err = %v", run, err)
	}
	tasks, err := taskRepo.List(ctx, conversation.ID)
	if err != nil || len(tasks) != 1 || tasks[0].State != storage.ConversationTaskReady || tasks[0].ActiveRunID != "" {
		t.Fatalf("tasks = %+v, err = %v", tasks, err)
	}
	view, err := taskRepo.GetView(ctx, conversation.ID, tasks[0].ID)
	if err != nil || len(view.Items) != 1 || view.Items[0].Status != storage.WorkItemPending {
		t.Fatalf("task view = %+v, err = %v", view, err)
	}
	projection := workitem.ProjectRecovery(view.Task, view.Items, view.Operations, run)
	if projection.Kind != workitem.RecoveryInspectFailure || projection.PrimaryAction != workitem.TaskActionViewRun {
		t.Fatalf("recovery = %+v", projection)
	}
	progress, err := engine.msgRepo.GetMessageProgress(ctx, conversation.ID, assistant.RunID, assistant.ID)
	if err != nil || !progress.Finalized || len(progress.Parts) != 1 || len(progress.Parts[0].Calls) != 1 ||
		progress.Parts[0].Calls[0].State != storage.ProgressCallSucceeded {
		t.Fatalf("tool batch was not preserved before failure: %+v, err = %v", progress, err)
	}
	if strings.Contains(result.PublicError().Error()+run.FailureReason, "injected usage ledger failure") {
		t.Fatal("raw storage failure leaked into public diagnostics")
	}
	var errorEvent events.StreamEvent
	for len(eventCh) > 0 {
		value := <-eventCh
		event := value.(events.StreamEvent)
		if event.Type == events.EventError {
			errorEvent = event
		}
	}
	payload, ok := errorEvent.Payload.(events.ErrorPayload)
	if !ok || payload.FailureCode != string(storage.RunFailureUsagePersistence) || payload.Retryable || !strings.Contains(payload.Message, "计量") {
		t.Fatalf("error payload = %+v", errorEvent.Payload)
	}
}

func TestUsagePersistenceFailureAfterShellResultStopsWithoutContinuation(t *testing.T) {
	for _, tc := range []struct {
		name           string
		command        string
		timeoutSeconds int
		operation      storage.TaskOperationStatus
	}{
		{name: "success", command: "echo ok", timeoutSeconds: 5, operation: storage.TaskOperationSucceeded},
		{name: "nonzero exit", command: "exit 7", timeoutSeconds: 5, operation: storage.TaskOperationFailed},
		{name: "timeout", command: "sleep 2", timeoutSeconds: 1, operation: storage.TaskOperationUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if runtime.GOOS == "windows" {
				switch tc.name {
				case "timeout":
					tc.command = "ping -n 3 127.0.0.1"
				case "nonzero exit":
					tc.command = "cmd /c exit 7"
				}
			}
			bus, db := newTestEnv(t)
			ctx := t.Context()
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				request := requests.Add(1)
				if request > 2 {
					t.Error("provider received another request after metering failed")
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				id, name, arguments := "create-task", "TaskCreate", `{"subject":"Shell 结果后计量失败"}`
				if request == 2 {
					id, name = "shell-result", "shell_exec"
					arguments = fmt.Sprintf(`{"command":%q,"timeout":%d}`, tc.command, tc.timeoutSeconds)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "data: "+`{"id":"fixture","object":"chat.completion.chunk","created":1,"model":"model","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":%q,"type":"function","function":{"name":%q,"arguments":%q}}]},"finish_reason":null}]}`+"\n\n", id, name, arguments)
				fmt.Fprint(w, "data: "+`{"id":"fixture","object":"chat.completion.chunk","created":1,"model":"model","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":2}}`+"\n\ndata: [DONE]\n\n")
			}))
			t.Cleanup(server.Close)
			providers := storage.NewProviderRepo(db)
			addUsageTestProvider(t, providers, server, "shell-usage-failure", "model", 4096)
			registry, err := provider.NewRegistry(providers)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.SQL.Exec(`CREATE TRIGGER fail_third_model_usage_attempt BEFORE INSERT ON model_usage_attempts
				WHEN (SELECT COUNT(*) FROM model_usage_attempts) >= 2
				BEGIN SELECT RAISE(ABORT, 'injected shell usage ledger failure'); END`); err != nil {
				t.Fatal(err)
			}
			workspace := t.TempDir()
			conversations := storage.NewConversationRepo(db)
			conversation := &storage.Conversation{Title: "Shell 计量失败回归", ModelID: MakeModelRef("shell-usage-failure", "model"), WorkspaceMode: storage.WorkspaceBound, WorkspacePath: workspace}
			if err := conversations.Create(ctx, conversation); err != nil {
				t.Fatal(err)
			}
			runRepo := storage.NewRunRepo(db, testTaskPolicy())
			taskRepo := storage.NewConversationTaskRepo(db, testTaskPolicy())
			manager := workitem.NewManager(storage.NewWorkItemRepo(db, testTaskPolicy()), bus)
			toolReg := tools.NewRegistry()
			create, err := builtin.NewTaskCreate(manager)
			if err != nil {
				t.Fatal(err)
			}
			shell, err := builtin.NewShellExec(workspace)
			if err != nil {
				t.Fatal(err)
			}
			for name, implementation := range map[string]tool.InvokableTool{"TaskCreate": create, "shell_exec": shell} {
				risk, effect := tools.RiskLow, tools.EffectNone
				if name == "shell_exec" {
					risk, effect = tools.RiskLow, tools.EffectReported
				}
				if err := toolReg.Register(tools.Entry{Name: name, Tool: implementation, Risk: risk, Effect: effect}); err != nil {
					t.Fatal(err)
				}
			}
			engine := NewEngine(EngineDeps{
				Bus: bus, Registry: registry, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db), RunRepo: runRepo,
				UsageRepo: storage.NewUsageRepo(db), WorkTasks: manager, TaskRepo: taskRepo, ToolReg: toolReg,
				Approval: tools.NewApprovalManager(bus), EnableConversationProgress: true,
			})
			preset := &Preset{ID: "shell-usage-failure", Tools: []string{"TaskCreate", "shell_exec"}, PermissionMode: tools.PermAuto}
			_, assistant, done, err := engine.RunWithPresetAndOptions(ctx, conversation.ID, "执行 Shell 后失败", conversation.ModelID, preset, RunOptions{Workspace: workspace, maxIterations: 4})
			if err != nil {
				t.Fatal(err)
			}
			result := waitAutoTaskResult(t, done)
			if result.Status != storage.StatusError || result.FailureCode != storage.RunFailureUsagePersistence || !errors.Is(result.Err, provider.ErrUsagePersistence) {
				t.Fatalf("result = %+v", result)
			}
			if requests.Load() != 2 {
				t.Fatalf("provider requests = %d", requests.Load())
			}
			runs, err := runRepo.ListByConversation(ctx, conversation.ID)
			if err != nil || len(runs) != 1 || runs[0].ID != assistant.RunID {
				t.Fatalf("runs = %+v, err = %v", runs, err)
			}
			tasks, err := taskRepo.List(ctx, conversation.ID)
			if err != nil || len(tasks) != 1 || tasks[0].State != storage.ConversationTaskReady || tasks[0].ActiveRunID != "" {
				t.Fatalf("tasks = %+v, err = %v", tasks, err)
			}
			view, err := taskRepo.GetView(ctx, conversation.ID, tasks[0].ID)
			if err != nil || len(view.Operations) != 1 || view.Operations[0].Status != tc.operation {
				t.Fatalf("shell operations = %+v, err = %v", view.Operations, err)
			}
			progress, err := engine.msgRepo.GetMessageProgress(ctx, conversation.ID, assistant.RunID, assistant.ID)
			if err != nil {
				t.Fatal(err)
			}
			var found bool
			for _, part := range progress.Parts {
				for _, call := range part.Calls {
					if call.UpstreamID == "shell-result" {
						found = true
						if !call.Started || call.State == storage.ProgressCallNotExecuted || call.Reason == storage.ProgressReasonUnavailable || call.Reason == storage.ProgressReasonRunFailed {
							t.Fatalf("shell call lost its actual result: %+v", call)
						}
					}
				}
			}
			if !found {
				t.Fatal("shell call missing from progress")
			}
		})
	}
}
