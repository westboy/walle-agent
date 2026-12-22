package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/zalando/go-keyring"

	"walle-agent/internal/agent"
	"walle-agent/internal/eventbus"
	"walle-agent/internal/lifecycle"
	"walle-agent/internal/secret"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

// TestNewAssemblesDependencies 覆盖装配契约（契约 §7.2 可测拆分）：
// New 在隔离数据目录下完整装配不 panic，引擎/总线/工具表/服务清单依赖齐全，
// Close 幂等。GUI（Run）与 Headless（RunOnce）复用同一装配。
func TestNewAssemblesDependencies(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	t.Setenv("WALLE_WORKSPACE", t.TempDir())

	a, err := New(Options{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if a.engine == nil {
		t.Fatal("engine not assembled")
	}
	if a.Bus() == nil {
		t.Fatal("bus not assembled")
	}
	if a.ConvRepo() == nil || a.MsgRepo() == nil {
		t.Fatal("repos not assembled")
	}
	names := a.toolReg.Names()
	for _, want := range []string{"file_read", "file_write", "shell_exec", "load_skill",
		"save_memory", "task", "task_batch", "worktree_merge", "create_tool", "run_program", "knowledge_search"} {
		if !containsString(names, want) {
			t.Fatalf("tool %q not registered: %v", want, names)
		}
	}
	services := a.WailsServices()
	if len(services) < 12 {
		t.Fatalf("wails services incomplete: %d", len(services))
	}

	// 无 Provider 时 FirstModelRef 返回引导错误（不 panic）
	if _, err := a.FirstModelRef(t.Context()); err == nil {
		t.Fatal("expected error when no provider configured")
	}

	// Close 幂等：重复调用不 panic（双关闭会触发 sqlite 双关闭）
	a.Close()
	a.Close()
}

func TestNewMigratesLegacyAttachmentBlob(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	t.Setenv("WALLE_WORKSPACE", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	conversations := storage.NewConversationRepo(db)
	messages := storage.NewMessageRepo(db)
	conversation := &storage.Conversation{Title: "迁移附件", ModelID: "p::m"}
	if err := conversations.Create(t.Context(), conversation); err != nil {
		t.Fatal(err)
	}
	message := &storage.Message{ConversationID: conversation.ID, Role: storage.RoleUser, Status: storage.StatusDone}
	if err := messages.Create(t.Context(), message); err != nil {
		t.Fatal(err)
	}
	content := []byte("legacy attachment from app startup")
	if _, err := db.SQL.ExecContext(t.Context(), `INSERT INTO chat_attachments(
		id,conversation_id,message_id,ordinal,name,media_type,byte_size,width,height,data,
		storage_provider,storage_root,storage_key,sha256
	) VALUES(?,?,?,?,?,?,?,?,?,?,'sqlite','','','')`, "legacy-app-attachment", conversation.ID, message.ID, 0,
		"legacy.txt", "text/plain", len(content), 0, 0, content); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	app, err := New(Options{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer app.Close()
	attachment, err := app.MsgRepo().Attachment(t.Context(), conversation.ID, "legacy-app-attachment")
	if err != nil || string(attachment.Data) != string(content) {
		t.Fatalf("migrated attachment = %+v, %v", attachment, err)
	}
	var data []byte
	if err := app.db.SQL.QueryRowContext(t.Context(), `SELECT data FROM chat_attachments WHERE id='legacy-app-attachment'`).Scan(&data); err != nil {
		t.Fatal(err)
	}
	if data != nil {
		t.Fatal("app startup left legacy blob in SQLite")
	}
}

func TestFirstModelRefSkipsEmbeddingModels(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	provider := &storage.Provider{
		ID: "typed", Name: "Typed", BaseURL: "https://api.example.com/v1", Enabled: true,
		ModelsJSON: `[{"id":"embed","type":"embedding"},{"id":"chat","type":"chat"}]`,
	}
	if err := storage.NewProviderRepo(db).Create(t.Context(), provider); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	app, err := New(Options{Workspace: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer app.Close()
	ref, err := app.FirstModelRef(t.Context())
	if err != nil {
		t.Fatalf("FirstModelRef: %v", err)
	}
	if ref != "typed::chat" {
		t.Fatalf("FirstModelRef = %q, want typed::chat", ref)
	}
}

// TestResolveWorkspace 覆盖 workspace 解析优先级：显式参数 > 环境变量 > 主目录。
func TestResolveWorkspace(t *testing.T) {
	t.Setenv("WALLE_WORKSPACE", "/tmp/from-env")
	if got := resolveWorkspace(""); got != "/tmp/from-env" {
		t.Fatalf("env workspace = %q", got)
	}
	if got := resolveWorkspace("/tmp/explicit"); got != "/tmp/explicit" {
		t.Fatalf("explicit workspace = %q", got)
	}
}

func TestInitialWindowSize(t *testing.T) {
	tests := []struct {
		name       string
		screen     *application.Screen
		wantWidth  int
		wantHeight int
	}{
		{name: "桌面使用默认尺寸", screen: &application.Screen{WorkArea: application.Rect{Width: 1920, Height: 1040}}, wantWidth: 1600, wantHeight: 936},
		{name: "小屏保留工作区余量", screen: &application.Screen{WorkArea: application.Rect{Width: 1366, Height: 728}}, wantWidth: 1229, wantHeight: 655},
		{name: "不低于窗口最小尺寸", screen: &application.Screen{WorkArea: application.Rect{Width: 1000, Height: 650}}, wantWidth: 960, wantHeight: 600},
		{name: "缺少屏幕信息使用默认尺寸", screen: nil, wantWidth: 1600, wantHeight: 1000},
		{name: "空工作区使用默认尺寸", screen: &application.Screen{}, wantWidth: 1600, wantHeight: 1000},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			width, height := initialWindowSize(tt.screen)
			if width != tt.wantWidth || height != tt.wantHeight {
				t.Fatalf("initialWindowSize() = %dx%d, want %dx%d", width, height, tt.wantWidth, tt.wantHeight)
			}
		})
	}
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

type cancelRunModel struct{ started chan struct{} }

func (m *cancelRunModel) Generate(ctx context.Context, _ []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	return nil, ctx.Err()
}

func (m *cancelRunModel) Stream(ctx context.Context, _ []*schema.Message, _ ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	close(m.started)
	<-ctx.Done()
	return nil, ctx.Err()
}

func (m *cancelRunModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func TestRunOnceReturnsCancellation(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	bus := eventbus.New(32)
	conversations := storage.NewConversationRepo(db)
	messages := storage.NewMessageRepo(db)
	runs := storage.NewRunRepo(db, testTaskPolicy())
	streamModel := &cancelRunModel{started: make(chan struct{})}
	engine := agent.NewEngine(agent.EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: messages, RunRepo: runs, ToolReg: tools.NewRegistry(),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) { return streamModel, nil },
	})
	app := &App{bus: bus, engine: engine, convRepo: conversations, msgRepo: messages, lifecycle: lifecycle.New()}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-streamModel.started
		cancel()
	}()
	_, err = app.RunOnceWithWorkspace(ctx, "cancel this run", agent.MakeModelRef("p", "m"), "standard", "", nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled RunOnce error = %v, want context.Canceled", err)
	}
}

func TestAssembledRunOncePersistsCancellation(t *testing.T) {
	keyring.MockInit()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"started\"}}]}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	provider := &storage.Provider{ID: "cancel-mock", Name: "Cancel mock", BaseURL: server.URL + "/v1", ModelsJSON: `[{"id":"m"}]`, Enabled: true}
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	if err := storage.NewProviderRepo(db).Create(t.Context(), provider); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := secret.SetProviderKey(provider.ID, "test-only-key"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = secret.DeleteProviderKey(provider.ID) })
	app, err := New(Options{Workspace: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer app.Close()
	ctx, cancel := context.WithCancel(context.Background())
	_, err = app.RunOnce(ctx, "cancel after the first chunk", "cancel-mock::m", "standard", func(string) { cancel() })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("assembled RunOnce cancellation = %v, want context.Canceled", err)
	}
	conversations, err := app.convRepo.List(t.Context())
	if err != nil || len(conversations) != 1 {
		t.Fatalf("conversations = %+v, %v", conversations, err)
	}
	runs, err := app.runRepo.ListByConversation(t.Context(), conversations[0].ID)
	if err != nil || len(runs) != 1 || runs[0].Status != storage.RunCancelled || runs[0].StopReason != storage.RunStopUserCancelled {
		t.Fatalf("cancelled run = %+v, %v", runs, err)
	}
}

func TestLastAssistantTextReturnsReadError(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	app := &App{msgRepo: storage.NewMessageRepo(db)}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := app.lastAssistantText(context.Background(), "conversation"); err == nil {
		t.Fatal("history read failure must be returned")
	}
}
