package services

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/lifecycle"
	"walle-agent/internal/provider"
	"walle-agent/internal/secret"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/workitem"
	"walle-agent/internal/workspace"

	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/zalando/go-keyring"
)

type fullAccessFixture struct {
	chat      *ChatService
	projects  *ProjectService
	runs      *storage.RunRepo
	messages  *storage.MessageRepo
	result    *RunResultService
	provider  *storage.Provider
	providers *storage.ProviderRepo
	bus       *eventbus.Bus
	workItems *storage.WorkItemRepo
	input     FullAccessInput
	workspace string
	projectID string
}

func newFullAccessFixture(t *testing.T, server http.HandlerFunc) *fullAccessFixture {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	keyring.MockInit()
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	endpoint := httptest.NewServer(server)
	t.Cleanup(endpoint.Close)
	ctx := context.Background()
	p := &storage.Provider{Name: "Mock", BaseURL: endpoint.URL + "/v1", ModelsJSON: `[{"id":"mock"}]`, Enabled: true}
	providers := storage.NewProviderRepo(db)
	if err := providers.Create(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := secret.SetProviderKey(p.ID, "fixture-test-key"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = secret.DeleteProviderKey(p.ID) })
	registry, err := provider.NewRegistry(providers)
	if err != nil {
		t.Fatal(err)
	}
	convRepo, msgRepo := storage.NewConversationRepo(db), storage.NewMessageRepo(db)
	projectRepo, planRepo, runRepo := storage.NewProjectRepo(db), storage.NewPlanRepo(db, testTaskPolicy()), storage.NewRunRepo(db, testTaskPolicy())
	manager := workspace.NewManager(projectRepo, convRepo)
	root := filepath.Join(t.TempDir(), "project")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	project, err := manager.OpenProject(ctx, root, "项目")
	if err != nil {
		t.Fatal(err)
	}
	conv := &storage.Conversation{Title: "测试会话", ModelID: agent.MakeModelRef(p.ID, "mock"), PresetID: "standard"}
	if err := manager.CreateProjectConversation(ctx, project.ID, conv); err != nil {
		t.Fatal(err)
	}
	tool, err := utils.InferTool("file_read", "fixture-only empty file tool", func(context.Context, struct{}) (string, error) { return "", nil })
	if err != nil {
		t.Fatal(err)
	}
	toolsRegistry := tools.NewRegistry()
	if err := toolsRegistry.RegisterFullAccessBuiltin(tools.Entry{Name: "file_read", Tool: tool, Effect: tools.EffectNone}); err != nil {
		t.Fatal(err)
	}
	bus, life := eventbus.New(128), lifecycle.New()
	resolver := workspace.NewResolver(convRepo, root)
	workItems, taskRepo := storage.NewWorkItemRepo(db, testTaskPolicy()), storage.NewConversationTaskRepo(db, testTaskPolicy())
	engine := agent.NewEngine(agent.EngineDeps{
		Bus: bus, Registry: registry, ConvRepo: convRepo, MsgRepo: msgRepo, RunRepo: runRepo,
		ToolReg: toolsRegistry, Approval: tools.NewApprovalManager(bus), Resolver: resolver, Lifecycle: life,
		WorkTasks: workitem.NewManager(workItems, bus), TaskRepo: taskRepo,
	})
	chat := NewChatServiceWithPlanGuard(engine, convRepo, msgRepo, resolver, planRepo, life)
	chat.autoContinueTasks = false
	projects := NewProjectService(manager, resolver, life)
	ConfigureFullAccessStorage(chat, projects, projectRepo, runRepo, bus)
	ConfigureConversationTasks(chat, taskRepo, bus, runRepo)
	t.Cleanup(func() {
		_ = StopDesktopFullAccess(chat)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		life.BeginStop(ctx)
		if err := life.Wait(ctx); err != nil {
			t.Error(err)
		}
	})
	return &fullAccessFixture{chat: chat, projects: projects, runs: runRepo, messages: msgRepo, provider: p, providers: providers, workItems: workItems,
		result:    NewRunResultService(runRepo, storage.NewRunResultRepo(db), storage.NewArtifactRepo(db), msgRepo, storage.NewTrajectoryRepo(db), planRepo, workItems, taskRepo),
		input:     FullAccessInput{ConversationID: conv.ID, Content: "请整理测试结果", ModelRef: conv.ModelID, PresetID: conv.PresetID},
		workspace: root, projectID: project.ID, bus: bus}
}

func sendMockFullAccessReply(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = fmt.Fprint(w, `data: {"id":"fixture","object":"chat.completion.chunk","model":"mock","choices":[{"index":0,"delta":{"role":"assistant","content":"完成"},"finish_reason":null}]}`+"\n\n"+
		`data: {"id":"fixture","object":"chat.completion.chunk","model":"mock","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
}

func prepareFullAccess(t *testing.T, f *fullAccessFixture) *FullAccessPreviewDTO {
	t.Helper()
	preview, err := f.chat.PrepareFullAccess(f.input)
	if err != nil {
		t.Fatal(err)
	}
	return preview
}

func waitFullAccessEvent(t *testing.T, ch <-chan any, runID, state string) events.FullAccessChangedPayload {
	t.Helper()
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case raw := <-ch:
			event, ok := raw.(events.StreamEvent)
			if !ok || event.RunID != runID || event.Type != events.EventFullAccessChanged {
				continue
			}
			payload := event.Payload.(events.FullAccessChangedPayload)
			if payload.State == state {
				return payload
			}
		case <-timeout.C:
			t.Fatalf("run %s did not emit %s", runID, state)
		}
	}
}

func TestFullAccessDesktopOnlyCancelAndExactReplay(t *testing.T) {
	var requests atomic.Int32
	f := newFullAccessFixture(t, func(w http.ResponseWriter, req *http.Request) {
		requests.Add(1)
		sendMockFullAccessReply(w, req)
	})
	if f.chat.FullAccessAvailable() {
		t.Fatal("headless route received desktop authority")
	}
	if _, err := f.chat.PrepareFullAccess(f.input); !errors.Is(err, errFullAccessUnavailable) {
		t.Fatalf("headless prepare = %v", err)
	}
	channel, unsubscribe := f.bus.Subscribe("chat:event")
	defer unsubscribe()
	EnableDesktopFullAccess(f.chat, func(context.Context, FullAccessPreviewDTO, string) bool { return false })
	denied := prepareFullAccess(t, f)
	if send, err := f.chat.ConfirmFullAccess(denied.ID); send != nil || err != nil {
		t.Fatalf("native cancel = %+v, %v", send, err)
	}
	if _, err := f.chat.ConfirmFullAccess(denied.ID); !errors.Is(err, errFullAccessPreparation) {
		t.Fatalf("replay of cancelled native confirmation = %v", err)
	}
	var confirmations int
	EnableDesktopFullAccess(f.chat, func(_ context.Context, preview FullAccessPreviewDTO, prompt string) bool {
		confirmations++
		if prompt != f.input.Content || preview.ProjectID != f.projectID || !strings.HasSuffix(preview.Endpoint, "/v1") || len(preview.Tools) != 1 || preview.Tools[0] != "file_read" {
			t.Fatalf("wrong native preview %+v", preview)
		}
		runs, err := f.runs.ListByConversation(context.Background(), f.input.ConversationID)
		if err != nil || len(runs) != 0 || requests.Load() != 0 {
			t.Fatalf("Run or model request before native acceptance: %+v, %v", runs, err)
		}
		return true
	})
	preview := prepareFullAccess(t, f)
	first, err := f.chat.ConfirmFullAccess(preview.ID)
	if err != nil || first == nil {
		t.Fatalf("accepted confirmation = %+v, %v", first, err)
	}
	done := waitFullAccessEvent(t, channel, first.RunID, "ended")
	if done.Outcome != "checked" || done.ProjectID != f.projectID {
		t.Fatalf("unexpected final event: %+v", done)
	}
	replayed, err := f.chat.ConfirmFullAccess(preview.ID)
	if err != nil || replayed == nil || *first != *replayed || confirmations != 1 || requests.Load() != 1 {
		t.Fatalf("replay = %+v, %v, confirmations %d, requests %d", replayed, err, confirmations, requests.Load())
	}
	result, err := f.result.GetRunDetail(f.input.ConversationID, first.RunID)
	if err != nil || result.FullAccess == nil || result.FullAccess.State != "ended" || result.FullAccess.Revision != 2 {
		t.Fatalf("durable receipt = %+v, %v", result, err)
	}
	if _, err := f.result.GetRunDetail("different-conversation", first.RunID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("unrelated conversation read receipt: %v", err)
	}
}

func TestFullAccessRejectsDirectoryAndEndpointDriftDuringConfirmation(t *testing.T) {
	var requests atomic.Int32
	f := newFullAccessFixture(t, func(w http.ResponseWriter, req *http.Request) {
		requests.Add(1)
		sendMockFullAccessReply(w, req)
	})
	EnableDesktopFullAccess(f.chat, func(context.Context, FullAccessPreviewDTO, string) bool {
		if err := os.Rename(f.workspace, f.workspace+"-old"); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(f.workspace, 0o755); err != nil {
			t.Fatal(err)
		}
		return true
	})
	first := prepareFullAccess(t, f)
	if send, err := f.chat.ConfirmFullAccess(first.ID); send != nil || err == nil {
		t.Fatalf("replaced directory = %+v, %v", send, err)
	}
	EnableDesktopFullAccess(f.chat, func(ctx context.Context, _ FullAccessPreviewDTO, _ string) bool {
		f.provider.BaseURL += "/changed"
		if err := f.providers.Update(ctx, f.provider); err != nil {
			t.Fatal(err)
		}
		return true
	})
	second := prepareFullAccess(t, f)
	if send, err := f.chat.ConfirmFullAccess(second.ID); send != nil || err == nil {
		t.Fatalf("changed provider = %+v, %v", send, err)
	}
	runs, err := f.runs.ListByConversation(context.Background(), f.input.ConversationID)
	if err != nil || len(runs) != 0 || requests.Load() != 0 {
		t.Fatalf("stale confirmation admitted Run or request: %+v, %v, requests %d", runs, err, requests.Load())
	}
}

func TestFullAccessProjectCloseCancelsRequestAndPersistsRevocation(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan struct{})
	f := newFullAccessFixture(t, func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, ": waiting\n\n")
		w.(http.Flusher).Flush()
		close(started)
		<-req.Context().Done()
		close(stopped)
	})
	EnableDesktopFullAccess(f.chat, func(context.Context, FullAccessPreviewDTO, string) bool { return true })
	channel, unsubscribe := f.bus.Subscribe("chat:event")
	defer unsubscribe()
	send, err := f.chat.ConfirmFullAccess(prepareFullAccess(t, f).ID)
	if err != nil || send == nil {
		t.Fatalf("confirmed run = %+v, %v", send, err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("model did not receive the confirmed Run")
	}
	if active := f.chat.ListActiveFullAccess(f.input.ConversationID); len(active) != 1 || active[0].RunID != send.RunID {
		t.Fatalf("wrong active grant %+v", active)
	}
	if err := f.projects.CloseProject(f.projectID); err != nil {
		t.Fatal(err)
	}
	revoked := waitFullAccessEvent(t, channel, send.RunID, "revoked")
	ended := waitFullAccessEvent(t, channel, send.RunID, "ended")
	if revoked.Reason != "project_closed" || ended.Outcome != "needs_review" {
		t.Fatalf("unexpected events: %+v, %+v", revoked, ended)
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("model HTTP request stayed alive after project closed")
	}
	result, err := f.result.GetRunDetail(f.input.ConversationID, send.RunID)
	if err != nil || result.FullAccess == nil || result.FullAccess.State != "revoked" || result.FullAccess.FinishedAt == nil || result.FullAccess.RevokedAt == nil {
		t.Fatalf("durable revocation = %+v, %v", result, err)
	}
	if _, err := f.chat.PrepareFullAccess(f.input); err == nil {
		t.Fatal("closed project granted another confirmation")
	}
}
