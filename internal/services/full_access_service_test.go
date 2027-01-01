package services

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
	db        *storage.DB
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
	conv, err := manager.CreateProjectConversation(ctx, project.ID, &storage.Conversation{Title: "测试会话", ModelID: agent.MakeModelRef(p.ID, "mock"), PresetID: "standard"})
	if err != nil {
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
		UsageRepo: storage.NewUsageRepo(db),
		ToolReg:   toolsRegistry, Approval: tools.NewApprovalManager(bus), Resolver: resolver, Lifecycle: life,
		WorkTasks: workitem.NewManager(workItems, bus), TaskRepo: taskRepo,
	})
	chat := NewChatServiceWithPlanGuard(engine, convRepo, msgRepo, resolver, planRepo, life)
	ConfigureDesktopChatRunner(chat, agent.NewDesktopChatRunner(engine))
	projects := NewProjectService(manager, resolver, life)
	ConfigureFullAccessStorage(chat, projects, projectRepo, runRepo, bus)
	shellProbe := func() (reasonCode, message string, retryable bool, err error) { return "", "", false, nil }
	if err := ConfigureFullAccessShellProbe(chat, shellProbe); err != nil {
		t.Fatal(err)
	}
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
	return &fullAccessFixture{db: db, chat: chat, projects: projects, runs: runRepo, messages: msgRepo, provider: p, providers: providers, workItems: workItems,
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

func TestFullAccessAvailabilityReportsReasonAndRecovers(t *testing.T) {
	chat := &ChatService{fullAccess: &fullAccessState{}}
	calls := 0
	if err := ConfigureFullAccessShellProbe(chat, func() (reasonCode, message string, retryable bool, err error) {
		calls++
		if calls <= 2 {
			return "shell_start_failed", "完全访问暂不可用，请稍后重试", true, errors.New("temporary")
		}
		return "", "", false, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := EnableDesktopFullAccess(chat, func(context.Context, FullAccessPreviewDTO, string) bool { return true }); err != nil {
		t.Fatal(err)
	}

	first := chat.GetFullAccessAvailability()
	if first.Available || first.ReasonCode != "shell_start_failed" || first.Message != "完全访问暂不可用，请稍后重试" || !first.Retryable {
		t.Fatalf("first availability = %+v", first)
	}
	if chat.FullAccessAvailable() {
		t.Fatal("failed shell probe enabled full access")
	}
	second := chat.GetFullAccessAvailability()
	if !second.Available || second.ReasonCode != "" || calls != 3 {
		t.Fatalf("recovered availability = %+v, calls=%d", second, calls)
	}
}

func TestFullAccessAvailabilityRequiresBoundaryProbe(t *testing.T) {
	chat := &ChatService{fullAccess: &fullAccessState{}}
	if err := EnableDesktopFullAccess(chat, func(context.Context, FullAccessPreviewDTO, string) bool { return true }); err == nil {
		t.Fatal("desktop route enabled without a shell boundary probe")
	}
	status := chat.GetFullAccessAvailability()
	if status.Available || status.ReasonCode != "shell_probe_unbound" {
		t.Fatalf("availability = %+v", status)
	}
}

func TestFullAccessAvailabilityStopsProbingAfterShutdown(t *testing.T) {
	chat := &ChatService{fullAccess: &fullAccessState{}}
	probeCalls := 0
	if err := ConfigureFullAccessShellProbe(chat, func() (reasonCode, message string, retryable bool, err error) {
		probeCalls++
		return "", "", false, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := EnableDesktopFullAccess(chat, func(context.Context, FullAccessPreviewDTO, string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if err := StopDesktopFullAccess(chat); err != nil {
		t.Fatal(err)
	}
	status := chat.GetFullAccessAvailability()
	if status.Available || status.ReasonCode != "shutting_down" || status.Retryable || probeCalls != 0 {
		t.Fatalf("shutdown availability = %+v, probeCalls=%d", status, probeCalls)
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
	accept := false
	confirmations := 0
	if err := EnableDesktopFullAccess(f.chat, func(_ context.Context, preview FullAccessPreviewDTO, prompt string) bool {
		if !accept {
			return false
		}
		confirmations++
		if prompt != f.input.Content || preview.ProjectID != f.projectID || !strings.HasSuffix(preview.Endpoint, "/v1") || len(preview.Tools) != 1 || preview.Tools[0] != "file_read" {
			t.Fatalf("wrong native preview %+v", preview)
		}
		runs, err := f.runs.ListByConversation(context.Background(), f.input.ConversationID)
		if err != nil || len(runs) != 0 || requests.Load() != 0 {
			t.Fatalf("Run or model request before native acceptance: %+v, %v", runs, err)
		}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	denied := prepareFullAccess(t, f)
	if send, err := f.chat.ConfirmFullAccess(denied.ID); send != nil || err != nil {
		t.Fatalf("native cancel = %+v, %v", send, err)
	}
	if _, err := f.chat.ConfirmFullAccess(denied.ID); !errors.Is(err, errFullAccessPreparation) {
		t.Fatalf("replay of cancelled native confirmation = %v", err)
	}
	accept = true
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

func TestFullAccessAcceptsAttachmentsForInitialAndSessionRequests(t *testing.T) {
	var mu sync.Mutex
	var requests [][]byte
	f := newFullAccessFixture(t, func(w http.ResponseWriter, req *http.Request) {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			http.Error(w, "read request", http.StatusBadRequest)
			return
		}
		mu.Lock()
		requests = append(requests, body)
		mu.Unlock()
		sendMockFullAccessReply(w, req)
	})
	if err := EnableDesktopFullAccess(f.chat, func(_ context.Context, _ FullAccessPreviewDTO, prompt string) bool {
		if prompt != "（仅附件）" {
			t.Fatalf("attachment-only confirmation prompt = %q", prompt)
		}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if err := EnableDesktopFullAccessSessions(f.chat); err != nil {
		t.Fatal(err)
	}
	channel, unsubscribe := f.bus.Subscribe("chat:event")
	defer unsubscribe()
	stageText := func(name, content string) string {
		t.Helper()
		info, err := f.chat.StageAttachment(f.input.ConversationID, name, base64.StdEncoding.EncodeToString([]byte(content)))
		if err != nil {
			t.Fatal(err)
		}
		return info.ID
	}
	requestBody := func(index int) string {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		if len(requests) <= index {
			t.Fatalf("missing model request %d", index)
		}
		return string(requests[index])
	}

	firstAttachment := stageText("first.txt", "FULL_ACCESS_FIRST_ATTACHMENT")
	input := f.input
	input.Content = ""
	input.AttachmentIDs = []string{firstAttachment}
	preview, err := f.chat.PrepareFullAccess(input)
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Attachments) != 1 || preview.Attachments[0].ID != firstAttachment {
		t.Fatalf("confirmation attachments = %+v", preview.Attachments)
	}
	first, err := f.chat.ConfirmFullAccess(preview.ID)
	if err != nil || first == nil {
		t.Fatalf("attachment-only confirmation = %+v, %v", first, err)
	}
	waitFullAccessEvent(t, channel, first.RunID, "ended")
	if body := requestBody(0); !strings.Contains(body, "FULL_ACCESS_FIRST_ATTACHMENT") {
		t.Fatalf("initial full-access request missing attachment: %s", body)
	}
	rows, err := f.chat.ListMessages(f.input.ConversationID)
	if err != nil || len(rows) != 2 || len(rows[0].Attachments) != 1 || rows[0].Attachments[0].ID != firstAttachment {
		t.Fatalf("attachment-only message = %+v, %v", rows, err)
	}
	receipt, err := f.runs.GetFullAccess(context.Background(), f.input.ConversationID, first.RunID)
	if err != nil || !strings.Contains(receipt.SnapshotJSON, firstAttachment) || !strings.Contains(receipt.SnapshotJSON, `"attachmentRefs"`) || !strings.Contains(receipt.SnapshotJSON, `"source":"new"`) {
		t.Fatalf("confirmation receipt did not bind final attachments: %+v, %v", receipt, err)
	}

	sessions, err := f.chat.ListFullAccessSessions(f.input.ConversationID)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions = %+v, %v", sessions, err)
	}
	secondAttachment := stageText("second.md", "FULL_ACCESS_SECOND_ATTACHMENT")
	secondInput := FullAccessSessionInput{
		ConversationID: f.input.ConversationID, SessionID: sessions[0].ID, RequestID: "attachment-session-send",
		Content: "继续", ModelRef: f.input.ModelRef, PresetID: f.input.PresetID, AttachmentIDs: []string{secondAttachment},
	}
	second, err := f.chat.SendWithFullAccessSession(secondInput)
	if err != nil || second == nil {
		t.Fatalf("session attachment send = %+v, %v", second, err)
	}
	waitFullAccessEvent(t, channel, second.RunID, "ended")
	if body := requestBody(1); !strings.Contains(body, "FULL_ACCESS_SECOND_ATTACHMENT") {
		t.Fatalf("session full-access request missing attachment: %s", body)
	}
	replayed, err := f.chat.SendWithFullAccessSession(secondInput)
	if err != nil || replayed == nil || replayed.RunID != second.RunID || replayed.UserMessageID != second.UserMessageID || replayed.AssistantMessageID != second.AssistantMessageID || !replayed.replayed {
		t.Fatalf("session attachment replay = %+v, %v", replayed, err)
	}
	conflict := secondInput
	conflict.AttachmentIDs = []string{firstAttachment}
	if _, err := f.chat.SendWithFullAccessSession(conflict); err == nil {
		t.Fatal("request ID replay accepted different attachments")
	}
	runs, err := f.runs.ListByConversation(context.Background(), f.input.ConversationID)
	if err != nil || len(runs) != 2 {
		t.Fatalf("full-access attachment runs = %d, %v", len(runs), err)
	}
	mu.Lock()
	requestCount := len(requests)
	mu.Unlock()
	if requestCount != 2 {
		t.Fatalf("attachment replay dispatched another model request: %d", requestCount)
	}
}

func TestFullAccessRejectsForeignAttachmentBeforeModel(t *testing.T) {
	var requests atomic.Int32
	f := newFullAccessFixture(t, func(w http.ResponseWriter, req *http.Request) {
		requests.Add(1)
		sendMockFullAccessReply(w, req)
	})
	if err := EnableDesktopFullAccess(f.chat, func(context.Context, FullAccessPreviewDTO, string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if err := EnableDesktopFullAccessSessions(f.chat); err != nil {
		t.Fatal(err)
	}
	other, err := f.chat.CreateConversation(f.input.ModelRef, f.input.PresetID)
	if err != nil {
		t.Fatal(err)
	}
	attachment, err := f.chat.StageAttachment(other.ID, "foreign.txt", base64.StdEncoding.EncodeToString([]byte("FOREIGN_ATTACHMENT")))
	if err != nil {
		t.Fatal(err)
	}
	input := f.input
	input.AttachmentIDs = []string{attachment.ID}
	if _, err := f.chat.PrepareFullAccess(input); err == nil {
		t.Fatal("full access preparation accepted an attachment from another conversation")
	}
	runs, err := f.runs.ListByConversation(context.Background(), f.input.ConversationID)
	if err != nil || len(runs) != 0 || requests.Load() != 0 {
		t.Fatalf("foreign attachment created work: runs=%+v requests=%d err=%v", runs, requests.Load(), err)
	}
}

func TestFullAccessRejectsDirectoryAndEndpointDriftDuringConfirmation(t *testing.T) {
	t.Run("directory identity drift", func(t *testing.T) {
		var requests atomic.Int32
		f := newFullAccessFixture(t, func(w http.ResponseWriter, req *http.Request) {
			requests.Add(1)
			sendMockFullAccessReply(w, req)
		})
		if err := EnableDesktopFullAccess(f.chat, func(ctx context.Context, _ FullAccessPreviewDTO, _ string) bool {
			if err := os.Rename(f.workspace, f.workspace+"-old"); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(f.workspace, 0o755); err != nil {
				t.Fatal(err)
			}
			return true
		}); err != nil {
			t.Fatal(err)
		}
		first := prepareFullAccess(t, f)
		if send, err := f.chat.ConfirmFullAccess(first.ID); send != nil || err == nil {
			t.Fatalf("replaced directory = %+v, %v", send, err)
		}
		runs, err := f.runs.ListByConversation(context.Background(), f.input.ConversationID)
		if err != nil || len(runs) != 0 || requests.Load() != 0 {
			t.Fatalf("stale confirmation admitted Run or request: %+v, %v, requests %d", runs, err, requests.Load())
		}
	})

	t.Run("endpoint drift", func(t *testing.T) {
		var requests atomic.Int32
		f := newFullAccessFixture(t, func(w http.ResponseWriter, req *http.Request) {
			requests.Add(1)
			sendMockFullAccessReply(w, req)
		})
		if err := EnableDesktopFullAccess(f.chat, func(ctx context.Context, _ FullAccessPreviewDTO, _ string) bool {
			f.provider.BaseURL += "/changed"
			if err := f.providers.Update(ctx, f.provider); err != nil {
				t.Fatal(err)
			}
			return true
		}); err != nil {
			t.Fatal(err)
		}
		first := prepareFullAccess(t, f)
		if send, err := f.chat.ConfirmFullAccess(first.ID); send != nil || err == nil {
			t.Fatalf("changed provider = %+v, %v", send, err)
		}
		runs, err := f.runs.ListByConversation(context.Background(), f.input.ConversationID)
		if err != nil || len(runs) != 0 || requests.Load() != 0 {
			t.Fatalf("stale confirmation admitted Run or request: %+v, %v, requests %d", runs, err, requests.Load())
		}
	})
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

func TestFullAccessSessionReuseReplayAndRevoke(t *testing.T) {
	var requests atomic.Int32
	f := newFullAccessFixture(t, func(w http.ResponseWriter, req *http.Request) {
		requests.Add(1)
		sendMockFullAccessReply(w, req)
	})
	if err := EnableDesktopFullAccess(f.chat, func(context.Context, FullAccessPreviewDTO, string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if err := EnableDesktopFullAccessSessions(f.chat); err != nil {
		t.Fatal(err)
	}
	channel, unsubscribe := f.bus.Subscribe("chat:event")
	defer unsubscribe()
	preview := prepareFullAccess(t, f)
	if !preview.SessionReuse {
		t.Fatal("session confirmation did not advertise session reuse")
	}
	first, err := f.chat.ConfirmFullAccess(preview.ID)
	if err != nil || first == nil {
		t.Fatalf("first session confirmation = %+v, %v", first, err)
	}
	waitFullAccessEvent(t, channel, first.RunID, "ended")
	sessions, err := f.chat.ListFullAccessSessions(f.input.ConversationID)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("active sessions = %+v, %v", sessions, err)
	}
	sessionID := sessions[0].ID
	secondInput := FullAccessSessionInput{ConversationID: f.input.ConversationID, SessionID: sessionID,
		RequestID: "second-send", Content: "继续整理", ModelRef: f.input.ModelRef, PresetID: f.input.PresetID}
	second, err := f.chat.SendWithFullAccessSession(secondInput)
	if err != nil || second == nil {
		t.Fatalf("session send = %+v, %v", second, err)
	}
	waitFullAccessEvent(t, channel, second.RunID, "ended")
	replayed, err := f.chat.SendWithFullAccessSession(secondInput)
	if err != nil || replayed == nil || replayed.RunID != second.RunID || replayed.UserMessageID != second.UserMessageID || replayed.AssistantMessageID != second.AssistantMessageID || !replayed.replayed || requests.Load() != 2 {
		t.Fatalf("session replay = %+v, %v, requests %d", replayed, err, requests.Load())
	}
	conflict := secondInput
	conflict.Content = "同一请求 ID 的不同内容"
	if _, err := f.chat.SendWithFullAccessSession(conflict); err == nil {
		t.Fatal("request ID replay accepted a different payload")
	}
	runs, err := f.runs.ListByConversation(context.Background(), f.input.ConversationID)
	if err != nil || len(runs) != 2 {
		t.Fatalf("session runs = %d, %v", len(runs), err)
	}
	for _, run := range runs {
		receipt, err := f.runs.GetFullAccess(context.Background(), f.input.ConversationID, run.ID)
		if err != nil || receipt.SessionID != sessionID || receipt.ExpiresAt != nil {
			t.Fatalf("session receipt = %+v, %v", receipt, err)
		}
	}
	if err := f.chat.RevokeFullAccessSession(f.input.ConversationID, sessionID); err != nil {
		t.Fatal(err)
	}
	if sessions, err := f.chat.ListFullAccessSessions(f.input.ConversationID); err != nil || len(sessions) != 0 {
		t.Fatalf("revoked sessions = %+v, %v", sessions, err)
	}
	if _, err := f.chat.SendWithFullAccessSession(secondInput); !errors.Is(err, errFullAccessSession) {
		t.Fatalf("send after revocation = %v", err)
	}
}

func TestFullAccessSessionRejectsScopeDriftAndRepeatedBinding(t *testing.T) {
	f := newFullAccessFixture(t, func(w http.ResponseWriter, _ *http.Request) { sendMockFullAccessReply(w, nil) })
	if err := EnableDesktopFullAccess(f.chat, func(context.Context, FullAccessPreviewDTO, string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if err := EnableDesktopFullAccess(f.chat, func(context.Context, FullAccessPreviewDTO, string) bool { return true }); err == nil {
		t.Fatal("desktop confirmation callback was rebound")
	}
	if err := EnableDesktopFullAccessSessions(f.chat); err != nil {
		t.Fatal(err)
	}
	channel, unsubscribe := f.bus.Subscribe("chat:event")
	defer unsubscribe()
	preview := prepareFullAccess(t, f)
	first, err := f.chat.ConfirmFullAccess(preview.ID)
	if err != nil {
		t.Fatal(err)
	}
	waitFullAccessEvent(t, channel, first.RunID, "ended")
	sessions, err := f.chat.ListFullAccessSessions(f.input.ConversationID)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions = %+v, %v", sessions, err)
	}
	if err := os.WriteFile(filepath.Join(f.workspace, "AGENTS.md"), []byte("changed trusted instructions"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = f.chat.SendWithFullAccessSession(FullAccessSessionInput{ConversationID: f.input.ConversationID,
		SessionID: sessions[0].ID, RequestID: "after-drift", Content: "继续", ModelRef: f.input.ModelRef, PresetID: f.input.PresetID})
	if !errors.Is(err, errFullAccessSession) {
		t.Fatalf("scope drift send = %v", err)
	}
}

func TestFullAccessSessionRevokeCancelsActiveRun(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan struct{})
	f := newFullAccessFixture(t, func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, ": waiting\n\n")
		w.(http.Flusher).Flush()
		close(started)
		<-req.Context().Done()
		close(stopped)
	})
	if err := EnableDesktopFullAccess(f.chat, func(context.Context, FullAccessPreviewDTO, string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if err := EnableDesktopFullAccessSessions(f.chat); err != nil {
		t.Fatal(err)
	}
	channel, unsubscribe := f.bus.Subscribe("chat:event")
	defer unsubscribe()
	first, err := f.chat.ConfirmFullAccess(prepareFullAccess(t, f).ID)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("session model request did not start")
	}
	sessions, err := f.chat.ListFullAccessSessions(f.input.ConversationID)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions = %+v, %v", sessions, err)
	}
	if err := f.chat.RevokeFullAccessSession(f.input.ConversationID, sessions[0].ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("session revocation did not cancel the model request")
	}
	waitFullAccessEvent(t, channel, first.RunID, "ended")
	stored, err := f.runs.GetFullAccessSession(context.Background(), f.input.ConversationID, sessions[0].ID)
	if err != nil || stored.State != "revoked" || stored.FinishedAt == nil || stored.Reason != "user_revoked" {
		t.Fatalf("revoked session receipt = %+v, %v", stored, err)
	}
}

func TestFullAccessSessionRejectsIdleInstructionDriftBeforeDispatch(t *testing.T) {
	var requests atomic.Int32
	f := newFullAccessFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		sendMockFullAccessReply(w, nil)
	})
	if err := EnableDesktopFullAccess(f.chat, func(context.Context, FullAccessPreviewDTO, string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if err := EnableDesktopFullAccessSessions(f.chat); err != nil {
		t.Fatal(err)
	}
	channel, unsubscribe := f.bus.Subscribe("chat:event")
	defer unsubscribe()
	first, err := f.chat.ConfirmFullAccess(prepareFullAccess(t, f).ID)
	if err != nil {
		t.Fatal(err)
	}
	waitFullAccessEvent(t, channel, first.RunID, "ended")
	sessions, err := f.chat.ListFullAccessSessions(f.input.ConversationID)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions = %+v, %v", sessions, err)
	}
	sessionID := sessions[0].ID
	if err := os.WriteFile(filepath.Join(f.workspace, "AGENTS.md"), []byte("changed trusted instructions"), 0o644); err != nil {
		t.Fatal(err)
	}
	if sessions, err := f.chat.ListFullAccessSessions(f.input.ConversationID); err != nil || len(sessions) != 1 {
		t.Fatalf("idle authorization should remain until the next admission check: sessions=%+v err=%v", sessions, err)
	}
	if _, err := f.chat.SendWithFullAccessSession(FullAccessSessionInput{
		ConversationID: f.input.ConversationID, SessionID: sessionID,
		RequestID: "after-idle-drift", Content: "继续", ModelRef: f.input.ModelRef, PresetID: f.input.PresetID,
	}); !errors.Is(err, errFullAccessSession) {
		t.Fatalf("send after idle drift = %v", err)
	}
	if sessions, err := f.chat.ListFullAccessSessions(f.input.ConversationID); err != nil || len(sessions) != 0 {
		t.Fatalf("drifted session was not revoked: sessions=%+v err=%v", sessions, err)
	}
	if requests.Load() != 1 {
		t.Fatalf("idle drift allowed another model request: %d", requests.Load())
	}
}

func TestFullAccessSessionRecheckRecordsSystemScopeChange(t *testing.T) {
	f := newFullAccessFixture(t, func(w http.ResponseWriter, _ *http.Request) { sendMockFullAccessReply(w, nil) })
	if err := EnableDesktopFullAccess(f.chat, func(context.Context, FullAccessPreviewDTO, string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if err := EnableDesktopFullAccessSessions(f.chat); err != nil {
		t.Fatal(err)
	}
	channel, unsubscribe := f.bus.Subscribe("chat:event")
	defer unsubscribe()
	first, err := f.chat.ConfirmFullAccess(prepareFullAccess(t, f).ID)
	if err != nil {
		t.Fatal(err)
	}
	waitFullAccessEvent(t, channel, first.RunID, "ended")
	sessions, err := f.chat.ListFullAccessSessions(f.input.ConversationID)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions = %+v, %v", sessions, err)
	}
	if err := os.WriteFile(filepath.Join(f.workspace, "AGENTS.md"), []byte("changed trusted instructions"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.chat.RecheckFullAccessSessions()
	stored, err := f.runs.GetFullAccessSession(context.Background(), f.input.ConversationID, sessions[0].ID)
	if err != nil || stored.State != "revoked" || stored.Reason != "scope_changed" {
		t.Fatalf("system scope change receipt = %+v, %v", stored, err)
	}
	if sessions, err := f.chat.ListFullAccessSessions(f.input.ConversationID); err != nil || len(sessions) != 0 {
		t.Fatalf("sessions after system scope change = %+v, %v", sessions, err)
	}
}

func TestFullAccessSessionCannotCrossConversation(t *testing.T) {
	var requests atomic.Int32
	f := newFullAccessFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		sendMockFullAccessReply(w, nil)
	})
	if err := EnableDesktopFullAccess(f.chat, func(context.Context, FullAccessPreviewDTO, string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if err := EnableDesktopFullAccessSessions(f.chat); err != nil {
		t.Fatal(err)
	}
	channel, unsubscribe := f.bus.Subscribe("chat:event")
	defer unsubscribe()
	first, err := f.chat.ConfirmFullAccess(prepareFullAccess(t, f).ID)
	if err != nil {
		t.Fatal(err)
	}
	waitFullAccessEvent(t, channel, first.RunID, "ended")
	sessions, err := f.chat.ListFullAccessSessions(f.input.ConversationID)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions = %+v, %v", sessions, err)
	}
	if _, err := f.chat.SendWithFullAccessSession(FullAccessSessionInput{
		ConversationID: "different-conversation", SessionID: sessions[0].ID,
		RequestID: "cross-conversation", Content: "继续", ModelRef: f.input.ModelRef, PresetID: f.input.PresetID,
	}); !errors.Is(err, errFullAccessSession) {
		t.Fatalf("cross-conversation send = %v", err)
	}
	runs, err := f.runs.ListByConversation(context.Background(), f.input.ConversationID)
	if err != nil || len(runs) != 1 || requests.Load() != 1 {
		t.Fatalf("cross-conversation attempt created work: runs=%+v requests=%d err=%v", runs, requests.Load(), err)
	}
}

func TestFullAccessRejectsToolFreePreset(t *testing.T) {
	fixture := newFullAccessFixture(t, sendMockFullAccessReply)
	if err := EnableDesktopFullAccess(fixture.chat, func(context.Context, FullAccessPreviewDTO, string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if err := fixture.chat.convRepo.SetPreset(context.Background(), fixture.input.ConversationID, "chat"); err != nil {
		t.Fatal(err)
	}
	input := fixture.input
	input.PresetID = "chat"
	if _, err := fixture.chat.PrepareFullAccess(input); err == nil || !strings.Contains(err.Error(), "不支持完全访问") {
		t.Fatalf("PrepareFullAccess error = %v, want tool-free rejection", err)
	}
}

func TestFullAccessSessionValidationDoesNotBlockAvailability(t *testing.T) {
	var requests atomic.Int32
	f := newFullAccessFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		sendMockFullAccessReply(w, nil)
	})
	if err := EnableDesktopFullAccess(f.chat, func(context.Context, FullAccessPreviewDTO, string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if err := EnableDesktopFullAccessSessions(f.chat); err != nil {
		t.Fatal(err)
	}
	channel, unsubscribe := f.bus.Subscribe("chat:event")
	defer unsubscribe()
	first, err := f.chat.ConfirmFullAccess(prepareFullAccess(t, f).ID)
	if err != nil {
		t.Fatal(err)
	}
	waitFullAccessEvent(t, channel, first.RunID, "ended")
	sessions, err := f.chat.ListFullAccessSessions(f.input.ConversationID)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions = %+v, %v", sessions, err)
	}

	started := make(chan struct{})
	release := make(chan struct{})
	var startedOnce, releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	f.chat.fullAccess.validateScope = func(ctx context.Context, _ *agent.FullAccessScope) error {
		startedOnce.Do(func() { close(started) })
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	type sendOutcome struct {
		result *SendResult
		err    error
	}
	sendDone := make(chan sendOutcome, 1)
	go func() {
		result, sendErr := f.chat.SendWithFullAccessSession(FullAccessSessionInput{
			ConversationID: f.input.ConversationID, SessionID: sessions[0].ID,
			RequestID: "slow-session-validation", Content: "继续", ModelRef: f.input.ModelRef, PresetID: f.input.PresetID,
		})
		sendDone <- sendOutcome{result: result, err: sendErr}
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("session validation did not start")
	}

	availabilityDone := make(chan FullAccessAvailabilityDTO, 1)
	go func() { availabilityDone <- f.chat.GetFullAccessAvailability() }()
	select {
	case status := <-availabilityDone:
		if !status.Available {
			t.Fatalf("availability during session validation = %+v", status)
		}
	case <-time.After(2 * time.Second):
		t.Error("session validation held the global full-access lock and blocked availability")
	}
	unblock()
	outcome := <-sendDone
	if outcome.err != nil || outcome.result == nil {
		t.Fatalf("session send after validation = %+v, %v", outcome.result, outcome.err)
	}
	waitFullAccessEvent(t, channel, outcome.result.RunID, "ended")
}

func TestFullAccessSessionValidationRejectsRevocationDuringCheck(t *testing.T) {
	f := newFullAccessFixture(t, sendMockFullAccessReply)
	if err := EnableDesktopFullAccess(f.chat, func(context.Context, FullAccessPreviewDTO, string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if err := EnableDesktopFullAccessSessions(f.chat); err != nil {
		t.Fatal(err)
	}
	channel, unsubscribe := f.bus.Subscribe("chat:event")
	defer unsubscribe()
	first, err := f.chat.ConfirmFullAccess(prepareFullAccess(t, f).ID)
	if err != nil {
		t.Fatal(err)
	}
	waitFullAccessEvent(t, channel, first.RunID, "ended")
	sessions, err := f.chat.ListFullAccessSessions(f.input.ConversationID)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions = %+v, %v", sessions, err)
	}

	started := make(chan struct{})
	release := make(chan struct{})
	var startedOnce, releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	f.chat.fullAccess.validateScope = func(ctx context.Context, _ *agent.FullAccessScope) error {
		startedOnce.Do(func() { close(started) })
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	validationDone := make(chan error, 1)
	go func() {
		validationDone <- f.chat.validateFullAccessSessionContextMode(context.Background(), sessions[0].ID,
			f.chat.fullAccess.sessions[sessions[0].ID].scopeDigest, sessions[0].Revision, false)
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("session validation did not start")
	}
	if err := f.chat.RevokeFullAccessSession(f.input.ConversationID, sessions[0].ID); err != nil {
		t.Fatalf("revoke during validation = %v", err)
	}
	unblock()
	if err := <-validationDone; !errors.Is(err, errFullAccessSession) {
		t.Fatalf("validation after concurrent revocation = %v", err)
	}
}

func enableFullAccessSessionsForTest(t *testing.T, f *fullAccessFixture) <-chan any {
	t.Helper()
	if err := EnableDesktopFullAccess(f.chat, func(context.Context, FullAccessPreviewDTO, string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if err := EnableDesktopFullAccessSessions(f.chat); err != nil {
		t.Fatal(err)
	}
	channel, unsubscribe := f.bus.Subscribe("chat:event")
	t.Cleanup(unsubscribe)
	return channel
}

func createFullAccessSessionForTest(t *testing.T, f *fullAccessFixture, channel <-chan any, input FullAccessInput) FullAccessSessionDTO {
	t.Helper()
	preview, err := f.chat.PrepareFullAccess(input)
	if err != nil {
		t.Fatal(err)
	}
	result, err := f.chat.ConfirmFullAccess(preview.ID)
	if err != nil || result == nil {
		t.Fatalf("ConfirmFullAccess = %+v, %v", result, err)
	}
	waitFullAccessEvent(t, channel, result.RunID, "ended")
	sessions, err := f.chat.ListFullAccessSessions(input.ConversationID)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions for %s = %+v, %v", input.ConversationID, sessions, err)
	}
	return sessions[0]
}

func secondFullAccessConversationForTest(t *testing.T, f *fullAccessFixture) FullAccessInput {
	t.Helper()
	conversation, err := f.projects.CreateProjectConversation(f.projectID, f.input.ModelRef, f.input.PresetID)
	if err != nil {
		t.Fatal(err)
	}
	input := f.input
	input.ConversationID = conversation.ID
	input.Content = "第二个会话"
	return input
}

func TestFullAccessSessionValidationDoesNotSerializeOtherConversations(t *testing.T) {
	f := newFullAccessFixture(t, sendMockFullAccessReply)
	channel := enableFullAccessSessionsForTest(t, f)
	first := createFullAccessSessionForTest(t, f, channel, f.input)
	secondInput := secondFullAccessConversationForTest(t, f)
	second := createFullAccessSessionForTest(t, f, channel, secondInput)

	started := make(chan struct{}, 2)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	f.chat.fullAccess.validateScope = func(ctx context.Context, _ *agent.FullAccessScope) error {
		started <- struct{}{}
		select {
		case <-release:
			return errors.New("fixture validation complete")
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	type sendOutcome struct {
		err error
	}
	sendDone := make(chan sendOutcome, 2)
	go func() {
		_, err := f.chat.SendWithFullAccessSession(FullAccessSessionInput{
			ConversationID: f.input.ConversationID, SessionID: first.ID,
			RequestID: "concurrent-validation-first", Content: "继续", ModelRef: f.input.ModelRef, PresetID: f.input.PresetID,
		})
		sendDone <- sendOutcome{err: err}
	}()
	go func() {
		_, err := f.chat.SendWithFullAccessSession(FullAccessSessionInput{
			ConversationID: secondInput.ConversationID, SessionID: second.ID,
			RequestID: "concurrent-validation-second", Content: "继续", ModelRef: secondInput.ModelRef, PresetID: secondInput.PresetID,
		})
		sendDone <- sendOutcome{err: err}
	}()

	for range 2 {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("one conversation's full-access validation serialized another conversation behind the global gate")
		}
	}
	unblock()
	for range 2 {
		if outcome := <-sendDone; outcome.err == nil {
			t.Fatal("send succeeded despite fixture validation error")
		}
	}
}

func TestFullAccessRecheckDoesNotBlockUnrelatedSessionRevocation(t *testing.T) {
	f := newFullAccessFixture(t, sendMockFullAccessReply)
	channel := enableFullAccessSessionsForTest(t, f)
	createFullAccessSessionForTest(t, f, channel, f.input)
	secondInput := secondFullAccessConversationForTest(t, f)
	second := createFullAccessSessionForTest(t, f, channel, secondInput)

	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	f.chat.fullAccess.validateScope = func(ctx context.Context, _ *agent.FullAccessScope) error {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	recheckDone := make(chan struct{})
	go func() {
		f.chat.RecheckFullAccessSessions()
		close(recheckDone)
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("full-access recheck did not start")
	}

	revokeDone := make(chan error, 1)
	go func() {
		revokeDone <- f.chat.RevokeFullAccessSession(secondInput.ConversationID, second.ID)
	}()
	select {
	case err := <-revokeDone:
		if err != nil {
			t.Fatalf("revoke during recheck = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("full-access recheck held the global gate and blocked an unrelated session revocation")
	}
	unblock()
	select {
	case <-recheckDone:
	case <-time.After(2 * time.Second):
		t.Fatal("full-access recheck did not finish")
	}
}

func TestFullAccessSessionConcurrentReplayStartsOneRun(t *testing.T) {
	var requests atomic.Int32
	f := newFullAccessFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		sendMockFullAccessReply(w, nil)
	})
	channel := enableFullAccessSessionsForTest(t, f)
	session := createFullAccessSessionForTest(t, f, channel, f.input)

	started := make(chan struct{}, 2)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	f.chat.fullAccess.validateScope = func(ctx context.Context, _ *agent.FullAccessScope) error {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	type sendOutcome struct {
		result *SendResult
		err    error
	}
	outcomes := make(chan sendOutcome, 2)
	input := FullAccessSessionInput{
		ConversationID: f.input.ConversationID, SessionID: session.ID,
		RequestID: "concurrent-replay", Content: "继续", ModelRef: f.input.ModelRef, PresetID: f.input.PresetID,
	}
	for range 2 {
		go func() {
			result, err := f.chat.SendWithFullAccessSession(input)
			outcomes <- sendOutcome{result: result, err: err}
		}()
	}
	for range 2 {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("concurrent replay validations did not both start")
		}
	}
	unblock()
	first, second := <-outcomes, <-outcomes
	if first.err != nil || second.err != nil || first.result == nil || second.result == nil {
		t.Fatalf("concurrent replay outcomes = %+v, %+v", first, second)
	}
	if first.result.RunID != second.result.RunID {
		t.Fatalf("concurrent replay started two runs: %+v, %+v", first.result, second.result)
	}
	waitFullAccessEvent(t, channel, first.result.RunID, "ended")
	if requests.Load() != 2 {
		t.Fatalf("model requests = %d, want one confirmation run and one replayed send", requests.Load())
	}
}

func TestFullAccessSessionRunPreparationDoesNotSerializeOtherConversations(t *testing.T) {
	f := newFullAccessFixture(t, sendMockFullAccessReply)
	channel := enableFullAccessSessionsForTest(t, f)
	first := createFullAccessSessionForTest(t, f, channel, f.input)
	secondInput := secondFullAccessConversationForTest(t, f)
	second := createFullAccessSessionForTest(t, f, channel, secondInput)

	var firstCalls, secondCalls atomic.Int32
	firstRunValidationStarted := make(chan struct{})
	secondRunValidationStarted := make(chan struct{})
	var firstStartedOnce, secondStartedOnce sync.Once
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	f.chat.fullAccess.validateScope = func(ctx context.Context, scope *agent.FullAccessScope) error {
		switch scope.ConversationID {
		case first.ConversationID:
			if firstCalls.Add(1) >= 2 {
				firstStartedOnce.Do(func() { close(firstRunValidationStarted) })
				select {
				case <-release:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}
		case second.ConversationID:
			if secondCalls.Add(1) >= 2 {
				secondStartedOnce.Do(func() { close(secondRunValidationStarted) })
			}
		}
		return nil
	}

	type sendOutcome struct {
		result *SendResult
		err    error
	}
	firstDone := make(chan sendOutcome, 1)
	go func() {
		result, err := f.chat.SendWithFullAccessSession(FullAccessSessionInput{
			ConversationID: first.ConversationID, SessionID: first.ID,
			RequestID: "slow-run-preparation-first", Content: "继续", ModelRef: f.input.ModelRef, PresetID: f.input.PresetID,
		})
		firstDone <- sendOutcome{result: result, err: err}
	}()
	select {
	case <-firstRunValidationStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("first conversation did not reach Run preparation validation")
	}

	secondDone := make(chan sendOutcome, 1)
	go func() {
		result, err := f.chat.SendWithFullAccessSession(FullAccessSessionInput{
			ConversationID: second.ConversationID, SessionID: second.ID,
			RequestID: "slow-run-preparation-second", Content: "继续", ModelRef: secondInput.ModelRef, PresetID: secondInput.PresetID,
		})
		secondDone <- sendOutcome{result: result, err: err}
	}()
	select {
	case <-secondRunValidationStarted:
	case <-time.After(2 * time.Second):
		unblock()
		for range 2 {
			select {
			case <-firstDone:
			case <-secondDone:
			case <-time.After(2 * time.Second):
			}
		}
		t.Fatal("one conversation's Run preparation serialized another conversation behind the global gate")
	}
	unblock()
	for range 2 {
		select {
		case outcome := <-firstDone:
			if outcome.err != nil || outcome.result == nil {
				t.Fatalf("first conversation send = %+v, %v", outcome.result, outcome.err)
			}
		case outcome := <-secondDone:
			if outcome.err != nil || outcome.result == nil {
				t.Fatalf("second conversation send = %+v, %v", outcome.result, outcome.err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("conversation sends did not finish after Run preparation was released")
		}
	}
}

func TestFullAccessSessionRunPreparationSerializesSameConversationRevocation(t *testing.T) {
	f := newFullAccessFixture(t, sendMockFullAccessReply)
	channel := enableFullAccessSessionsForTest(t, f)
	session := createFullAccessSessionForTest(t, f, channel, f.input)

	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	f.chat.fullAccess.validateScope = func(ctx context.Context, _ *agent.FullAccessScope) error {
		if calls.Add(1) >= 2 {
			close(started)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	}

	type sendOutcome struct {
		result *SendResult
		err    error
	}
	sendDone := make(chan sendOutcome, 1)
	go func() {
		result, err := f.chat.SendWithFullAccessSession(FullAccessSessionInput{
			ConversationID: session.ConversationID, SessionID: session.ID,
			RequestID: "revoke-during-run-preparation", Content: "继续", ModelRef: f.input.ModelRef, PresetID: f.input.PresetID,
		})
		sendDone <- sendOutcome{result: result, err: err}
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("send did not reach Run preparation validation")
	}

	revokeStarted := make(chan struct{})
	revokeDone := make(chan error, 1)
	go func() {
		close(revokeStarted)
		revokeDone <- f.chat.RevokeFullAccessSession(session.ConversationID, session.ID)
	}()
	<-revokeStarted
	select {
	case err := <-revokeDone:
		t.Fatalf("revocation crossed in-flight Run preparation: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	unblock()
	outcome := <-sendDone
	if outcome.err != nil || outcome.result == nil {
		t.Fatalf("send before revocation = %+v, %v", outcome.result, outcome.err)
	}
	if err := <-revokeDone; err != nil {
		t.Fatalf("revoke after Run preparation = %v", err)
	}
	waitFullAccessEvent(t, channel, outcome.result.RunID, "revoked")
	stored, err := f.runs.GetFullAccessSession(context.Background(), session.ConversationID, session.ID)
	if err != nil || stored.State != "revoked" || stored.Reason != "user_revoked" {
		t.Fatalf("revoked session receipt = %+v, %v", stored, err)
	}
}
