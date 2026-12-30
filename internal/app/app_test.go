package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/zalando/go-keyring"

	"walle-agent/internal/agent"
	"walle-agent/internal/eventbus"
	"walle-agent/internal/lifecycle"
	"walle-agent/internal/secret"
	"walle-agent/internal/services"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/workspace"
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
	for _, want := range []string{"file_read", "file_write", "shell_exec", "project_map", "load_skill",
		"save_memory", "task", "task_batch", "worktree_merge", "create_tool", "run_program", "knowledge_search"} {
		if !containsString(names, want) {
			t.Fatalf("tool %q not registered: %v", want, names)
		}
	}
	projectMap, ok := a.toolReg.Get("project_map")
	if !ok || projectMap.Risk != tools.RiskLow || projectMap.Effect != tools.EffectNone || projectMap.ValidateInput == nil {
		t.Fatalf("project_map registration = %+v, %v", projectMap, ok)
	}
	if tools.IsFullAccessBuiltinName("project_map") {
		t.Fatal("project_map must not be a full-access builtin")
	}
	settings := storage.NewSettingsRepo(a.db)
	if err := settings.Set(context.Background(), agent.ProjectContextEnhancementsSetting, "0"); err != nil {
		t.Fatal(err)
	}
	if out, err := projectMap.Tool.InvokableRun(context.Background(), `{}`); err != nil || !strings.Contains(out, "项目上下文增强已关闭") {
		t.Fatalf("project_map setting gate = %q, %v", out, err)
	}
	if err := settings.Set(context.Background(), agent.ProjectContextEnhancementsSetting, "1"); err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), workspace.ProjectMapExperimentSetting, "control"); err != nil {
		t.Fatal(err)
	}
	if out, err := projectMap.Tool.InvokableRun(context.Background(), `{}`); err != nil || !strings.Contains(out, "项目上下文增强已关闭") {
		t.Fatalf("project_map control gate = %q, %v", out, err)
	}
	wailsServices := a.WailsServices()
	if len(wailsServices) < 12 {
		t.Fatalf("wails services incomplete: %d", len(wailsServices))
	}
	var companion *services.CompanionService
	var browserService *services.BrowserService
	for _, service := range wailsServices {
		if candidate, ok := service.Instance().(*services.CompanionService); ok {
			companion = candidate
		}
		if candidate, ok := service.Instance().(*services.BrowserService); ok {
			browserService = candidate
		}
	}
	if companion == nil {
		t.Fatal("companion service not registered")
	}
	if browserService == nil {
		t.Fatal("browser service not registered")
	}
	if a.browserManager == nil {
		t.Fatal("browser manager not assembled")
	}

	// 无 Provider 时 FirstModelRef 返回引导错误（不 panic）
	if _, err := a.FirstModelRef(t.Context()); err == nil {
		t.Fatal("expected error when no provider configured")
	}

	// Close 幂等：重复调用不 panic（双关闭会触发 sqlite 双关闭）
	a.Close()
	a.Close()
}

func TestOpeningProjectSchedulesRequiredHostToolProbe(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	globalWorkspace := t.TempDir()
	t.Setenv("WALLE_WORKSPACE", globalWorkspace)
	projectDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectDir, "package.json"), []byte(`{"name":"web","packageManager":"pnpm@12.11.2"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	app, err := New(Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	app.startHostProbe(globalWorkspace)
	if _, err := app.projectService.OpenProject(projectDir); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		status := ""
		for _, entry := range app.hostProbe.Snapshot().Entries {
			if entry.Name == "pnpm" {
				status = string(entry.Status)
				break
			}
		}
		if status != "" && status != "unknown" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("project binding did not schedule pnpm probe: %q", status)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAssembledHostCapabilitiesAPI(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	t.Setenv("WALLE_WORKSPACE", t.TempDir())
	app, err := New(Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if app.hostProbe == nil {
		t.Fatal("host probe not assembled")
	}
	var config *services.ConfigService
	for _, service := range app.WailsServices() {
		if candidate, ok := service.Instance().(*services.ConfigService); ok {
			config = candidate
			break
		}
	}
	if config == nil {
		t.Fatal("config service not registered")
	}
	result, err := config.GetHostCapabilities()
	if err != nil {
		t.Fatal(err)
	}
	if result.GeneratedAt.IsZero() || len(result.Tools) == 0 {
		t.Fatalf("host capabilities = %+v", result)
	}
	for _, tool := range result.Tools {
		if tool.Status != "unknown" {
			t.Fatalf("new app should not probe during assembly, got %+v", tool)
		}
	}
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

func TestAssembledProjectContextAPIsAndToolCalls(t *testing.T) {
	dataDir := t.TempDir()
	workspaceDir := t.TempDir()
	t.Setenv("WALLE_DATA_DIR", dataDir)
	t.Setenv("WALLE_WORKSPACE", workspaceDir)
	for name, content := range map[string]string{
		"go.mod":               "module demo\n\ngo 1.27\n",
		"README.md":            "demo project\n",
		"internal/app/main.go": "package main\n",
		"frontend/src/main.ts": "export {}\n",
	} {
		target := filepath.Join(workspaceDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	app, err := New(Options{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer app.Close()
	ctx := context.Background()
	project, err := app.projectService.OpenProject(workspaceDir)
	if err != nil {
		t.Fatalf("OpenProject: %v", err)
	}

	initial, err := app.projectService.GetProjectMapStatus(project.ID)
	if err != nil || initial.Exists || initial.WorkspaceKey == "" {
		t.Fatalf("initial status = %+v, %v", initial, err)
	}
	emptyMetrics, err := app.projectService.GetProjectContextMetrics()
	if err != nil || emptyMetrics == nil || len(emptyMetrics.Variants) != 0 {
		t.Fatalf("empty metrics = %+v, %v", emptyMetrics, err)
	}

	status, err := app.projectService.RefreshProjectMap(project.ID)
	if err != nil || !status.Exists || status.Stale || status.Location != "app_data" || status.WorkspaceKey == "" {
		t.Fatalf("refresh status = %+v, %v", status, err)
	}
	if _, err := os.Stat(filepath.Join(workspaceDir, ".walle")); !os.IsNotExist(err) {
		t.Fatalf("default refresh wrote project map: %v", err)
	}

	settings := storage.NewSettingsRepo(app.db)
	if err := settings.Set(ctx, workspace.ProjectMapPersistToWorkspaceSetting, "1"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.projectService.RefreshProjectMap(project.ID); err != nil {
		t.Fatalf("workspace refresh: %v", err)
	}
	for _, name := range []string{"project-map.json", "project-map.md"} {
		if _, err := os.Stat(filepath.Join(workspaceDir, ".walle", "context", name)); err != nil {
			t.Fatalf("workspace map %s missing: %v", name, err)
		}
	}
	for _, name := range []string{"docs", ".gitignore"} {
		if _, err := os.Stat(filepath.Join(workspaceDir, name)); !os.IsNotExist(err) {
			t.Fatalf("refresh modified %s: %v", name, err)
		}
	}

	conversation := &storage.Conversation{Title: "项目上下文指标", ModelID: agent.MakeModelRef("p", "m")}
	if err := app.convRepo.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	prepared, err := app.runRepo.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: conversation.ID, Source: storage.RunSourceChat, Content: "测试指标",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := app.runRepo.Finish(ctx, storage.FinishRunInput{
		RunID: prepared.Run.ID, ConversationID: conversation.ID, AssistantMessageID: prepared.AssistantMessage.ID,
		MessageStatus: storage.StatusDone,
		ProjectContext: &storage.ProjectContextRunMetrics{
			Variant: workspace.ProjectMapVariantTreatment, WorkspaceKey: status.WorkspaceKey,
			MapCalls: 2, MapCacheHits: 1, MapOutputTokens: 300, DirListCalls: 1, GrepCalls: 2,
			FileReadCalls: 3, ToolCalls: 8, ModelRounds: 4,
		},
	}); err != nil {
		t.Fatal(err)
	}
	metrics, err := app.projectService.GetProjectContextMetrics()
	if err != nil || metrics == nil || len(metrics.Variants) != 1 {
		t.Fatalf("metrics = %+v, %v", metrics, err)
	}
	gotMetrics := metrics.Variants[0]
	if gotMetrics.Variant != workspace.ProjectMapVariantTreatment || gotMetrics.Runs != 1 || gotMetrics.SuccessfulRuns != 1 ||
		gotMetrics.AvgProjectMapCalls != 2 || gotMetrics.AvgProjectMapCacheHits != 1 || gotMetrics.AvgExplorationCalls != 6 {
		t.Fatalf("metrics summary = %+v", gotMetrics)
	}

	entry, ok := app.toolReg.Get("project_map")
	if !ok {
		t.Fatal("project_map not registered")
	}
	first, err := entry.Tool.InvokableRun(ctx, `{"depth":2,"max_tokens":512}`)
	if err != nil {
		t.Fatalf("first project_map call: %v", err)
	}
	for _, want := range []string{"# 项目地图", "root: .", "cache: miss", "internal/", "frontend/", "main.go", "main.ts"} {
		if !strings.Contains(first, want) {
			t.Fatalf("project_map missing %q:\n%s", want, first)
		}
	}
	if strings.Contains(first, workspaceDir) || strings.Contains(first, "package main") || strings.Contains(first, "demo project") {
		t.Fatalf("project_map leaked host path or file content:\n%s", first)
	}
	second, err := entry.Tool.InvokableRun(ctx, `{"depth":2,"max_tokens":512}`)
	if err != nil || !strings.Contains(second, "cache: hit") {
		t.Fatalf("cached project_map call = %q, %v", second, err)
	}
	newFile := filepath.Join(workspaceDir, "internal", "new.go")
	if err := os.WriteFile(newFile, []byte("package internal\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	third, err := entry.Tool.InvokableRun(ctx, `{"depth":2,"max_tokens":512}`)
	if err != nil || !strings.Contains(third, "cache: miss") || !strings.Contains(third, "new.go") {
		t.Fatalf("invalidated project_map call = %q, %v", third, err)
	}

	if _, err := app.projectService.GetProjectMapStatus("missing-project"); err == nil {
		t.Fatal("missing project status was accepted")
	}
	if _, err := app.projectService.RefreshProjectMap("missing-project"); err == nil {
		t.Fatal("missing project refresh was accepted")
	}
	if err := app.projectService.CloseProject(project.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.projectService.RefreshProjectMap(project.ID); err == nil {
		t.Fatal("closed project refresh was accepted")
	}
}
