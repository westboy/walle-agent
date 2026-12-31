// Package app 负责 walle 的应用装配：把存储、引擎、工具、服务等组件组装为可运行的 App。
// 启动顺序遵循工程契约 §7.2（存储打开 → 崩溃恢复 → 注册表/引擎装配 → 服务装配）。
//   - GUI 模式：New 装配 → Run() 启动后台服务并跑 Wails 窗口（资产经 Options.Assets 注入）。
//   - Headless 模式：New 装配 → RunOnce 执行单次对话后退出（cmd/walle run）。
//
// 后台服务（MCP / 调度器 / IM / 轨迹记录）的 Start 统一延后到 Run，使 New 可在测试中
// 无副作用构造（不连 MCP、不起长连接），headless 也不启动它们。
package app

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/artifact"
	"walle-agent/internal/browser"
	"walle-agent/internal/docgen"
	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/hooks"
	"walle-agent/internal/hostprobe"
	"walle-agent/internal/lifecycle"
	"walle-agent/internal/mcp"
	"walle-agent/internal/memory"
	"walle-agent/internal/notify"
	"walle-agent/internal/plugin"
	"walle-agent/internal/provider"
	"walle-agent/internal/ptc"
	"walle-agent/internal/rag"
	"walle-agent/internal/remote"
	"walle-agent/internal/services"
	"walle-agent/internal/skills"
	"walle-agent/internal/storage"
	"walle-agent/internal/task"
	"walle-agent/internal/tools"
	"walle-agent/internal/tools/builtin"
	"walle-agent/internal/trajectory"
	"walle-agent/internal/workitem"
	workspacepkg "walle-agent/internal/workspace"

	"github.com/wailsapp/wails/v3/pkg/application"
	wailsEvents "github.com/wailsapp/wails/v3/pkg/events"
	"go.uber.org/zap"
)

//go:embed appicon.png
var appIcon []byte

// Options 装配选项。
type Options struct {
	// Assets 前端静态资源（GUI 用；由 LoadFrontendAssets 解析安装资源或开发目录；nil 则无资产模式）。
	Assets fs.FS
	// Workspace 全局工作区；为空时用 resolveWorkspace("")（WALLE_WORKSPACE 或用户主目录）。
	Workspace string
	// EnableBuiltinModels 控制是否在首次启动时初始化随包内置真实模型；生产入口启用，隔离测试默认关闭。
	EnableBuiltinModels bool
}

const (
	initialWindowWidth  = 1600
	initialWindowHeight = 1000
	minimumWindowWidth  = 960
	minimumWindowHeight = 600
)

// App 是装配完成的应用：持有存储、总线、引擎、工具表、全部 Service 与后台服务句柄。
type App struct {
	logs          *appLogs
	db            *storage.DB
	bus           *eventbus.Bus
	engine        *agent.Engine
	registry      *provider.Registry
	oauthManager  *provider.OAuthManager
	convRepo      *storage.ConversationRepo
	msgRepo       *storage.MessageRepo
	planRepo      *storage.PlanRepo
	runRepo       *storage.RunRepo
	runResultRepo *storage.RunResultRepo
	toolReg       *tools.Registry
	workspace     string
	dataDir       string
	assets        fs.FS

	services []application.Service

	// 后台服务：New 只构造不启动，Start 统一在 Run 内调用（headless 不启动）。
	mcpManager          *mcp.Manager
	scheduler           *task.Scheduler
	imManager           *remote.Manager
	recorder            *trajectory.Recorder
	chatService         *services.ChatService
	chatQueueManager    *agent.ChatQueueManager
	companionService    *services.CompanionService
	providerAuthService *services.ProviderAuthService
	browserManager      *browser.Manager
	browserSurface      *browserSurfaceController
	mainWindow          application.Window
	projectService      *services.ProjectService
	hostProbe           *hostprobe.Probe

	lifecycle       *lifecycle.Manager
	startupStarted  time.Time
	shutdownOnce    sync.Once
	shutdownDone    chan struct{}
	shutdownErr     error
	stopRecorder    func(context.Context) error
	stopEventBridge func()
}

const defaultShutdownTimeout = 10 * time.Second

func recoverInterrupted(ctx context.Context, db *storage.DB, logger *zap.Logger) error {
	if logger == nil {
		logger = zap.NewNop()
	}
	// 各恢复子步骤彼此独立：单步失败只记脱敏诊断日志，绝不中断其余恢复或阻断应用启动（§5.7）。
	report := func(kind string, n int64, err error) {
		if err != nil {
			logger.Error("app.recover_failed", zap.String("kind", kind), zap.String("error", storage.DiagnosticErrorText(err)))
			return
		}
		if n > 0 {
			logger.Info("app.recovered", zap.String("kind", kind), zap.Int64("count", n))
		}
	}
	n, err := storage.NewMessageRepo(db).MarkStreamingInterrupted(ctx)
	report("messages", n, err)
	report("task_queue", 0, storage.NewTaskRepo(db).RecoverInterrupted(ctx))
	n, err = storage.NewGoalRepo(db).RecoverInterrupted(ctx)
	report("goals", n, err)
	taskPolicy := storage.TaskPolicy{
		Terminal: workitem.DecideTaskTerminal, Operation: workitem.DecideTaskOperation,
		Settlement: workitem.DecideTaskSettlement, Review: workitem.DecideTaskOperationReview,
		Reconciliation: workitem.DecideTaskWorkspaceReconciliation,
	}
	n, err = storage.NewRunRepo(db, taskPolicy).RecoverInterrupted(ctx)
	report("runs", n, err)
	planRepo := storage.NewPlanRepo(db, taskPolicy)
	n, err = planRepo.RecoverInterrupted(ctx)
	report("plan_generations", n, err)
	n, err = planRepo.RecoverConfirmedFromRuns(ctx)
	report("plans", n, err)
	// 队列恢复在 Run/任务恢复之后执行，只收敛持久状态并暂停，不启动任何模型或工具（§5.12、§7.2）。
	queueReport, queueErr := storage.NewChatInputQueueRepo(db, nil).Recover(ctx)
	report("chat_input_queue", queueReport.ResetClaims, queueErr)
	taskReport, err := storage.NewConversationTaskRepo(db, taskPolicy).RecoverInterruptedWithReport(ctx)
	report("tasks", taskReport.RecoveredTasks, err)
	fields := []zap.Field{
		zap.Int("candidate_count", taskReport.SupersessionCandidates),
		zap.Int("eligible_count", taskReport.SupersessionEligible),
		zap.Int("settled_count", taskReport.SupersessionSettled),
		zap.Int("skipped_count", taskReport.SupersessionCandidates-taskReport.SupersessionEligible),
		zap.Int("revision_order_skip", taskReport.SupersessionRevisionOrderSkip),
		zap.Int("legacy_unverifiable", taskReport.SupersessionLegacyUnverifiable),
		zap.Int("success_unverifiable", taskReport.SupersessionSuccessUnverifiable),
		zap.Int("fact_load_count", taskReport.SupersessionFactLoads),
		zap.Int("error_count", taskReport.SupersessionErrors),
		zap.Int64("duration_ms", taskReport.SupersessionDuration.Milliseconds()),
	}
	if taskReport.SupersessionCandidates > 0 {
		logger.Info("task.reconcile_supersessions", fields...)
	} else {
		logger.Debug("task.reconcile_supersessions", fields...)
	}
	return nil
}

// New 装配应用（不启动 GUI、不连后台服务）。任何装配失败返回 error，不 panic。
func New(opts Options) (_ *App, initErr error) {
	startupStarted := time.Now()
	a := &App{
		assets:         opts.Assets,
		lifecycle:      lifecycle.New(),
		startupStarted: startupStarted,
		shutdownDone:   make(chan struct{}),
	}

	if _, err := agent.LoadBuiltinPresets(); err != nil {
		return nil, fmt.Errorf("load embedded presets: %w", err)
	}

	// 1. 存储
	db, err := storage.Open()
	if err != nil {
		return nil, fmt.Errorf("open storage: %w", err)
	}
	a.db = db
	a.dataDir = db.DataDir()
	a.logs = newAppLogs(a.dataDir, os.Stderr)
	logger := a.logs.logger.Named("app")
	a.browserManager = browser.NewManager(filepath.Join(a.dataDir, "browser"), a.logs.logger.Named("browser"))
	a.browserSurface = newBrowserSurfaceController(a.browserManager, func(rect services.BrowserSurfaceRectDTO) (uintptr, browserSurfaceScreenRect, error) {
		return browserSurfaceGeometry(a.mainWindow, rect)
	}, a.logs.logger.Named("browser"))
	logger.Info("startup.begin")
	if n := db.AppliedMigrations(); n > 0 {
		logger.Info("storage.migrated", zap.Int("count", n))
	}
	a.startupStage("data_lock_ready")
	a.startupStage("storage_ready")
	defer func() {
		if initErr != nil {
			logger.Error("app.start_failed", zap.String("error_type", fmt.Sprintf("%T", initErr)))
			initErr = errors.Join(initErr, a.Close())
		}
	}()

	// 1.1 附件对象存储：配置失效时回退默认目录，保证用户仍能进入设置页修复。
	settings := storage.NewSettingsRepo(db)
	if opts.EnableBuiltinModels {
		if err := provider.EnsureBuiltinProviders(context.Background(), storage.NewProviderRepo(db), settings); err != nil {
			logger.Warn("providers.builtin_seed_failed", zap.String("error_type", fmt.Sprintf("%T", err)))
		}
	}
	attachmentConfig, attachmentConfigErr := storage.LoadAttachmentStorageConfig(context.Background(), settings, a.dataDir)
	if attachmentConfigErr != nil {
		logger.Warn("attachments.config_fallback", zap.String("error_type", fmt.Sprintf("%T", attachmentConfigErr)))
		attachmentConfig = storage.DefaultAttachmentStorageConfig(a.dataDir)
		if err := attachmentConfig.Normalize(a.dataDir); err != nil {
			return nil, fmt.Errorf("init default attachment storage: %w", err)
		}
	}
	attachmentStore := storage.NewLocalAttachmentStore()
	msgRepo := storage.NewMessageRepoWithAttachmentStorage(db, attachmentStore, attachmentConfig.LocalRoot)
	a.msgRepo = msgRepo
	if migrated, err := msgRepo.MigrateAttachmentBlobs(context.Background(), attachmentConfig.LocalRoot); err != nil {
		logger.Warn("attachments.migration_failed", zap.String("error_type", fmt.Sprintf("%T", err)))
	} else if migrated > 0 {
		logger.Info("attachments.migrated", zap.Int("count", migrated))
	}
	if removed, err := msgRepo.PruneOrphanAttachmentObjects(context.Background(), attachmentConfig.LocalRoot); err != nil {
		logger.Warn("attachments.prune_failed", zap.String("error_type", fmt.Sprintf("%T", err)))
	} else if removed > 0 {
		logger.Info("attachments.pruned", zap.Int("count", removed))
	}

	// 2. 崩溃恢复仅由持锁进程执行，失败时关闭数据库并释放锁。
	if err := recoverInterrupted(context.Background(), db, logger); err != nil {
		return nil, err
	}
	a.startupStage("recovery_ready")

	// 3. 事件总线
	bus := eventbus.New(512)
	a.bus = bus
	a.browserManager.SetChangeHandler(func(snapshot browser.Snapshot) {
		bus.Publish("browser:changed", snapshot)
	})

	// 4. Provider 注册表与共享 OAuth 凭据
	providerRepoMain := storage.NewProviderRepo(db)
	credentials := provider.NewCredentialManager(providerRepoMain)
	registry, err := provider.NewRegistry(providerRepoMain, provider.WithCredentialManager(credentials))
	if err != nil {
		return nil, fmt.Errorf("init provider registry: %w", err)
	}
	oauthManager := provider.NewOAuthManager(providerRepoMain, credentials, registry)
	oauthManager.SetLogger(logger.Named("provider"))
	if err := oauthManager.Recover(context.Background()); err != nil {
		return nil, fmt.Errorf("recover provider auth: %w", err)
	}
	registry.ConfigureCodexCatalogSync(oauthManager.RefreshModels)
	a.registry = registry
	a.oauthManager = oauthManager

	// 5. 工作区
	workspace := resolveWorkspace(opts.Workspace)
	a.workspace = workspace
	a.hostProbe = hostprobe.New()

	// 6. Hooks：用户级 ~/.walle + 项目级 <workspace>/.agent
	hooksEngine, err := hooks.Load(a.dataDir, filepath.Join(workspace, ".agent"))
	if err != nil {
		return nil, fmt.Errorf("load hooks: %w", err)
	}
	if hooksEngine.HasHooks(hooks.EventPreToolUse) {
		logger.Debug("hooks.active")
	}

	// 7. Skills：内置 + 用户级 + 项目级
	skillsReg, err := skills.New(filepath.Join(a.dataDir, "skills"), filepath.Join(workspace, ".agent", "skills"))
	if err != nil {
		return nil, fmt.Errorf("load skills: %w", err)
	}
	logger.Debug("skills.loaded", zap.Int("count", len(skillsReg.List())))

	// 8. 记忆
	memoryMgr := memory.NewManager(storage.NewMemoryRepo(db))

	// 9. 插件：内置 + 用户级 + 项目级
	pluginReg, err := plugin.New(filepath.Join(a.dataDir, "plugins"), filepath.Join(workspace, ".agent", "plugins"))
	if err != nil {
		return nil, fmt.Errorf("load plugins: %w", err)
	}
	logger.Debug("plugins.loaded", zap.Int("count", len(pluginReg.List())))

	// 10. 旧版预设仓库：仅用于已有会话兼容，不再种子化内置预设。
	presetRepo := storage.NewPresetRepo(db)

	// 11. 工具注册表：内置六件套 + 记忆/技能
	runResultRepo := storage.NewRunResultRepo(db)
	if err := runResultRepo.PruneFileSnapshots(context.Background(), time.Now()); err != nil {
		logger.Warn("snapshots.cleanup_failed", zap.String("error_type", fmt.Sprintf("%T", err)))
	}
	toolReg := tools.NewRegistry()
	a.toolReg = toolReg
	projectMapCache := workspacepkg.NewProjectMapCache()
	projectMapExplorer := workspacepkg.NewProjectMapExplorer(a.dataDir, projectMapCache, provider.EstimateTextTokens)
	projectMapExplorer.SetErrorHandler(func(err error) {
		if errors.Is(err, context.Canceled) || errors.Is(err, workspacepkg.ErrWorkspaceIdentityInvalid) {
			return
		}
		logger.Warn("project_map.refresh_failed", zap.String("error_type", fmt.Sprintf("%T", err)))
	})
	if err := registerBuiltinTools(toolReg, workspace, skillsReg, memoryMgr, runResultRepo, settings, projectMapCache, a.hostProbe); err != nil {
		return nil, fmt.Errorf("register builtin tools: %w", err)
	}

	// 12. 运行期配置 + 审批 + 引擎
	approval := tools.NewApprovalManager(bus)
	convRepo := storage.NewConversationRepo(db)
	taskPolicy := storage.TaskPolicy{
		Terminal: workitem.DecideTaskTerminal, Operation: workitem.DecideTaskOperation,
		Settlement: workitem.DecideTaskSettlement, Review: workitem.DecideTaskOperationReview,
		Reconciliation: workitem.DecideTaskWorkspaceReconciliation,
	}
	planRepo := storage.NewPlanRepo(db, taskPolicy)
	runRepo := storage.NewRunRepo(db, taskPolicy)
	projectRepo := storage.NewProjectRepo(db)
	workspaceManager := workspacepkg.NewManager(projectRepo, convRepo)
	workspaceRootRepo := storage.NewWorkspaceRootRepo(db)
	workspaceResolver := workspacepkg.NewResolverWithProjects(convRepo, projectRepo, workspace, workspaceRootRepo)
	conversationTaskRepo := storage.NewConversationTaskRepo(db, taskPolicy)
	workItemRepo := storage.NewWorkItemRepo(db, taskPolicy)
	workItemMgr := workitem.NewManager(workItemRepo, bus)
	a.convRepo = convRepo
	a.msgRepo = msgRepo
	a.planRepo = planRepo
	a.runRepo = runRepo
	a.runResultRepo = runResultRepo
	usageRepo := storage.NewUsageRepo(db)
	engine := agent.NewEngine(agent.EngineDeps{
		Logger: a.logs.logger,
		Bus:    bus, Registry: registry,
		ConvRepo: convRepo, MsgRepo: msgRepo, RunRepo: runRepo,
		UsageRepo: usageRepo,
		OnUsageCommitted: func(attempt *storage.UsageAttempt) {
			if attempt != nil && attempt.OwnerConversationID != "" && attempt.Revision > 0 {
				bus.Publish("chat:event", events.StreamEvent{
					ConversationID:  attempt.OwnerConversationID,
					RunID:           attempt.RunID,
					Type:            events.EventConversationObservabilityChanged,
					Payload:         events.ConversationObservabilityChangedPayload{RequestID: attempt.ID, Revision: attempt.Revision},
					Timestamp:       time.Now().UnixMilli(),
					OmitDiagnostics: true,
				})
			}
		},
		ToolReg: toolReg, Approval: approval,
		Hooks: hooksEngine, Skills: skillsReg, Plugins: pluginReg,
		PresetRepo: presetRepo, Memory: memoryMgr,
		Settings: settings, Workspace: workspace,
		RuntimeInfo:      currentRuntimeInfo(),
		HostCapabilities: a.hostProbe.Snapshot,
		Lifecycle:        a.lifecycle,
		Resolver:         workspaceResolver,
		ProjectMapStatus: func(ctx context.Context, currentWorkspace string) (workspacepkg.ProjectMapStatus, bool) {
			status, err := projectMapExplorer.Status(ctx, currentWorkspace)
			return status, err == nil && status.Exists
		},
		WorkTasks:                  workItemMgr,
		TaskRepo:                   conversationTaskRepo,
		EnableConversationProgress: true,
	})
	a.engine = engine

	// 13. task / task_batch 工具（依赖引擎）
	subagentSpawner := agent.NewSubagentSpawner(engine, convRepo, msgRepo, bus)
	taskTool, err := subagentSpawner.TaskTool()
	if err != nil {
		return nil, fmt.Errorf("create task tool: %w", err)
	}
	if err := toolReg.Register(tools.Entry{Name: "task", Risk: tools.RiskMedium, Tool: taskTool}); err != nil {
		return nil, err
	}
	batchTool, err := subagentSpawner.BatchTool()
	if err != nil {
		return nil, fmt.Errorf("create task_batch tool: %w", err)
	}
	if err := toolReg.Register(tools.Entry{Name: "task_batch", Risk: tools.RiskMedium, Tool: batchTool}); err != nil {
		return nil, err
	}

	// 13.5 会话任务清单工具自行持久化工作项变更。
	taskCreateTool, err := builtin.NewTaskCreate(workItemMgr)
	if err != nil {
		return nil, fmt.Errorf("create TaskCreate tool: %w", err)
	}
	taskListTool, err := builtin.NewTaskList(workItemMgr)
	if err != nil {
		return nil, fmt.Errorf("create TaskList tool: %w", err)
	}
	taskGetTool, err := builtin.NewTaskGet(workItemMgr)
	if err != nil {
		return nil, fmt.Errorf("create TaskGet tool: %w", err)
	}
	taskUpdateTool, err := builtin.NewTaskUpdate(workItemMgr)
	if err != nil {
		return nil, fmt.Errorf("create TaskUpdate tool: %w", err)
	}
	taskCompleteTool, err := builtin.NewTaskComplete(workItemMgr)
	if err != nil {
		return nil, fmt.Errorf("create TaskComplete tool: %w", err)
	}
	for _, entry := range []tools.Entry{
		{Name: "TaskCreate", Risk: tools.RiskLow, Tool: taskCreateTool, Effect: tools.EffectNone},
		{Name: "TaskList", Risk: tools.RiskLow, Tool: taskListTool, Effect: tools.EffectNone},
		{Name: "TaskGet", Risk: tools.RiskLow, Tool: taskGetTool, Effect: tools.EffectNone},
		{Name: "TaskUpdate", Risk: tools.RiskLow, Tool: taskUpdateTool, Effect: tools.EffectNone},
		{Name: "TaskComplete", Risk: tools.RiskLow, Tool: taskCompleteTool, Effect: tools.EffectNone},
	} {
		if err := toolReg.Register(entry); err != nil {
			return nil, err
		}
	}

	// 14. Worktree 隔离工具
	wtMgr := agent.NewWorktreeManager(workspace, storage.NewWorktreeRepo(db))
	subagentSpawner.UseWorktrees(wtMgr)
	wtMgr.CleanupStale(context.Background(), 24*time.Hour)
	reviewTool, err := wtMgr.ReviewTool()
	if err != nil {
		return nil, fmt.Errorf("create worktree_review tool: %w", err)
	}
	mergeTool, err := wtMgr.MergeTool()
	if err != nil {
		return nil, fmt.Errorf("create worktree_merge tool: %w", err)
	}
	discardTool, err := wtMgr.DiscardTool()
	if err != nil {
		return nil, fmt.Errorf("create worktree_discard tool: %w", err)
	}
	if err := toolReg.Register(tools.Entry{Name: "worktree_review", Risk: tools.RiskLow, Tool: reviewTool, Effect: tools.EffectNone}); err != nil {
		return nil, err
	}
	toolReg.Register(tools.Entry{Name: "worktree_merge", Risk: tools.RiskHigh, Tool: mergeTool})
	toolReg.Register(tools.Entry{Name: "worktree_discard", Risk: tools.RiskHigh, Tool: discardTool})

	// 15. 插件工具（manifest 风险级进入统一门面）。启停、重载与固化都走同一同步入口，
	// 停用或移除会删除旧工具，同名换版会替换注册项并使旧守卫失效。
	syncPluginTools := func() error {
		entries := make([]tools.Entry, 0)
		for _, p := range pluginReg.EnabledPlugins() {
			tl, err := plugin.NewInvokableTool(p)
			if err != nil {
				return fmt.Errorf("build plugin %s: %w", p.Name, err)
			}
			entries = append(entries, tools.Entry{Name: p.Name, Identity: "plugin:" + p.Name, Version: p.Version, Risk: tools.RiskLevel(p.RiskLevel), Tool: tl})
		}
		if err := toolReg.ReplacePluginEntries(entries); err != nil {
			return fmt.Errorf("replace plugin tools: %w", err)
		}
		logger.Info("plugins.reloaded", zap.Int("tool_count", len(toolReg.Names())))
		return nil
	}
	if err := syncPluginTools(); err != nil {
		return nil, err
	}

	// 16. 创造模式元工具 + staging 生命周期
	userPluginsDir := filepath.Join(a.dataDir, "plugins")
	pluginCreator := plugin.NewCreator(userPluginsDir, filepath.Join(workspace, ".agent", "plugins"), pluginReg, toolReg, approval, bus)
	pluginCreator.OnSolidify = func(string) error { return syncPluginTools() }
	if err := pluginCreator.CleanStaging(); err != nil {
		logger.Warn("staging.cleanup_failed", zap.String("error_type", fmt.Sprintf("%T", err)))
	}
	createTool, testTool, registerTool, err := pluginCreator.Tools()
	if err != nil {
		return nil, fmt.Errorf("create creator tools: %w", err)
	}
	toolReg.Register(tools.Entry{Name: "create_tool", Risk: tools.RiskMedium, Tool: createTool})
	toolReg.Register(tools.Entry{Name: "test_tool", Risk: tools.RiskHigh, Tool: testTool})
	toolReg.Register(tools.Entry{Name: "register_tool", Risk: tools.RiskHigh, Tool: registerTool})

	// 17. PTC 运行时
	ptcTool, err := ptc.NewRunProgramTool(nil)
	if err != nil {
		return nil, fmt.Errorf("create run_program tool: %w", err)
	}
	toolReg.Register(tools.Entry{Name: "run_program", Risk: tools.RiskMedium, Tool: ptcTool, Effect: tools.EffectNone})

	// 18. MCP Host（仅构造；Start 延后到 Run）
	mcpRepo := storage.NewMCPServerRepo(db)
	a.mcpManager = mcp.NewManager(mcpRepo, toolReg, a.logs.logger.Named("mcp"))

	// 19. RAG 知识库
	ragRepoMain := storage.NewRAGRepo(db)
	ragStore := rag.NewStore(
		storage.NewDocumentRepo(db), storage.NewChunkRepo(db), ragRepoMain, bus, a.logs.logger.Named("rag"),
		func(ctx context.Context, modelRef string) (provider.Embedder, error) {
			currentRef, err := ragRepoMain.CurrentEmbeddingModel(ctx)
			if err != nil {
				return nil, fmt.Errorf("读取当前嵌入模型: %w", err)
			}
			return provider.NewEmbedderFromRef(ctx, providerRepoMain, modelRef, currentRef)
		},
	)
	if _, err := ragStore.RecoverInterruptedImports(context.Background()); err != nil {
		return nil, fmt.Errorf("recover interrupted rag imports: %w", err)
	}
	knowledgeTool, err := builtin.NewKnowledgeSearch(ragStore)
	if err != nil {
		return nil, fmt.Errorf("create knowledge_search tool: %w", err)
	}
	toolReg.Register(tools.Entry{Name: "knowledge_search", Risk: tools.RiskLow, Tool: knowledgeTool, Effect: tools.EffectNone})
	ragService := services.NewRAGService(ragStore, bus, a.lifecycle, func(ctx context.Context, modelRef, currentRef string) error {
		return provider.ValidateEmbeddingModelRef(ctx, providerRepoMain, modelRef, currentRef)
	})

	// 20.5 Artifacts 产物（M5）：管理器 + save_artifact 工具（medium 风险）
	artifactMgr := artifact.NewManager(storage.NewArtifactRepo(db), bus)
	saveArtifactTool, err := builtin.NewSaveArtifact(artifactMgr)
	if err != nil {
		return nil, fmt.Errorf("create save_artifact tool: %w", err)
	}
	toolReg.Register(tools.Entry{Name: "save_artifact", Risk: tools.RiskMedium, Tool: saveArtifactTool, Effect: tools.EffectNone})
	artifactService := services.NewArtifactServiceWithLifecycle(artifactMgr, msgRepo, a.lifecycle)
	runResultService := services.NewRunResultServiceWithLifecycle(runRepo, runResultRepo, storage.NewArtifactRepo(db), msgRepo, storage.NewTrajectoryRepo(db), planRepo, workItemRepo, conversationTaskRepo, a.lifecycle, workspaceResolver, logger.Named("snapshots"))

	// 20.55 文档生成：领域引擎与工具注册后置到 artifactMgr 可用之后。
	libreOfficePath, err := settings.Get(context.Background(), "docgen.libreoffice_path")
	if err != nil {
		return nil, fmt.Errorf("读取 LibreOffice 路径配置: %w", err)
	}
	pythonPath, err := settings.Get(context.Background(), "docgen.python_path")
	if err != nil {
		return nil, fmt.Errorf("读取 Python 路径配置: %w", err)
	}
	docgenEngine := docgen.NewEngine(docgen.Config{LibreOfficePath: libreOfficePath, PythonPath: pythonPath, Runner: managedCommandRunner{}})
	createArtifact := func(ctx context.Context, conversationID, runID, artifactType, title, content string) (string, error) {
		created, err := artifactMgr.Create(ctx, conversationID, runID, artifactType, title, content)
		if err != nil {
			return "", err
		}
		if created == nil {
			return "", fmt.Errorf("创建产物失败：空产物")
		}
		return created.ID, nil
	}
	documentRenderTool, err := builtin.NewDocumentRender(workspace, docgenEngine, runResultRepo.AddFile, createArtifact)
	if err != nil {
		return nil, fmt.Errorf("创建 document_render 工具: %w", err)
	}
	if err := toolReg.Register(tools.Entry{
		Name: "document_render", Identity: "document_render", Version: "1", Risk: tools.RiskMedium,
		Effect: tools.EffectReported, PostExecutionReview: tools.PostExecutionReviewNever,
		Tool: documentRenderTool, ValidateInput: builtin.NewDocumentRenderValidator(workspace, docgenEngine).ValidateInput,
	}); err != nil {
		return nil, fmt.Errorf("注册 document_render 工具: %w", err)
	}
	if enabled, err := settings.Get(context.Background(), "tool.document_render.enabled"); err != nil {
		return nil, fmt.Errorf("读取 document_render 开关: %w", err)
	} else if enabled == "false" {
		toolReg.SetEnabled("document_render", false)
	}

	// 20.6 多模型对比（M5）：影子会话 fan-out + 接力
	compareService := services.NewCompareService(engine, convRepo, msgRepo, a.lifecycle)

	// 20. 用量与成本
	priceRepo := storage.NewPriceRepo(db)
	if err := priceRepo.SeedBuiltinPrices(context.Background(), storage.BuiltinModelPrices()); err != nil {
		return nil, fmt.Errorf("seed model prices: %w", err)
	}
	usageService := services.NewUsageService(usageRepo, priceRepo, a.lifecycle)

	logger.Debug("tools.registered", zap.Int("count", len(toolReg.Names())))
	a.startupStage("tools_ready", zap.Int("tool_count", len(toolReg.Names())))

	// 21. 核心服务
	mcpService := services.NewMCPService(a.mcpManager, mcpRepo, a.lifecycle)
	chatService := services.NewChatServiceWithPlanGuard(engine, convRepo, msgRepo, workspaceResolver, planRepo, a.lifecycle)
	services.ConfigureDesktopChatRunner(chatService, agent.NewDesktopChatRunner(engine))
	services.ConfigureConversationTasks(chatService, conversationTaskRepo, bus, runRepo)
	services.ConfigureConversationObservability(chatService, usageRepo, registry)
	projectService := services.NewProjectService(workspaceManager, workspaceResolver, a.lifecycle)
	projectService.ConfigureProjectContext(projectMapExplorer, storage.NewProjectContextRepo(db), settings)
	projectService.ConfigureHostCapabilities(a.hostProbe)
	a.projectService = projectService
	services.ConfigureFullAccessStorage(chatService, projectService, projectRepo, runRepo, bus)
	toolReg.OnChange(chatService.RecheckFullAccessSessions)
	a.chatService = chatService
	planService := services.NewPlanService(engine, planRepo, runRepo, convRepo, workspaceResolver, toolReg, providerRepoMain, bus, a.logs.logger.Named("plan"), a.lifecycle)
	goalRepo := storage.NewGoalRepo(db)
	services.ConfigureChatGoalGuard(chatService, goalRepo)
	queueRepo := storage.NewChatInputQueueRepo(db, msgRepo)
	a.chatQueueManager = services.ConfigureChatQueueService(chatService, queueRepo, runRepo, planRepo, goalRepo, a.lifecycle, bus, a.logs.logger)
	goalEngine := agent.NewGoalEngine(engine, goalRepo, nil, a.lifecycle)
	goalEngine.SetEvidenceCollector(agent.NewStorageEvidenceCollector(db))
	goalService := services.NewGoalServiceWithAdmission(engine, goalEngine, goalRepo, projectRepo, convRepo, workspaceResolver, toolReg, providerRepoMain, a.lifecycle)

	// 22. 后台任务管理器（OS 系统通知经 notify.Show；M5 起替换原 log 占位）
	//     + 调度器（仅构造；Start 延后到 Run）。
	// notify.Show 返回 error，包一层适配 task.Notifier（无返回值）；推送失败降级为日志。
	taskRepoMain := storage.NewTaskRepo(db)
	taskManager := task.NewManager(engine, taskRepoMain, convRepo, msgRepo, bus, a.logs.logger.Named("task"), func(title, body string) {
		if err := notify.Show(title, body); err != nil {
			logger.Warn("notify.failed", zap.String("error_type", fmt.Sprintf("%T", err)))
		}
	}, a.lifecycle)
	a.scheduler = task.NewScheduler(taskManager, taskRepoMain, convRepo)
	taskService := services.NewTaskService(taskManager, a.scheduler, taskRepoMain, a.lifecycle)

	// 23. IM 远程控制（仅构造；Start 延后到 Run）
	a.imManager = remote.New(remote.Deps{
		Logger:     a.logs.logger.Named("remote"),
		Channels:   storage.NewIMChannelRepo(db),
		Bindings:   storage.NewIMBindingRepo(db),
		ConvRepo:   convRepo,
		TaskRepo:   taskRepoMain,
		Settings:   settings,
		Dispatcher: taskManager,
		Bus:        bus,
	})
	imService := services.NewIMService(a.imManager, storage.NewIMChannelRepo(db), storage.NewIMBindingRepo(db), a.lifecycle)

	// 24. 其余服务 + 轨迹记录器（仅构造；Start 延后到 Run）
	configService := services.NewConfigService(providerRepoMain, settings, presetRepo, registry, a.lifecycle)
	configService.ConfigureHostCapabilities(a.hostProbe)
	configService.OnAttachmentStorageChanged = func(config storage.AttachmentStorageConfig) error {
		return msgRepo.SetAttachmentStorage(attachmentStore, config.LocalRoot)
	}
	configService.OnChanged = chatService.RecheckFullAccessSessions
	oauthManager.ConfigureChanged(chatService.RecheckFullAccessSessions)
	configService.ConfigureProviderAuth(oauthManager.Revoke)
	providerAuthService := services.NewProviderAuthService(providerRepoMain, registry, oauthManager, a.lifecycle)
	providerAuthService.ConfigureChanged(chatService.RecheckFullAccessSessions)
	a.providerAuthService = providerAuthService
	companionService := services.NewCompanionService(configService, a.lifecycle)
	companionService.ConfigureCompanionChat(chatService, func() (string, error) {
		return a.FirstModelRef(context.Background())
	})
	a.companionService = companionService
	browserService := services.NewBrowserServiceWithSurface(a.browserManager, a.browserSurface, a.logs.logger.Named("browser"), a.lifecycle)
	skillService := services.NewSkillService(skillsReg, storage.NewSettingsRepo(db), a.lifecycle)
	if err := skillService.ApplyPersistedState(); err != nil {
		logger.Warn("skills.restore_failed", zap.String("error_type", fmt.Sprintf("%T", err)))
	}
	memoryService := services.NewMemoryService(memoryMgr, a.lifecycle)
	fileService := services.NewFileServiceWithLifecycle(workspace, workspaceResolver, a.lifecycle)
	pluginService := services.NewPluginService(pluginReg, storage.NewSettingsRepo(db), userPluginsDir, filepath.Join(workspace, ".agent", "plugins"), a.lifecycle)
	pluginService.OnReload = func() error {
		if err := syncPluginTools(); err != nil {
			return err
		}
		chatService.RecheckFullAccessSessions()
		return nil
	}
	if err := pluginService.ApplyPersistedState(); err != nil {
		logger.Warn("plugins.restore_failed", zap.String("error_type", fmt.Sprintf("%T", err)))
	}

	trajRepo := storage.NewTrajectoryRepo(db)
	a.recorder = trajectory.NewRecorder(trajRepo, a.logs.logger.Named("trajectory"))
	trajectoryService := services.NewTrajectoryService(trajRepo, a.logs.level, filepath.Join(a.dataDir, logDirectory), a.lifecycle)

	a.services = []application.Service{
		application.NewService(chatService),
		application.NewService(projectService),
		application.NewService(planService),
		application.NewService(goalService),
		application.NewService(taskService),
		application.NewService(configService),
		application.NewService(providerAuthService),
		application.NewService(skillService),
		application.NewService(memoryService),
		application.NewService(fileService),
		application.NewService(trajectoryService),
		application.NewService(pluginService),
		application.NewService(mcpService),
		application.NewService(ragService),
		application.NewService(usageService),
		application.NewService(imService),
		application.NewService(artifactService),
		application.NewService(runResultService),
		application.NewService(compareService),
		application.NewService(companionService),
		application.NewService(browserService),
		application.NewService(&services.PingService{}),
	}
	logger.Info("startup.core_ready", zap.Int64("elapsed_ms", time.Since(startupStarted).Milliseconds()), zap.Int("tool_count", len(toolReg.Names())))
	return a, nil
}

// Bus 返回事件总线。
func (a *App) Bus() *eventbus.Bus { return a.bus }

// ConvRepo 返回会话 repo。
func (a *App) ConvRepo() *storage.ConversationRepo { return a.convRepo }

// MsgRepo 返回消息 repo。
func (a *App) MsgRepo() *storage.MessageRepo { return a.msgRepo }

// WailsServices 返回待注册的 Wails Service 清单。
func (a *App) WailsServices() []application.Service { return a.services }

// FirstModelRef 返回第一个可用（启用且配了模型）的模型引用 providerID::modelID。
// 无可用模型时返回引导性错误（headless 缺省选型与 GUI 提示共用）。
func (a *App) FirstModelRef(ctx context.Context) (string, error) {
	providers, err := storage.NewProviderRepo(a.db).List(ctx)
	if err != nil {
		return "", fmt.Errorf("list providers: %w", err)
	}
	for i := range providers {
		p := providers[i]
		if !p.Enabled {
			continue
		}
		models, err := a.registry.Models(p.ID)
		if err != nil {
			continue
		}
		for _, meta := range models {
			if meta.SupportsChat() {
				return agent.MakeModelRef(p.ID, meta.ID), nil
			}
		}
	}
	return "", errors.New("没有可用的模型：请先在设置中配置并启用 Provider")
}

// desktopFullAccessShellProbe 将平台探测结果适配为 Service 状态，并只把脱敏根因写入本机日志。
func desktopFullAccessShellProbe(logger *zap.Logger) func() (reasonCode, message string, retryable bool, err error) {
	return func() (reasonCode, message string, retryable bool, err error) {
		status := builtin.InspectFullAccessShell()
		if !status.Available && status.Err != nil {
			logger.Warn("full_access.shell_unavailable",
				zap.String("reason_code", status.ReasonCode),
				zap.String("cause_kind", "full_access_shell"),
				zap.String("error", storage.DiagnosticErrorText(status.Err)),
				zap.Strings("error_chain", storage.DiagnosticErrorChain(status.Err, 6)),
			)
		}
		return status.ReasonCode, status.Message, status.Retryable, status.Err
	}
}

// desktopApplicationOptions 保留 macOS Dock 与跨平台托盘生命周期：隐藏主窗口不等于退出应用。
func (a *App) desktopApplicationOptions() application.Options {
	return application.Options{
		Name:        "walle",
		Description: "本地优先的个人智能体工作台",
		Icon:        appIcon,
		Services:    a.services,
		Assets:      application.AssetOptions{Handler: assetHandler(a.assets)},
		Mac: application.MacOptions{
			ActivationPolicy: application.ActivationPolicyRegular,
			ApplicationShouldTerminateAfterLastWindowClosed: false,
		},
		Windows: application.WindowsOptions{DisableQuitOnLastWindowClosed: true},
		Linux:   application.LinuxOptions{DisableQuitOnLastWindowClosed: true},
	}
}

// Run 启动后台服务并运行 Wails GUI 窗口（阻塞至窗口关闭）。资产取自 Options.Assets。
func (a *App) Run() error { return a.RunWithContext(context.Background()) }

// RunWithContext 在给定上下文内运行 GUI；上下文取消时进入统一停机。
func (a *App) RunWithContext(ctx context.Context) (err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer func() {
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), defaultShutdownTimeout)
		defer shutdownCancel()
		if shutdownErr := a.Shutdown(shutdownCtx); shutdownErr != nil && err == nil {
			err = shutdownErr
		}
	}()

	a.startHostProbe(a.workspace)
	if err = a.startOperation(runCtx, a.scheduler.Start); err != nil {
		return fmt.Errorf("start scheduler: %w", err)
	}
	if a.projectService != nil {
		if err = a.startOperation(runCtx, a.projectService.StartProjectContext); err != nil {
			return fmt.Errorf("start project context explorer: %w", err)
		}
	}
	a.recorder.Start(a.bus)
	a.stopRecorder = a.recorder.Stop
	if err = a.startOperation(runCtx, a.imManager.Start); err != nil {
		return fmt.Errorf("start im manager: %w", err)
	}

	if a.assets == nil {
		a.logs.logger.Named("app").Warn("app.assets_missing")
	}
	app := application.New(a.desktopApplicationOptions())
	a.providerAuthService.ConfigureBrowser(app.Browser.OpenURL)

	// 事件桥：chat:event → 前端（断言 events.StreamEvent 后 Emit）；
	// companion:open-main 只承载主窗口定位指令，仍统一经 eventbus，不新增 StreamEvent 类型。
	eventsCh, unsub := a.bus.Subscribe("chat:event")
	bridgeDone := make(chan struct{})
	go func() {
		defer close(bridgeDone)
		for payload := range eventsCh {
			ev, ok := payload.(events.StreamEvent)
			if !ok {
				continue
			}
			a.companionService.ObserveStreamEvent(ev)
			app.Event.Emit("chat:event", ev)
		}
	}()
	companionCh, unsubCompanion := a.bus.Subscribe("companion:open-main")
	companionBridgeDone := make(chan struct{})
	go func() {
		defer close(companionBridgeDone)
		for payload := range companionCh {
			conversationID, ok := payload.(string)
			if !ok || conversationID == "" {
				continue
			}
			app.Event.Emit("companion:open-main", conversationID)
		}
	}()
	companionSettingsCh, unsubCompanionSettings := a.bus.Subscribe("companion:open-settings")
	companionSettingsBridgeDone := make(chan struct{})
	go func() {
		defer close(companionSettingsBridgeDone)
		for payload := range companionSettingsCh {
			app.Event.Emit("companion:open-settings", payload)
		}
	}()
	companionConversationCh, unsubCompanionConversation := a.bus.Subscribe("companion:conversation-changed")
	companionConversationBridgeDone := make(chan struct{})
	go func() {
		defer close(companionConversationBridgeDone)
		for payload := range companionConversationCh {
			conversationID, ok := payload.(string)
			if !ok || conversationID == "" {
				continue
			}
			app.Event.Emit("companion:conversation-changed", conversationID)
		}
	}()
	companionDesktopCh, unsubCompanionDesktop := a.bus.Subscribe("companion:desktop-observation-changed")
	companionDesktopBridgeDone := make(chan struct{})
	go func() {
		defer close(companionDesktopBridgeDone)
		for payload := range companionDesktopCh {
			state, ok := payload.(services.CompanionDesktopObservationDTO)
			if !ok {
				continue
			}
			app.Event.Emit("companion:desktop-observation-changed", state)
		}
	}()
	browserCh, unsubBrowser := a.bus.Subscribe("browser:changed")
	browserBridgeDone := make(chan struct{})
	go func() {
		defer close(browserBridgeDone)
		for payload := range browserCh {
			app.Event.Emit("browser:changed", payload)
		}
	}()
	a.stopEventBridge = func() {
		unsub()
		unsubCompanion()
		unsubCompanionSettings()
		unsubCompanionConversation()
		unsubCompanionDesktop()
		unsubBrowser()
		<-bridgeDone
		<-companionBridgeDone
		<-companionSettingsBridgeDone
		<-companionConversationBridgeDone
		<-companionDesktopBridgeDone
		<-browserBridgeDone
	}

	signalDone := make(chan struct{})
	defer close(signalDone)
	go func() {
		select {
		case <-runCtx.Done():
			shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), defaultShutdownTimeout)
			defer shutdownCancel()
			_ = a.Shutdown(shutdownCtx)
			app.Quit()
		case <-signalDone:
		}
	}()

	primaryScreen := app.Screen.GetPrimary()
	width, height := initialWindowSize(primaryScreen)
	options := application.WebviewWindowOptions{
		Title:                      "walle",
		Width:                      width,
		Height:                     height,
		MinWidth:                   minimumWindowWidth,
		MinHeight:                  minimumWindowHeight,
		BackgroundColour:           application.NewRGB(22, 22, 23),
		Screen:                     primaryScreen,
		URL:                        "/",
		DefaultContextMenuDisabled: true,
	}
	if runtime.GOOS == "darwin" {
		options.Mac.TitleBar = application.MacTitleBarHidden
		options.Mac.InvisibleTitleBarHeight = 32
	} else if runtime.GOOS == "windows" {
		configureWindowsWindowOptions(&options)
	} else {
		options.Frameless = true
	}
	window := app.Window.NewWithOptions(options)
	a.mainWindow = window
	a.browserSurface.BindWindow(window)
	if runtime.GOOS == "windows" {
		window.OnWindowEvent(wailsEvents.Common.WindowRuntimeReady, func(*application.WindowEvent) {
			window.Show()
		})
	}
	if err := services.ConfigureFullAccessShellProbe(a.chatService, desktopFullAccessShellProbe(a.logs.logger.Named("app"))); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		// 先绑定可信桌面路由，再由每次可用性查询动态探测 Shell；瞬时失败不会永久关闭入口。
		if err := services.EnableDesktopFullAccess(a.chatService, desktopFullAccessConfirmation(window)); err != nil {
			return err
		}
		if err := services.EnableDesktopFullAccessSessions(a.chatService); err != nil {
			return err
		}
	}
	// 启动时记录一次不可用根因；失败结果不会被缓存，前端仍可在打开菜单时重试。
	_ = a.chatService.GetFullAccessAvailability()

	var trayController *windowTrayController
	companion := newCompanionWindowController(app, a.bus, a.companionService, a.logs.logger.Named("app"), func() {
		if trayController != nil {
			trayController.showWindow()
		}
	})
	trayController = attachSystemTray(app, window, companion.Toggle)
	a.startupStage("window_created")
	var backgroundStartOnce sync.Once
	app.Event.OnApplicationEvent(wailsEvents.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		backgroundStartOnce.Do(func() {
			if err := a.startBackgroundServices(runCtx); err != nil {
				a.startupStage("background_skipped", zap.String("error_type", fmt.Sprintf("%T", err)))
			}
		})
	})
	return app.Run()
}

// initialWindowSize 使用与 Wails 窗口选项一致的 DIP 工作区，避免高分屏下混用物理像素。
func initialWindowSize(screen *application.Screen) (int, int) {
	if screen == nil {
		return initialWindowWidth, initialWindowHeight
	}
	return fitInitialWindowDimension(initialWindowWidth, minimumWindowWidth, screen.WorkArea.Width),
		fitInitialWindowDimension(initialWindowHeight, minimumWindowHeight, screen.WorkArea.Height)
}

func fitInitialWindowDimension(preferred, minimum, workArea int) int {
	if workArea <= 0 {
		return preferred
	}
	// 小屏保留约一成的桌面空间；极低分辨率仍与 MinWidth/MinHeight 保持一致。
	return min(preferred, max(minimum, workArea*9/10))
}

func (a *App) startOperation(ctx context.Context, start func(context.Context) error) error {
	op, err := a.lifecycle.Begin(ctx)
	if err != nil {
		return err
	}
	defer op.Done()

	// 启动阶段受 Operation 的停机门控，启动成功后由运行上下文和组件 Stop 管理生命周期。
	serviceCtx, cancelService := context.WithCancel(ctx)
	stopStartupCancel := context.AfterFunc(op.Context, cancelService)
	err = start(serviceCtx)
	stopStartupCancel()
	if err == nil {
		err = op.Context.Err()
	}
	if err != nil {
		cancelService()
	}
	return err
}

// startupStage 记录相对本次装配起点的阶段耗时，不把核心初始化完成误报为前端可交互。
func (a *App) startupStage(event string, fields ...zap.Field) {
	if a == nil || a.logs == nil || a.startupStarted.IsZero() {
		return
	}
	fields = append(fields, zap.Int64("elapsed_ms", time.Since(a.startupStarted).Milliseconds()))
	a.logs.logger.Named("app").Debug("startup."+event, fields...)
}

// startBackgroundOperation 先登记生命周期 Operation 再异步派发，确保停机能够取消并等待真实收尾。
func (a *App) startBackgroundOperation(ctx context.Context, component string, start func(context.Context) error) error {
	if start == nil {
		return errors.New("background start is required")
	}
	op, err := a.lifecycle.Begin(ctx)
	if err != nil {
		return err
	}
	go func() {
		defer op.Done()
		if err := start(op.Context); err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, lifecycle.ErrStopping) {
			logger := zap.NewNop()
			if a.logs != nil {
				logger = a.logs.logger.Named("app")
			}
			logger.Warn("app.background_failed",
				zap.String("component", component),
				zap.String("error_type", fmt.Sprintf("%T", err)),
				zap.String("cause_kind", startupCauseKind(err)),
				zap.String("error", storage.DiagnosticErrorText(err)),
				zap.Strings("error_chain", storage.DiagnosticErrorChain(err, 6)),
			)
		}
	}()
	return nil
}

// startBackgroundServices 在 Wails 应用启动事件后一次性派发不阻塞首屏的外部连接与维护任务。
func (a *App) startBackgroundServices(ctx context.Context) error {
	a.startupStage("background_begin")
	if a.mcpManager != nil {
		if err := a.startBackgroundOperation(ctx, "mcp", func(ctx context.Context) error {
			started := time.Now()
			err := a.mcpManager.Start(ctx)
			fields := []zap.Field{zap.Int64("duration_ms", time.Since(started).Milliseconds())}
			if err != nil {
				fields = append(fields, zap.String("result", "failed"), zap.String("error_type", fmt.Sprintf("%T", err)))
			} else {
				fields = append(fields, zap.String("result", "succeeded"))
			}
			a.startupStage("mcp_finished", fields...)
			return err
		}); err != nil {
			return err
		}
	}
	return a.startTrajectoryMaintenance(ctx)
}

// startTrajectoryMaintenance 保留每次启动清理一次的策略，但不再让数据库维护阻塞窗口创建。
func (a *App) startTrajectoryMaintenance(ctx context.Context) error {
	if a.db == nil {
		return nil
	}
	return a.startBackgroundOperation(ctx, "trajectory", func(ctx context.Context) error {
		a.purgeTrajectory(ctx)
		a.startupStage("trajectory_finished")
		return nil
	})
}

// purgeTrajectory 在独立预算内清理过期轨迹；失败只影响诊断数据，不改变业务状态。
func (a *App) purgeTrajectory(ctx context.Context) {
	if a.db == nil {
		return
	}
	started := time.Now()
	purgeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	repo := storage.NewTrajectoryRepo(a.db)
	var purged int64
	var hasMore bool
	var err error
	for {
		result, batchErr := repo.PurgeOlderThanBatch(purgeCtx, trajectory.RetentionDays, 500)
		purged += result.Deleted
		hasMore = result.HasMore
		if batchErr != nil {
			err = batchErr
			break
		}
		if !hasMore {
			break
		}
	}
	fields := []zap.Field{
		zap.Int64("duration_ms", time.Since(started).Milliseconds()),
		zap.Int("retention_days", trajectory.RetentionDays),
		zap.Int64("count", purged),
		zap.Bool("has_more", hasMore),
	}
	logger := zap.NewNop()
	if a.logs != nil {
		logger = a.logs.logger.Named("trajectory")
	}
	if err != nil {
		logger.Warn("trajectory.purge_failed", append(fields,
			zap.String("error_type", fmt.Sprintf("%T", err)),
			zap.String("cause_kind", startupCauseKind(err)),
			zap.String("error", storage.DiagnosticErrorText(err)),
			zap.Strings("error_chain", storage.DiagnosticErrorChain(err, 6)),
		)...)
		return
	}
	if purged > 0 {
		logger.Info("trajectory.purged", fields...)
		return
	}
	logger.Debug("trajectory.purge_finished", fields...)
}

func startupCauseKind(err error) string {
	switch {
	case storage.DiagnosticErrorIs(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	case storage.DiagnosticErrorIs(err, context.Canceled):
		return "cancelled"
	default:
		return "unknown"
	}
}

func (a *App) startHostProbe(workspace string) {
	if a.hostProbe == nil {
		return
	}
	a.hostProbe.Start(context.Background())
	a.scheduleHostProbeForWorkspace(workspace)
}

func (a *App) scheduleHostProbeForWorkspace(workspace string) {
	if a.hostProbe == nil || strings.TrimSpace(workspace) == "" {
		return
	}
	a.hostProbe.ScheduleResolver(func() []string {
		detection, err := workspacepkg.DetectProjects(workspace)
		if err != nil {
			return nil
		}
		return workspacepkg.RequiredHostTools(detection)
	})
}

// RunOnce headless 单次对话：创建临时会话，跑一轮 prompt，delta 经 onDelta 实时回调，
// 返回助手回答全文。不启动 GUI 与后台服务（MCP/调度器/IM），供 cmd/walle run 使用。
func (a *App) RunOnce(ctx context.Context, prompt, modelRef, preset string, onDelta func(string)) (string, error) {
	return a.RunOnceWithWorkspace(ctx, prompt, modelRef, preset, "", onDelta)
}

// RunOnceWithWorkspace 为单次执行显式绑定工作区；空值表示仅使用文本能力。
func (a *App) RunOnceWithWorkspace(ctx context.Context, prompt, modelRef, preset, workspace string, onDelta func(string)) (string, error) {
	op, err := a.lifecycle.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer op.Done()
	ctx = op.Context
	// Headless 没有窗口就绪事件，保留原有启动维护语义；GUI 走后台维护路径。
	a.purgeTrajectory(ctx)
	probeWorkspace := strings.TrimSpace(workspace)
	if probeWorkspace == "" {
		probeWorkspace = a.workspace
	}
	a.startHostProbe(probeWorkspace)
	if strings.TrimSpace(prompt) == "" {
		return "", errors.New("提示词不能为空")
	}
	if _, _, err := agent.ParseModelRef(modelRef); err != nil {
		return "", fmt.Errorf("无效的模型引用 %q：应为 providerID::modelID", modelRef)
	}
	conv := &storage.Conversation{
		Title:         deriveConvTitle(prompt),
		ModelID:       modelRef,
		PresetID:      preset,
		WorkspaceMode: storage.WorkspaceUnbound,
	}
	if strings.TrimSpace(workspace) != "" {
		canonical, _, identity, err := workspacepkg.CanonicalizeDirectoryWithIdentity(workspace)
		if err != nil {
			return "", fmt.Errorf("无效的工作目录: %w", err)
		}
		conv.WorkspacePath = canonical
		conv.WorkspaceIdentity = identity
		conv.WorkspaceMode = storage.WorkspaceBound
	}
	if conv.PresetID == "" {
		conv.PresetID = "auto"
	}
	if err := a.convRepo.Create(ctx, conv); err != nil {
		return "", fmt.Errorf("创建对话: %w", err)
	}

	// 订阅 delta 事件（Run 之前订阅，避免漏首批增量）
	eventsCh, unsub := a.bus.Subscribe("chat:event")
	_, assistantMsg, done, err := a.engine.RunWithOptions(tools.WithoutApprovalPrompts(ctx), conv.ID, prompt, modelRef, preset, agent.RunOptions{Source: "cli"})
	if err != nil {
		unsub()
		return "", err
	}

	// delta 实时转发（尽力而为：总线慢消费者可能丢弃个别增量，终态以库内全文为准）
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for payload := range eventsCh {
			ev, ok := payload.(events.StreamEvent)
			if !ok || ev.MessageID != assistantMsg.ID || ev.Type != events.EventDelta {
				continue
			}
			if dp, ok := ev.Payload.(events.DeltaPayload); ok && onDelta != nil {
				onDelta(dp.Text)
			}
		}
	}()

	result := <-done
	unsub() // 关闭事件通道，令转发 goroutine 收尾
	wg.Wait()
	if result.Status != storage.StatusDone {
		if result.Err != nil {
			return "", fmt.Errorf("Run %s: %w", assistantMsg.RunID, result.PublicError())
		}
		return "", fmt.Errorf("执行未成功完成：%s", result.Status)
	}
	return a.lastAssistantText(ctx, conv.ID)
}

// Close 使用默认截止时间执行统一停机。
func (a *App) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), defaultShutdownTimeout)
	defer cancel()
	return a.Shutdown(ctx)
}

// Shutdown 幂等停止应用。超时只影响当前等待者，后台清理会继续，直到写入者结束再关库和解锁。
func (a *App) Shutdown(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	a.shutdownOnce.Do(func() {
		go a.runShutdown(ctx)
	})
	select {
	case <-a.shutdownDone:
		return a.shutdownErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (a *App) runShutdown(ctx context.Context) {
	cleanupCtx, cancel := context.WithTimeout(context.Background(), defaultShutdownTimeout)
	if deadline, ok := ctx.Deadline(); ok {
		cancel()
		cleanupCtx, cancel = context.WithDeadline(context.Background(), deadline)
	}
	defer cancel()

	var shutdownErr error
	if a.chatQueueManager != nil {
		a.chatQueueManager.BeginStop(cleanupCtx)
	}
	a.lifecycle.BeginStop(cleanupCtx)
	logger := zap.NewNop()
	if a.logs != nil {
		logger = a.logs.logger.Named("app")
		logger.Info("app.stopping")
	}
	if a.oauthManager != nil {
		a.oauthManager.Close()
	}
	if a.chatService != nil {
		shutdownErr = errors.Join(shutdownErr, services.StopDesktopFullAccess(a.chatService))
	}
	if a.hostProbe != nil {
		a.hostProbe.Stop()
	}
	if a.projectService != nil {
		a.projectService.StopProjectContext()
	}
	if a.scheduler != nil {
		a.scheduler.Stop()
	}
	if a.imManager != nil {
		if err := a.imManager.StopContext(cleanupCtx); err != nil {
			logger.Warn("app.shutdown_timeout", zap.String("component", "im"))
			_ = a.imManager.StopContext(context.Background())
		}
	}
	if a.mcpManager != nil {
		// 先取消在途连接尝试，避免后台 Start 自身阻塞停机等待；已发布连接仍在 Wait 后统一关闭。
		a.mcpManager.StopStarting()
	}
	if err := a.lifecycle.Wait(cleanupCtx); err != nil {
		logger.Warn("app.shutdown_timeout", zap.String("component", "operation"))
		_ = a.lifecycle.Wait(context.Background())
	}
	if a.mcpManager != nil {
		a.mcpManager.Stop()
	}
	if a.browserSurface != nil {
		a.browserSurface.UnbindWindow()
		if _, err := a.browserSurface.DetachSurface(cleanupCtx); err != nil {
			logger.Warn("app.shutdown_timeout", zap.String("component", "browser_surface"), zap.String("error_type", fmt.Sprintf("%T", err)))
		}
	}
	if a.browserManager != nil {
		if _, err := a.browserManager.Stop(cleanupCtx); err != nil {
			logger.Warn("app.shutdown_timeout", zap.String("component", "browser"), zap.String("error_type", fmt.Sprintf("%T", err)))
		}
	}
	if a.browserSurface != nil {
		a.browserSurface.DestroyHost()
	}
	if a.stopRecorder != nil {
		recorderCtx, recorderCancel := context.WithTimeout(context.Background(), defaultShutdownTimeout)
		if err := a.stopRecorder(recorderCtx); err != nil {
			logger.Warn("app.shutdown_timeout", zap.String("component", "recorder"))
			_ = a.stopRecorder(context.Background())
		}
		recorderCancel()
	}
	if a.stopEventBridge != nil {
		a.stopEventBridge()
	}
	if a.bus != nil {
		if n := a.bus.Dropped("chat:event"); n > 0 {
			logger.Warn("eventbus.deliveries_dropped", zap.Int64("count", n))
		}
	}
	if a.logs != nil {
		a.logs.close()
	}
	if a.db != nil {
		shutdownErr = errors.Join(shutdownErr, a.db.Close())
	}
	a.shutdownErr = shutdownErr
	close(a.shutdownDone)
}

// assetHandler 前端资产处理器；assets 为 nil 时返回占位页（无资产模式）。
func assetHandler(assets fs.FS) http.Handler {
	if assets == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, err := io.WriteString(w, "<html><body><h1>walle</h1><p>前端资源缺失：请检查 resources/frontend。</p></body></html>")
			if err != nil {
				return
			}
		})
	}
	return application.AssetFileServerFS(assets)
}

// lastAssistantText 返回会话最后一条含文本的 assistant 消息全文，读取失败与空结果分开处理。
func (a *App) lastAssistantText(ctx context.Context, conversationID string) (string, error) {
	history, err := a.msgRepo.ListByConversation(ctx, conversationID)
	if err != nil {
		return "", fmt.Errorf("读取会话结果: %w", err)
	}
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].Message.Role != storage.RoleAssistant {
			continue
		}
		var sb strings.Builder
		for _, p := range history[i].Parts {
			if p.Type == storage.PartText {
				sb.WriteString(p.Content)
			}
		}
		if sb.Len() > 0 {
			return sb.String(), nil
		}
	}
	return "", nil
}

// deriveConvTitle 由 prompt 派生临时会话标题（前 30 字）。
func deriveConvTitle(prompt string) string {
	title := storage.ConversationTitle(prompt)
	if title == "" {
		return "headless 对话"
	}
	return title
}

// resolveWorkspace 解析全局 workspace：显式参数 > WALLE_WORKSPACE 环境变量 > 用户主目录。
func resolveWorkspace(explicit string) string {
	if explicit != "" {
		return explicit
	}
	if ws := os.Getenv("WALLE_WORKSPACE"); ws != "" {
		return ws
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return home
}

// registerBuiltinTools 注册内置工具（file/dir/grep/project_map/web/shell/skill/memory）。
func registerBuiltinTools(reg *tools.Registry, workspace string, skillsReg *skills.Registry, memoryMgr *memory.Manager, runResultRepo *storage.RunResultRepo, settings *storage.SettingsRepo, projectMapCache *workspacepkg.ProjectMapCache, hostProbe *hostprobe.Probe) error {
	fileRead, err := builtin.NewFileRead(workspace)
	if err != nil {
		return err
	}
	dirList, err := builtin.NewDirList(workspace)
	if err != nil {
		return err
	}
	grep, err := builtin.NewGrep(workspace)
	if err != nil {
		return err
	}
	projectMap, err := builtin.NewProjectMapWithGateAndCache(workspace, func(ctx context.Context) bool {
		if runContext, ok := tools.RunContextFrom(ctx); ok && runContext != nil {
			if runContext.Source == storage.RunSourceCompare || !runContext.WorkspaceBound {
				return false
			}
		}
		if settings == nil {
			return true
		}
		value, err := settings.Get(ctx, agent.ProjectContextEnhancementsSetting)
		if err == nil && strings.TrimSpace(value) == "0" {
			return false
		}
		experiment, err := settings.Get(ctx, workspacepkg.ProjectMapExperimentSetting)
		if err != nil {
			return true
		}
		gateWorkspace := workspace
		if runContext, ok := tools.RunContextFrom(ctx); ok && runContext != nil && strings.TrimSpace(runContext.Workspace) != "" {
			gateWorkspace = runContext.Workspace
		}
		identity, identityErr := workspacepkg.DirectoryIdentity(gateWorkspace)
		if identityErr != nil {
			return true
		}
		return workspacepkg.ResolveProjectContextVariant(identity, experiment) != workspacepkg.ProjectMapVariantControl
	}, projectMapCache)
	if err != nil {
		return err
	}
	webFetch, err := builtin.NewWebFetch()
	if err != nil {
		return err
	}
	fileWrite, err := builtin.NewFileWriteWithRecorder(workspace, runResultRepo.AddFile, runResultRepo.SaveOriginal)
	if err != nil {
		return err
	}
	shellExec, err := builtin.NewShellExecWithRecorderAndHost(workspace, runResultRepo, hostProbe)
	if err != nil {
		return err
	}
	loadSkill, err := builtin.NewLoadSkill(skillsReg)
	if err != nil {
		return err
	}
	saveMemory, err := builtin.NewSaveMemory(memoryMgr)
	if err != nil {
		return err
	}
	recallMemory, err := builtin.NewRecallMemory(memoryMgr)
	if err != nil {
		return err
	}

	entries := []tools.Entry{
		{Name: "file_read", Risk: tools.RiskLow, Tool: fileRead, Effect: tools.EffectNone},
		{Name: "dir_list", Risk: tools.RiskLow, Tool: dirList, Effect: tools.EffectNone},
		{Name: "grep", Risk: tools.RiskLow, Tool: grep, Effect: tools.EffectNone},
		{Name: "web_fetch", Risk: tools.RiskMedium, Tool: webFetch, Effect: tools.EffectNone},
		{Name: "file_write", Risk: tools.RiskHigh, Tool: fileWrite, Effect: tools.EffectReported},
	}
	for _, e := range entries {
		if err := reg.RegisterFullAccessBuiltin(e); err != nil {
			return err
		}
	}
	shellEntry := tools.Entry{Name: "shell_exec", Risk: tools.RiskHigh, Tool: shellExec, Effect: tools.EffectReported}
	if err := reg.RegisterAdmissionBuiltin(shellEntry, builtin.NewShellAdmission()); err != nil {
		return err
	}
	entries = []tools.Entry{
		{Name: "load_skill", Risk: tools.RiskLow, Tool: loadSkill, Effect: tools.EffectNone},
		{Name: "save_memory", Risk: tools.RiskMedium, Tool: saveMemory, Effect: tools.EffectNone},
		{Name: "recall_memory", Risk: tools.RiskLow, Tool: recallMemory, Effect: tools.EffectNone},
		{Name: "project_map", Identity: "builtin:project_map", Version: "1", Risk: tools.RiskLow, Effect: tools.EffectNone, Tool: projectMap, ValidateInput: builtin.ValidateProjectMapInput},
	}
	for _, e := range entries {
		if err := reg.Register(e); err != nil {
			return err
		}
	}
	return nil
}
