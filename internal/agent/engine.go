// Package agent 是 walle 的 Agent 运行时：基于 Eino ADK 的 ReAct 引擎、
// 子智能体派生（task / task_batch）、Git Worktree 隔离、多模型故障转移与上下文压缩。
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/gitdiff"
	"walle-agent/internal/hooks"
	"walle-agent/internal/hostprobe"
	"walle-agent/internal/lifecycle"
	"walle-agent/internal/memory"
	"walle-agent/internal/plan"
	"walle-agent/internal/plugin"
	"walle-agent/internal/provider"
	"walle-agent/internal/skills"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/workitem"
	workspacepkg "walle-agent/internal/workspace"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"
	"github.com/google/uuid"
	"go.uber.org/zap"
)

// ModelRefSeparator 是对话中引用模型的格式分隔符："providerID::modelID"。
const ModelRefSeparator = "::"

// defaultMaxIterations 是普通聊天 Run 的内部安全上限，不再由用户预设配置。
const defaultMaxIterations = 1000

const (
	documentRenderToolName  = "document_render"
	legacyFileInstruction   = "工作区文件的创建与编辑统一使用 file_write。局部修改用 oldText 指定唯一原文、content 指定替换片段。Shell 用于构建、测试和只读检查，不要通过脚本、重定向或原地替换命令改写交付文件。"
	documentFileInstruction = "文本工作区文件的创建与编辑统一使用 file_write；生成 Word（.docx）、Excel（.xlsx）、PDF、PowerPoint（.pptx）或结构化 HTML 文档时使用 `document_render`，传入符合内置 `document-authoring` 技能约定的结构化 JSON，不要通过 shell 脚本、Python 临时脚本或 base64 重定向拼造 Office 文件。Shell 用于构建、测试和只读检查，不要通过脚本、重定向或原地替换命令改写交付文件。生成的二进制文档不支持快照撤销与文本 diff，覆盖前请确认路径或使用 overwrite=true。"
)

// MakeModelRef 构造模型引用。
// MakeModelRef 构造模型引用 "providerID::modelID"。
func MakeModelRef(providerID, modelID string) string {
	return providerID + ModelRefSeparator + modelID
}

// ParseModelRef 解析模型引用。
func ParseModelRef(ref string) (providerID, modelID string, err error) {
	parts := strings.SplitN(ref, ModelRefSeparator, 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("invalid modelRef %q, expect providerID::modelID", ref)
	}
	return parts[0], parts[1], nil
}

// Preset 是随程序发布的能力预设定义。
type Preset struct {
	SchemaVersion  int                  `json:"schemaVersion"`
	ID             string               `json:"id"`
	Name           string               `json:"name"`
	Description    string               `json:"description"`
	Icon           string               `json:"icon"`
	Capabilities   []string             `json:"capabilities"`
	SystemPrompt   string               `json:"systemPrompt"`
	ModelRef       string               `json:"modelRef"`
	Tools          []string             `json:"tools"` // ["*"] 全部工具；空数组表示无工具；nil 仅用于旧版兼容或运行期收窄。
	PermissionMode tools.PermissionMode `json:"permissionMode"`
	Skills         []string             `json:"skills"`
	Entries        []string             `json:"entries"` // 允许发起的任务入口；nil 仅用于旧版兼容，表示全部允许。
	Builtin        bool                 `json:"builtin"`
	Selectable     bool                 `json:"selectable"`
	Order          int                  `json:"order"`
}

// 能力预设允许发起的任务入口。
const (
	PresetEntryPlan    = "plan"
	PresetEntryGoal    = "goal"
	PresetEntryCompare = "compare"
)

// AllowsEntry 判断预设是否允许发起指定任务入口；旧版 nil 保持全部允许。
func (p *Preset) AllowsEntry(entry string) bool {
	if p == nil || len(p.Entries) == 0 {
		return true
	}
	for _, allowed := range p.Entries {
		if allowed == entry {
			return true
		}
	}
	return false
}

// BuiltinPresets 返回随程序嵌入的内置预设定义。
func BuiltinPresets() []Preset {
	presets, err := LoadBuiltinPresets()
	if err != nil {
		panic(fmt.Sprintf("load builtin presets: %v", err))
	}
	return presets
}

// DefaultPreset 返回标准预设。
func DefaultPreset() *Preset {
	presets := BuiltinPresets()
	for i := range presets {
		if presets[i].ID == "standard" {
			return &presets[i]
		}
	}
	return &presets[0]
}

// Engine 是 walle 的 Agent 运行时（M2：基于 Eino ADK）。
type Engine struct {
	logger               *zap.Logger
	bus                  *eventbus.Bus
	registry             *provider.Registry
	convRepo             *storage.ConversationRepo
	msgRepo              *storage.MessageRepo
	runRepo              *storage.RunRepo
	usageRepo            *storage.UsageRepo
	onUsageCommitted     func(*storage.UsageAttempt)
	workTasks            *workitem.Manager
	taskRepo             *storage.ConversationTaskRepo
	toolReg              *tools.Registry
	approval             *tools.ApprovalManager
	fullAccessAuthority  *tools.FullAccessAuthority
	hooks                *hooks.Engine
	skills               *skills.Registry
	plugins              *plugin.Registry
	memory               *memory.Manager
	workspace            string
	runtimeInfo          RuntimeInfo
	hostCapabilities     func() hostprobe.Snapshot
	presets              map[string]*Preset
	presetRepo           *storage.PresetRepo
	settings             *storage.SettingsRepo // M6：故障转移链 / 上下文压缩等运行期配置
	modelFactory         func(providerID, modelID string) (model.ToolCallingChatModel, error)
	baselineCapture      func(context.Context, string, []string) (*plan.Baseline, error)
	resolver             *workspacepkg.Resolver
	projectMapStatus     func(context.Context, string) (workspacepkg.ProjectMapStatus, bool)
	lifecycle            *lifecycle.Manager
	conversationProgress bool
	flushBytes           int
	configGate           *ConversationConfigGate
	retrySleep           func(context.Context, time.Duration) error
	retryJitter          func(time.Duration) time.Duration
	modelRetryDelay      func(int, time.Duration) (time.Duration, bool)

	mu                 sync.Mutex
	active             map[string]string // conversationID → runID（同会话同时只允许一个活跃 Run）
	activeTokens       map[string]string
	activeReservations map[string]*ForegroundReservation
	foregroundSubs     map[int]chan ForegroundChange
	nextForegroundSub  int

	cancels          sync.Map // runID → context.CancelFunc
	taskPreparations sync.Map // taskRequestKey → preparation completion channel
}

// EngineDeps 引擎依赖。
type EngineDeps struct {
	// Logger 由应用实例注入，未配置时不输出诊断。
	Logger              *zap.Logger
	Bus                 *eventbus.Bus
	Registry            *provider.Registry
	ConvRepo            *storage.ConversationRepo
	MsgRepo             *storage.MessageRepo
	RunRepo             *storage.RunRepo
	UsageRepo           *storage.UsageRepo
	OnUsageCommitted    func(*storage.UsageAttempt)
	WorkTasks           *workitem.Manager
	TaskRepo            *storage.ConversationTaskRepo
	ToolReg             *tools.Registry
	Approval            *tools.ApprovalManager
	FullAccessAuthority *tools.FullAccessAuthority
	Hooks               *hooks.Engine
	Skills              *skills.Registry
	Plugins             *plugin.Registry
	PresetRepo          *storage.PresetRepo
	Memory              *memory.Manager
	Workspace           string
	// RuntimeInfo 是 GUI/CLI 共用的构建与平台事实；为空时省略运行环境简报。
	RuntimeInfo RuntimeInfo
	// HostCapabilities 返回宿主机 CLI 的安全快照；为空时省略工具摘要和项目能力提示。
	HostCapabilities func() hostprobe.Snapshot
	// Settings 运行期配置（M6：failover.* 故障转移链、context.* 上下文压缩）。
	Settings *storage.SettingsRepo
	// ModelFactory 测试注入点：非空时替代 Registry 创建模型。
	ModelFactory func(providerID, modelID string) (model.ToolCallingChatModel, error)
	// BaselineCapture 测试注入点：非空时替代默认的只读工作区基线采集。
	BaselineCapture func(context.Context, string, []string) (*plan.Baseline, error)
	// Lifecycle 登记 Run；为空时用于独立测试或不接入应用停机的场景。
	Lifecycle *lifecycle.Manager
	// Resolver 按会话持久状态解析有效根；为空时兼容应用级 workspace。
	Resolver *workspacepkg.Resolver
	// ProjectMapStatus 返回持久化地图的安全状态；为空时不在简报中注入地图状态。
	ProjectMapStatus           func(context.Context, string) (workspacepkg.ProjectMapStatus, bool)
	EnableConversationProgress bool
	ConversationConfigGate     *ConversationConfigGate
}

// NewEngine 创建执行引擎。
func NewEngine(d EngineDeps) *Engine {
	presets := make(map[string]*Preset)
	for _, p := range BuiltinPresets() {
		presets[p.ID] = &p
	}
	hooksEngine := d.Hooks
	if hooksEngine == nil {
		hooksEngine = hooks.Empty()
	}
	if d.Logger == nil {
		d.Logger = zap.NewNop()
	}
	fullAccessAuthority := d.FullAccessAuthority
	if fullAccessAuthority == nil {
		fullAccessAuthority = tools.NewFullAccessAuthority()
	}
	configGate := d.ConversationConfigGate
	if configGate == nil {
		configGate = NewConversationConfigGate()
	}
	if d.ToolReg != nil {
		_ = d.ToolReg.BindFullAccessAuthority(fullAccessAuthority)
	}
	return &Engine{
		logger:               d.Logger.Named("agent"),
		bus:                  d.Bus,
		registry:             d.Registry,
		convRepo:             d.ConvRepo,
		msgRepo:              d.MsgRepo,
		runRepo:              d.RunRepo,
		usageRepo:            d.UsageRepo,
		onUsageCommitted:     d.OnUsageCommitted,
		workTasks:            d.WorkTasks,
		taskRepo:             d.TaskRepo,
		toolReg:              d.ToolReg,
		approval:             d.Approval,
		fullAccessAuthority:  fullAccessAuthority,
		hooks:                hooksEngine,
		plugins:              d.Plugins,
		skills:               d.Skills,
		memory:               d.Memory,
		workspace:            d.Workspace,
		runtimeInfo:          d.RuntimeInfo,
		hostCapabilities:     d.HostCapabilities,
		presets:              presets,
		presetRepo:           d.PresetRepo,
		settings:             d.Settings,
		modelFactory:         d.ModelFactory,
		baselineCapture:      d.BaselineCapture,
		resolver:             d.Resolver,
		projectMapStatus:     d.ProjectMapStatus,
		lifecycle:            d.Lifecycle,
		conversationProgress: d.EnableConversationProgress,
		flushBytes:           2048,
		configGate:           configGate,
		retrySleep:           waitForRetry,
		retryJitter:          addRetryJitter,
		modelRetryDelay:      modelRetryDelay,
		active:               make(map[string]string),
		activeTokens:         make(map[string]string),
		activeReservations:   make(map[string]*ForegroundReservation),
		foregroundSubs:       make(map[int]chan ForegroundChange),
	}
}

// Preset 返回指定预设（不存在时返回标准预设）。
func (e *Engine) Preset(id string) *Preset {
	preset, err := e.ResolvePreset(context.Background(), id, "")
	if err == nil {
		return preset
	}
	return DefaultPreset()
}

// ResolvePreset 从当前配置解析本次预设，防止不可识别的预设静默扩大执行权限。
func (e *Engine) ResolvePreset(ctx context.Context, explicitID, conversationID string) (*Preset, error) {
	id := explicitID
	if id == "" {
		id = conversationID
	}
	if id == "" {
		id = "standard"
	}
	if preset := e.presets[id]; preset != nil {
		return preset, nil
	}
	if e.presetRepo != nil {
		stored, err := e.presetRepo.Get(ctx, id)
		if err == nil {
			switch tools.PermissionMode(stored.PermissionMode) {
			case tools.PermStrict, tools.PermBalanced, tools.PermAuto:
			default:
				return nil, fmt.Errorf("预设 %q 的审批模式无效，请重新选择能力预设", id)
			}
			return presetFromStorage(stored), nil
		}
		if !errors.Is(err, storage.ErrNotFound) {
			return nil, fmt.Errorf("读取预设 %q: %w", id, err)
		}
	}
	return nil, fmt.Errorf("预设 %q 不存在，请重新选择能力预设", id)
}

// presetFromStorage 把旧版存储预设转换为引擎形态，仅用于已有会话兼容。
func presetFromStorage(sp *storage.Preset) *Preset {
	return &Preset{
		ID:             sp.ID,
		Name:           sp.Name,
		Description:    "旧版预设，仅用于已有会话兼容",
		Capabilities:   []string{"旧版"},
		SystemPrompt:   sp.SystemPrompt,
		ModelRef:       sp.ModelID,
		Tools:          storage.UnmarshalTools(sp.ToolsJSON),
		PermissionMode: tools.PermissionMode(sp.PermissionMode),
		Skills:         storage.UnmarshalTools(sp.SkillsJSON),
		Builtin:        false,
		Selectable:     false,
		Order:          1000,
	}
}

// Approval 返回审批管理器（供 Service 层调用）。
func (e *Engine) Approval() *tools.ApprovalManager { return e.approval }

// BuildInstructionForTest 暴露 buildInstruction 供测试验证注入内容。
func (e *Engine) BuildInstructionForTest(presetID string) string {
	return e.buildInstruction(e.Preset(presetID))
}

// LockConversationConfig 为服务层提供与 Run 准备相同的会话配置门控。
func (e *Engine) LockConversationConfig(ctx context.Context, conversationID string) (func(), error) {
	if e == nil || e.configGate == nil {
		return func() {}, nil
	}
	return e.configGate.Lock(ctx, conversationID)
}

// IsBusy 返回会话是否有活跃 Run。
func (e *Engine) IsBusy(conversationID string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, ok := e.active[conversationID]
	return ok
}

// Cancel 取消指定 Run（等待中的审批自动拒绝）。
func (e *Engine) Cancel(runID string) {
	if v, ok := e.cancels.Load(runID); ok {
		v.(context.CancelFunc)()
	}
}

// RunResult 是一次 Run 的终态摘要（Goal 循环与后台任务据此推进）。
type RunResult struct {
	Status       string // done / cancelled / error
	InputTokens  int
	OutputTokens int
	Text         string
	Err          error
	notice       string
	StopReason   storage.RunStopReason
	FailureCode  storage.RunFailureCode
}

// RunOptions 是单次发送的运行期覆盖项；空值使用模型或会话默认值。
type RunOptions struct {
	ReasoningEffort       string
	Workspace             string // 子智能体独立 Worktree 的有效文件根
	WorkspaceOverride     bool   // 显式覆盖会话根；空值表示无目录
	WorkspaceBound        bool
	WorkspaceMode         string
	ProjectID             string
	ToolCeilings          map[string]tools.ToolCeiling
	PermissionCeiling     tools.PermissionMode
	ApprovalMode          tools.PermissionMode // 空值沿用预设默认审批档位
	Source                string
	ParentRunID           string
	PlanID                string
	PlanVersion           int
	PlanMode              bool              // 计划生成、细化与重新规划的强制只读边界
	ValidationCommands    map[string]string // 仅用于当前实施 Run 的已确认验证项
	EndpointID            string
	PinModel              bool // 固定数据出口和实际执行模型
	OmitLocalContext      bool // 对比只使用用户提供的共同上下文
	tokenBudget           *goalTokenBudget
	ValidateWorkspace     func(context.Context) error
	fullAccess            *fullAccessExecution
	TaskContinuation      *RunTaskContinuation
	origin                runOrigin
	segmentController     *runSegmentController
	maxIterations         int  // 包内测试入口；生产普通聊天固定使用 defaultMaxIterations。
	AllowTitleSummary     bool // 仅桌面普通发送可按用户设置概括首轮对话。
	AttachmentIDs         []string
	attachment            *attachmentTurn
	GoalID                string
	ScheduleTaskID        string
	workspaceIdentity     string
	previousTaskRunID     string
	conversationTaskID    string
	foregroundReservation *ForegroundReservation
	chatQueueClaim        *storage.ChatQueueRunClaim
	replayed              *bool
	taskAutoContinue      bool // 包内测试入口；控制 Task 模式失败后是否自动续跑。
	progressVersion       int
	stableInstructionOnly bool // 授权摘要只绑定稳定指令，跳过运行环境与项目上下文扫描。
}

// PreparedRun 是准备事务完成后交给共同执行入口的不可变执行输入。
type PreparedRun struct {
	RunID            string
	ModelRef         string
	ProviderID       string
	ModelID          string
	Conversation     *storage.Conversation
	UserMessage      *storage.Message
	AssistantMessage *storage.Message
	Preset           *Preset
	Options          RunOptions
	replayed         bool
}

func (e *Engine) beginRunOperation(ctx context.Context) (*lifecycle.Operation, error) {
	if e.lifecycle == nil {
		return &lifecycle.Operation{Context: ctx, FinishContext: context.Background()}, nil
	}
	return e.lifecycle.Begin(ctx)
}

// Run 执行一轮对话：发送用户消息，ADK 驱动 ReAct 循环。
// 同步返回创建的消息 ID 与完成通道；流式过程通过 chat:event 推送。
// 前台运行：同一会话同时只允许一个活跃 Run。
func (e *Engine) Run(ctx context.Context, conversationID, content, modelRef, presetID string) (*storage.Message, *storage.Message, <-chan RunResult, error) {
	return e.RunWithOptions(ctx, conversationID, content, modelRef, presetID, RunOptions{})
}

// RunWithOptions 执行一轮对话，并应用本次发送的运行期覆盖项。
func (e *Engine) RunWithOptions(ctx context.Context, conversationID, content, modelRef, presetID string, options RunOptions) (*storage.Message, *storage.Message, <-chan RunResult, error) {
	return e.run(ctx, conversationID, content, modelRef, presetID, nil, options, false)
}

// RunBackground 后台运行：不占用会话互斥位，可与前台 Run 并发。
// 供后台任务和定时任务使用。
func (e *Engine) RunBackground(ctx context.Context, conversationID, content, modelRef, presetID string) (*storage.Message, *storage.Message, <-chan RunResult, error) {
	return e.RunBackgroundWithOptions(ctx, conversationID, content, modelRef, presetID, RunOptions{})
}

// RunBackgroundWithOptions 保存本次后台触发的真实来源，后台不能取得普通会话续作资格。
func (e *Engine) RunBackgroundWithOptions(ctx context.Context, conversationID, content, modelRef, presetID string, options RunOptions) (*storage.Message, *storage.Message, <-chan RunResult, error) {
	if options.TaskContinuation != nil {
		return nil, nil, nil, fmt.Errorf("后台任务不能领取普通对话任务")
	}
	options.Source = storage.RunSourceTask
	return e.run(ctx, conversationID, content, modelRef, presetID, nil, options, true)
}

// RunWithPreset 同 Run，但直接指定预设（子智能体用：剔除 task 防递归）。
func (e *Engine) RunWithPreset(ctx context.Context, conversationID, content, modelRef string, preset *Preset) (*storage.Message, *storage.Message, <-chan RunResult, error) {
	return e.RunWithPresetAndOptions(ctx, conversationID, content, modelRef, preset, RunOptions{})
}

// RunWithPresetAndOptions 用已解析的预设和明确的执行范围启动 Run。
func (e *Engine) RunWithPresetAndOptions(ctx context.Context, conversationID, content, modelRef string, preset *Preset, options RunOptions) (*storage.Message, *storage.Message, <-chan RunResult, error) {
	return e.run(ctx, conversationID, content, modelRef, "", preset, options, false)
}

// run 是各 Run 变体的共同实现；preset 非空时优先使用。
func (e *Engine) run(ctx context.Context, conversationID, content, modelRef, presetID string, preset *Preset, options RunOptions, background bool) (_ *storage.Message, _ *storage.Message, _ <-chan RunResult, runErr error) {
	defer func() {
		if runErr != nil && options.fullAccess == nil {
			e.logPrepareFailure(runErr, "")
		}
	}()

	// 手动续作沿用“先串行化请求准备并查幂等、再占前台”的既有语义；队列项由租约唯一认领，不走提前回放。
	if options.TaskContinuation != nil {
		if background || options.PlanMode || (options.Source != "" && options.Source != storage.RunSourceChat) || e.workTasks == nil || e.runRepo == nil {
			return nil, nil, nil, fmt.Errorf("当前执行入口不能领取对话任务")
		}
		releasePreparation, prepErr := e.lockTaskPreparation(ctx, conversationID, options.TaskContinuation)
		if prepErr != nil {
			return nil, nil, nil, prepErr
		}
		defer releasePreparation()
		if options.chatQueueClaim == nil {
			existing, findErr := e.runRepo.FindTaskContinuation(ctx, conversationID, options.TaskContinuation.storageInput(), content)
			if findErr == nil {
				if options.replayed != nil {
					*options.replayed = true
				}
				return existing.UserMessage, existing.AssistantMessage, nil, nil
			}
			if !errors.Is(findErr, storage.ErrNotFound) {
				return nil, nil, nil, findErr
			}
		}
	}

	var reservation *ForegroundReservation
	release := func() {}
	started := false
	if !background {
		reserved, err := e.adoptOrReserveForeground(ctx, conversationID, options.foregroundReservation)
		if err != nil {
			return nil, nil, nil, err
		}
		reservation = reserved
		ctx = reservation.Context()
		release = func() { e.ReleaseForeground(reservation) }
		defer func() {
			if !started {
				release()
			}
		}()
	}

	op, err := e.beginRunOperation(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	ctx = op.Context
	defer func() {
		if !started {
			op.Done()
		}
	}()
	providerID, modelID, err := ParseModelRef(modelRef)
	if err != nil {
		return nil, nil, nil, err
	}
	if e.registry != nil {
		options.ReasoningEffort, err = e.registry.ResolveReasoningEffort(providerID, modelID, options.ReasoningEffort)
		if err != nil {
			return nil, nil, nil, err
		}
	}
	runID := newRunID()
	if reservation != nil {
		runID = reservation.RunID
	}
	ordinaryAttachmentRun := !background && !options.PlanMode && (options.Source == "" || options.Source == storage.RunSourceChat)
	if ordinaryAttachmentRun && options.TaskContinuation != nil {
		switch {
		case options.TaskContinuation.LegacyRunID != "":
			// legacy 首次续作会在准备事务中采用历史任务；来源由适配逻辑固定为 chat/legacy。
		case options.TaskContinuation.TaskID != "" && e.taskRepo != nil:
			task, taskErr := e.taskRepo.Get(ctx, conversationID, options.TaskContinuation.TaskID)
			ordinaryAttachmentRun = taskErr == nil && (task.Source == storage.ConversationTaskSourceChat || task.Source == storage.ConversationTaskSourceLegacy)
		default:
			ordinaryAttachmentRun = false
		}
	}
	if ordinaryAttachmentRun {
		turn, err := e.prepareAttachmentTurn(ctx, conversationID, providerID, modelID, content, options.AttachmentIDs, e.attachmentWorkspaceBound(ctx, conversationID, &options))
		if err != nil {
			return nil, nil, nil, err
		}
		var refs []storage.RunAttachmentRefInput
		if turn != nil {
			options.attachment = turn
			refs = append(refs, turn.refs...)
			options.AttachmentIDs = make([]string, 0, len(turn.refs))
			for _, ref := range turn.refs {
				options.AttachmentIDs = append(options.AttachmentIDs, ref.AttachmentID)
			}
			if len(turn.refs) > 0 {
				options.PinModel = true
			}
		}
		if options.fullAccess != nil && options.fullAccess.finalizeAttachments != nil {
			snapshot, err := options.fullAccess.finalizeAttachments(refs)
			if err != nil {
				return nil, nil, nil, err
			}
			options.fullAccess.authorization.SnapshotJSON = snapshot
		}
	} else if len(options.AttachmentIDs) > 0 {
		return nil, nil, nil, errors.New("附件仅支持普通对话")
	}
	releaseConfig, err := e.LockConversationConfig(ctx, conversationID)
	if err != nil {
		return nil, nil, nil, err
	}
	defer releaseConfig()

	conv, err := e.convRepo.Get(ctx, conversationID)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("conversation not found: %w", err)
	}
	options.ProjectID = conv.ProjectID
	if options.AllowTitleSummary {
		options.AllowTitleSummary = e.titleSummaryEnabled(ctx)
	}
	workspaceExplicit := options.WorkspaceOverride || options.Workspace != ""
	var workspaceErr error
	switch {
	case options.WorkspaceOverride:
		if options.Workspace == "" {
			options.WorkspaceBound = false
			options.WorkspaceMode = storage.WorkspaceUnbound
			break
		}
		canonical, _, err := workspacepkg.CanonicalizeDirectory(options.Workspace)
		if err != nil {
			workspaceErr = err
			break
		}
		options.Workspace = canonical
		options.WorkspaceBound = true
		options.WorkspaceMode = storage.WorkspaceBound
	case options.Workspace != "":
		canonical, _, err := workspacepkg.CanonicalizeDirectory(options.Workspace)
		if err != nil {
			workspaceErr = err
			break
		}
		options.Workspace = canonical
		options.WorkspaceBound = true
		options.WorkspaceMode = storage.WorkspaceBound
	case e.resolver != nil:
		effective, err := e.resolver.Resolve(ctx, conversationID)
		if err != nil {
			workspaceErr = err
			break
		}
		options.Workspace = effective.Path
		options.WorkspaceBound = effective.Mode != storage.WorkspaceUnbound
		options.WorkspaceMode = effective.Mode
		options.ProjectID = effective.ProjectID
	default:
		// 兼容独立测试与未接入 Resolver 的旧调用方；应用入口始终注入 Resolver。
		options.Workspace = e.workspace
		options.WorkspaceBound = e.workspace != ""
		if e.workspace != "" {
			canonical, _, err := workspacepkg.CanonicalizeDirectory(e.workspace)
			if err != nil {
				workspaceErr = err
				break
			}
			options.Workspace = canonical
			options.WorkspaceMode = storage.WorkspaceLegacy
		}
	}
	deferWorkspaceAdmission := func() bool {
		return e.deferWorkspaceAdmission(ctx, conversationID, &options)
	}
	if workspaceErr != nil {
		if !deferWorkspaceAdmission() {
			return nil, nil, nil, workspaceErr
		}
	} else {
		options.ValidateWorkspace = func(validateCtx context.Context) error {
			if err := validateCtx.Err(); err != nil {
				return err
			}
			if workspaceExplicit {
				if !options.WorkspaceBound {
					return nil
				}
				canonical, _, err := workspacepkg.CanonicalizeDirectory(options.Workspace)
				if err != nil {
					if ctxErr := validateCtx.Err(); ctxErr != nil {
						return ctxErr
					}
					return workspaceScopeOrInspectionError(err)
				}
				if canonical != options.Workspace {
					return wrapTaskScopeChanged(errors.New("主工作区路径或符号链接解析结果已变化"))
				}
				return nil
			}
			if e.resolver != nil {
				effective, err := e.resolver.Resolve(validateCtx, conversationID)
				if err != nil {
					if ctxErr := validateCtx.Err(); ctxErr != nil {
						return ctxErr
					}
					return workspaceScopeOrInspectionError(err)
				}
				if effective.Mode != options.WorkspaceMode || effective.Path != options.Workspace {
					return wrapTaskScopeChanged(errors.New("会话工作区绑定在运行期间已变化"))
				}
				return nil
			}
			if options.WorkspaceBound {
				canonical, _, err := workspacepkg.CanonicalizeDirectory(options.Workspace)
				if err != nil {
					if ctxErr := validateCtx.Err(); ctxErr != nil {
						return ctxErr
					}
					return workspaceScopeOrInspectionError(err)
				}
				if canonical != options.Workspace {
					return wrapTaskScopeChanged(errors.New("主工作区路径或符号链接解析结果已变化"))
				}
			}
			return nil
		}
		if e.workTasks != nil && (managesConversationTask(options) || options.PlanID != "") {
			if err := prepareTaskDirectory(&options); err != nil {
				if !deferWorkspaceAdmission() {
					return nil, nil, nil, err
				}
			}
		}
	}
	if preset == nil {
		preset, err = e.ResolvePreset(ctx, presetID, conv.PresetID)
		if err != nil {
			return nil, nil, nil, err
		}
	}
	preset, err = presetWithApprovalMode(preset, options.ApprovalMode)
	if err != nil {
		return nil, nil, nil, err
	}
	preset, err = e.applyPlanMode(preset, options)
	if err != nil {
		return nil, nil, nil, err
	}
	effectivePreset := *preset
	if e.resolver != nil || options.WorkspaceOverride {
		effectivePreset.Tools = e.toolReg.WhitelistForRegisteredWorkspace(preset.Tools, options.WorkspaceBound)
	}
	if options.ToolCeilings != nil {
		effectivePreset.Tools, err = e.toolReg.WhitelistForCeilings(effectivePreset.Tools, options.ToolCeilings)
		if err != nil {
			return nil, nil, nil, err
		}
	}
	if options.PermissionCeiling != "" {
		effectivePreset.PermissionMode = tools.StricterPermissionMode(effectivePreset.PermissionMode, options.PermissionCeiling)
	}
	preset = &effectivePreset
	if access := options.fullAccess; access != nil {
		if options.WorkspaceMode != storage.WorkspaceBound || options.Workspace != access.scope.Workspace || options.ProjectID != access.scope.ProjectID {
			return nil, nil, nil, errFullAccessChanged
		}
		if err := access.validateScope(ctx); err != nil {
			return nil, nil, nil, err
		}
		// Construct before the transaction and keep detached until commit succeeds.
		grant, err := e.newFullAccessGrant(runID, access)
		if err != nil {
			return nil, nil, nil, err
		}
		access.grant = grant
		options.ValidateWorkspace = func(validateCtx context.Context) error {
			if err := validateCtx.Err(); err != nil {
				return err
			}
			if err := access.validateScope(validateCtx); err != nil {
				if errors.Is(err, tools.ErrFullAccessScopeChanged) {
					grant.Revoke()
					access.onScopeChanged()
				}
				return err
			}
			return nil
		}
	}
	preset = e.presetWithProjectContextScope(ctx, preset, options)
	preset = e.presetWithDocumentRenderScope(preset, options)
	if access := options.fullAccess; access != nil {
		preset.Tools, err = e.toolReg.WhitelistForCeilingsIntersection(preset.Tools, access.scope.toolCeilings)
		if err != nil {
			return nil, nil, nil, err
		}
	}

	prepared, err := e.prepareRun(ctx, runID, conv, content, modelRef, providerID, modelID, preset, options)
	if err != nil {
		return nil, nil, nil, err
	}
	if prepared.replayed {
		if options.replayed != nil {
			*options.replayed = true
		}
		if options.fullAccess != nil && options.fullAccess.grant != nil {
			options.fullAccess.grant.Revoke()
			options.fullAccess.grant = nil
		}
		return prepared.UserMessage, prepared.AssistantMessage, nil, nil
	}
	return e.startPrepared(ctx, op, prepared, release, &started)
}

func (e *Engine) savedTaskWorkspace(ctx context.Context, conversationID string, continuation *RunTaskContinuation) (*storage.ConversationTask, error) {
	if continuation.TaskID != "" {
		return e.taskRepo.Get(ctx, conversationID, continuation.TaskID)
	}
	return e.taskRepo.GetByLegacyRun(ctx, conversationID, continuation.LegacyRunID)
}

func (e *Engine) deferWorkspaceAdmission(ctx context.Context, conversationID string, options *RunOptions) bool {
	if options.TaskContinuation == nil || options.fullAccess != nil || e.taskRepo == nil {
		return false
	}
	task, err := e.savedTaskWorkspace(ctx, conversationID, options.TaskContinuation)
	if err != nil {
		return false
	}
	options.Workspace = task.WorkspacePath
	options.WorkspaceBound = task.WorkspaceMode != storage.WorkspaceUnbound
	options.WorkspaceMode = task.WorkspaceMode
	options.ProjectID = task.ProjectID
	options.workspaceIdentity = task.WorkspaceIdentity
	savedProjectID, savedMode := task.ProjectID, task.WorkspaceMode
	savedPath, savedIdentity := task.WorkspacePath, task.WorkspaceIdentity
	options.ValidateWorkspace = func(validateCtx context.Context) error {
		if err := validateCtx.Err(); err != nil {
			return err
		}
		if e.resolver != nil {
			current, err := e.resolver.Resolve(validateCtx, conversationID)
			if err != nil {
				if ctxErr := validateCtx.Err(); ctxErr != nil {
					return ctxErr
				}
				return workspaceScopeOrInspectionError(err)
			}
			if current.ProjectID != savedProjectID || current.Mode != savedMode || current.Path != savedPath {
				return errTaskScopeChanged
			}
		}
		return validateSavedTaskWorkspace(validateCtx, savedPath, savedIdentity)
	}
	return true
}

func validateSavedTaskWorkspace(ctx context.Context, path, identity string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if path == "" {
		if identity != "" {
			return errTaskScopeChanged
		}
		return nil
	}
	current, err := TaskWorkspaceIdentity(path)
	if err != nil {
		return workspaceScopeOrInspectionError(err)
	}
	if current != identity {
		return errTaskScopeChanged
	}
	return nil
}

func (e *Engine) prepareRun(ctx context.Context, runID string, conv *storage.Conversation, content, modelRef, providerID, modelID string, preset *Preset, options RunOptions) (*PreparedRun, error) {
	prepared := &PreparedRun{
		RunID: runID, ModelRef: modelRef, ProviderID: providerID, ModelID: modelID,
		Conversation: conv, Preset: preset, Options: options,
	}
	if e.runRepo == nil {
		// 兼容未注入 RunRepo 的独立测试；应用入口始终使用事务准备。
		userMsg := &storage.Message{ConversationID: conv.ID, Role: storage.RoleUser, Status: storage.StatusDone}
		if err := e.msgRepo.Create(ctx, userMsg); err != nil {
			return nil, err
		}
		if err := e.msgRepo.AppendPart(ctx, &storage.MessagePart{MessageID: userMsg.ID, Type: storage.PartText, Content: content}); err != nil {
			return nil, err
		}
		assistantMsg := &storage.Message{ConversationID: conv.ID, Role: storage.RoleAssistant, Status: storage.StatusStreaming, RunID: runID}
		if err := e.msgRepo.Create(ctx, assistantMsg); err != nil {
			return nil, err
		}
		prepared.UserMessage, prepared.AssistantMessage = userMsg, assistantMsg
		return prepared, nil
	}

	source := options.Source
	if options.PlanMode && source != storage.RunSourceGoalCriteria {
		source = storage.RunSourcePlanGeneration
	} else if source == "" {
		source = storage.RunSourceChat
	}
	configJSON, err := json.Marshal(map[string]any{
		"reasoningEffort":  options.ReasoningEffort,
		"permissionMode":   preset.PermissionMode,
		"tools":            preset.Tools,
		"pinModel":         options.PinModel,
		"omitLocalContext": options.OmitLocalContext,
		"planMode":         options.PlanMode,
		"fullAccess":       options.fullAccess != nil,
	})
	if err != nil {
		return nil, fmt.Errorf("encode run config: %w", err)
	}
	recordInput := storage.PrepareRunInput{
		AttachmentIDs: options.AttachmentIDs,
		QueueClaim:    options.chatQueueClaim,
		RunID:         runID, ConversationID: conv.ID, ProjectID: options.ProjectID, Source: source,
		Status: storage.RunRunning, Content: content, PlanID: options.PlanID, PlanVersion: options.PlanVersion,
		ParentRunID: options.ParentRunID, ModelRef: modelRef, EndpointID: options.EndpointID,
		PresetID: preset.ID, WorkspacePath: options.Workspace, WorkspaceMode: options.WorkspaceMode,
		ConfigJSON:        string(configJSON),
		WorkspaceIdentity: options.workspaceIdentity, GoalID: options.GoalID, ScheduleTaskID: options.ScheduleTaskID,
		ProgressVersion: e.ConversationProgressVersion(source),
	}
	if options.attachment != nil {
		recordInput.AttachmentRefs = append([]storage.RunAttachmentRefInput(nil), options.attachment.refs...)
		recordInput.AttachmentEndpointHash = options.attachment.endpointHash
	}
	if recordInput.WorkspaceIdentity == "" && recordInput.WorkspacePath != "" {
		identity, err := TaskWorkspaceIdentity(recordInput.WorkspacePath)
		if err != nil {
			return nil, workspaceScopeOrInspectionError(err)
		}
		recordInput.WorkspaceIdentity = identity
		options.workspaceIdentity = identity
	}
	if options.TaskContinuation != nil {
		continuation := options.TaskContinuation.storageInput()
		recordInput.TaskContinuation = &continuation
	}
	if options.fullAccess != nil && !options.fullAccess.derived {
		recordInput.FullAccess = &options.fullAccess.authorization
	}
	record, err := e.runRepo.Prepare(ctx, recordInput)
	if err != nil {
		return nil, err
	}
	prepared.UserMessage, prepared.AssistantMessage = record.UserMessage, record.AssistantMessage
	if prepared.Options.attachment != nil {
		prepared.Options.attachment.messageID = record.UserMessage.ID

	}
	prepared.Options.previousTaskRunID = record.Run.ContinuationOfRunID

	prepared.Options.conversationTaskID = record.Run.ConversationTaskID
	prepared.Options.progressVersion = record.ProgressVersion
	prepared.replayed = record.Replayed
	return prepared, nil
}

// RunPrepared 执行已经完成持久化准备的 Run；不再创建初始消息或重新分配 Run ID。
func (e *Engine) RunPrepared(ctx context.Context, prepared *PreparedRun) (_ *storage.Message, _ *storage.Message, _ <-chan RunResult, runErr error) {
	defer func() {
		if runErr != nil && prepared != nil && prepared.Options.fullAccess == nil {
			e.logPrepareFailure(runErr, prepared.RunID)
		}
	}()
	if prepared == nil || prepared.Conversation == nil || prepared.UserMessage == nil || prepared.AssistantMessage == nil || prepared.Preset == nil || prepared.RunID == "" {
		return nil, nil, nil, fmt.Errorf("prepared run is incomplete")
	}
	if prepared.UserMessage.ConversationID != prepared.Conversation.ID || prepared.AssistantMessage.ConversationID != prepared.Conversation.ID || prepared.AssistantMessage.RunID != prepared.RunID {
		return nil, nil, nil, fmt.Errorf("prepared run message ownership mismatch")
	}
	preset, err := presetWithApprovalMode(prepared.Preset, prepared.Options.ApprovalMode)
	if err != nil {
		return nil, nil, nil, err
	}
	preset, err = e.applyPlanMode(preset, prepared.Options)
	if err != nil {
		return nil, nil, nil, err
	}
	preset = e.presetWithProjectContextScope(ctx, preset, prepared.Options)
	effectivePreset := *preset
	if e.resolver != nil || prepared.Options.WorkspaceOverride {
		effectivePreset.Tools = e.toolReg.WhitelistForRegisteredWorkspace(preset.Tools, prepared.Options.WorkspaceBound)
	}
	if prepared.Options.ToolCeilings != nil {
		effectivePreset.Tools, err = e.toolReg.WhitelistForCeilings(effectivePreset.Tools, prepared.Options.ToolCeilings)
		if err != nil {
			return nil, nil, nil, err
		}
	}
	if prepared.Options.PermissionCeiling != "" {
		effectivePreset.PermissionMode = tools.StricterPermissionMode(effectivePreset.PermissionMode, prepared.Options.PermissionCeiling)
	}
	preparedCopy := *prepared
	preparedCopy.Preset = &effectivePreset
	if e.ConversationProgressVersion(prepared.Options.Source) != storage.ProgressVersionLegacy {
		run, err := e.runRepo.Get(ctx, prepared.RunID)
		if err != nil {
			return nil, nil, nil, err
		}
		if run.ConversationID != prepared.Conversation.ID {
			return nil, nil, nil, storage.ErrNotFound
		}
		preparedCopy.Options.progressVersion = run.ProgressVersion
	}
	prepared = &preparedCopy
	reservation, err := e.adoptOrReserveForeground(ctx, prepared.Conversation.ID, prepared.Options.foregroundReservation)
	if err != nil {
		return nil, nil, nil, err
	}
	ctx = reservation.Context()
	release := func() { e.ReleaseForeground(reservation) }
	op, err := e.beginRunOperation(ctx)
	if err != nil {
		release()
		return nil, nil, nil, err
	}
	ctx = op.Context
	started := false
	defer func() {
		if !started {
			release()
			op.Done()
		}
	}()
	releaseConfig, err := e.LockConversationConfig(ctx, prepared.Conversation.ID)
	if err != nil {
		return nil, nil, nil, err
	}
	defer releaseConfig()
	if prepared.Options.ValidateWorkspace != nil {
		if err := prepared.Options.ValidateWorkspace(ctx); err != nil {
			return nil, nil, nil, errors.Join(err, e.failUnstartedPreparedRun(prepared, "会话工作区校验失败，请重新核对工作区后重试。"))
		}
	}
	if e.workTasks != nil && managesConversationTask(prepared.Options) {
		if err := prepareTaskDirectory(&prepared.Options); err != nil {
			return nil, nil, nil, err
		}
	}
	return e.startPrepared(ctx, op, prepared, release, &started)
}

// ConversationProgressVersion selects the ordered format for new user-visible execution replies.
func (e *Engine) ConversationProgressVersion(source string) int {
	if !e.conversationProgress || e.runRepo == nil || e.msgRepo == nil {
		return storage.ProgressVersionLegacy
	}
	switch source {
	case storage.RunSourcePlanGeneration, storage.RunSourceCompare, storage.RunSourceGoalCriteria:
		return storage.ProgressVersionLegacy
	default:
		return storage.ProgressVersionOrdered
	}
}

func runMaxIterations(options RunOptions) int {
	if options.maxIterations > 0 {
		return options.maxIterations
	}
	return defaultMaxIterations
}

func presetWithApprovalMode(preset *Preset, mode tools.PermissionMode) (*Preset, error) {
	if err := tools.ValidateApprovalMode(mode); err != nil {
		return nil, err
	}
	if mode == "" {
		return preset, nil
	}
	effective := *preset
	effective.PermissionMode = mode
	return &effective, nil
}

func (e *Engine) applyPlanMode(preset *Preset, options RunOptions) (*Preset, error) {
	if !options.PlanMode {
		return preset, nil
	}
	if preset == nil {
		return nil, fmt.Errorf("plan mode requires a preset")
	}
	if !options.WorkspaceBound || strings.TrimSpace(options.Workspace) == "" {
		return nil, fmt.Errorf("plan mode requires a bound workspace")
	}
	effective := *preset
	effective.Tools = plan.ReadOnlyWhitelist(preset.Tools)
	effective.PermissionMode = tools.PermStrict
	if effective.ID != "goal-criteria" && !strings.Contains(effective.SystemPrompt, plan.StructuredOutputInstruction) {
		effective.SystemPrompt += plan.StructuredOutputInstruction
	}
	return &effective, nil
}

// presetWithDocumentRenderScope 在工具装配前收窄来源权限，确保快照与实际工具集一致。
func (e *Engine) presetWithDocumentRenderScope(preset *Preset, options RunOptions) *Preset {
	if managesConversationTask(options) {
		return preset
	}
	effective := *preset
	if e.toolReg == nil {
		effective.Tools = make([]string, 0, len(preset.Tools))
		for _, name := range preset.Tools {
			if name != documentRenderToolName {
				effective.Tools = append(effective.Tools, name)
			}
		}
		return &effective
	}
	entries, err := e.toolReg.SnapshotWhitelist(preset.Tools)
	if err != nil {
		// 保留原始白名单，让 buildRunTools 统一返回既有的注册/停用错误。
		return preset
	}
	effective.Tools = make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.Name != documentRenderToolName {
			effective.Tools = append(effective.Tools, entry.Name)
		}
	}
	return &effective
}

func (e *Engine) startPrepared(ctx context.Context, op *lifecycle.Operation, prepared *PreparedRun, release func(), started *bool) (*storage.Message, *storage.Message, <-chan RunResult, error) {
	if prepared.Options.attachment != nil {
		if prepared.Options.ValidateWorkspace != nil {
			if err := prepared.Options.ValidateWorkspace(ctx); err != nil {
				return nil, nil, nil, errors.Join(err, e.failUnstartedPreparedRun(prepared, "会话工作区校验失败，请重新核对工作区后重试。"))
			}
		}
		if err := deliverWorkspaceAttachments(ctx, prepared.Options.Workspace, prepared.Options.attachment); err != nil {
			if access := prepared.Options.fullAccess; access != nil && access.grant != nil {
				access.grant.Revoke()
				access.grant = nil
			}
			notice := "附件交付到工作区失败"
			switch {
			case errors.Is(err, errWorkspaceDeliveryNoWorkspace):
				notice = errWorkspaceDeliveryNoWorkspace.Error()
			case errors.Is(err, errWorkspaceDeliveryWrite):
				notice = errWorkspaceDeliveryWrite.Error()
			case errors.Is(err, context.Canceled):
				notice = "本次发送已取消"
			}
			return nil, nil, nil, errors.Join(err, e.failUnstartedPreparedRun(prepared, notice))
		}
	}
	done := make(chan RunResult, 1)
	runCtx, runCancel := context.WithCancel(ctx)
	// 必须在启动 goroutine 之前登记 runCancel，取消“刚返回即点击停止”不得落空。
	e.cancels.Store(prepared.RunID, runCancel)
	var stopFullAccessRevoke func()
	if access := prepared.Options.fullAccess; access != nil && access.grant != nil {
		stopFullAccessRevoke = access.grant.OnRevoke(runCancel)
	}
	*started = true
	go func() {
		defer runCancel()
		if stopFullAccessRevoke != nil {
			defer stopFullAccessRevoke()
		}
		defer op.Done()
		result := e.runADK(runCtx, op.FinishContext, prepared.RunID, prepared.Conversation, prepared.AssistantMessage,
			prepared.ProviderID, prepared.ModelID, prepared.Preset, prepared.Options)
		if access := prepared.Options.fullAccess; access != nil && access.grant != nil {
			access.grant.Revoke()
		}
		if e.approval != nil {
			e.approval.ClearRunAllow(prepared.Conversation.ID, prepared.RunID)
		}
		e.cancels.Delete(prepared.RunID)
		e.publishTaskSnapshot(prepared.Conversation.ID, prepared.RunID)
		release()
		done <- result
		close(done)
	}()
	return prepared.UserMessage, prepared.AssistantMessage, done, nil
}

// buildInstruction 组装系统提示：预设提示词 + AGENTS.md + 记忆索引 + 技能索引。
func (e *Engine) buildInstruction(preset *Preset) string {
	return e.buildWorkspaceInstruction(context.Background(), preset, e.workspace)
}

func (e *Engine) hasAdditionalRoots(ctx context.Context, conversationID string) bool {
	if e.resolver == nil {
		return false
	}
	roots, err := e.resolver.ListRoots(ctx, conversationID)
	if err != nil {
		return true
	}
	for _, root := range roots {
		if root.Kind == workspacepkg.RootAdditional {
			return true
		}
	}
	return false
}

func omitToolDiagnostics(eventType events.EventType, payload any, hasAdditionalRoots bool, sensitiveCalls map[string]bool) bool {
	values, ok := payload.(map[string]any)
	if !ok {
		return false
	}
	callID, _ := values["internalCallId"].(string)
	if callID == "" {
		callID, _ = values["toolCallId"].(string)
	}
	if eventType == events.EventToolCall && callID != "" && hasAdditionalRoots {
		name, _ := values["name"].(string)
		if name == "file_read" || name == "dir_list" || name == "grep" || name == "file_write" {
			sensitiveCalls[callID] = true
		}
	}
	return sensitiveCalls[callID]
}

type toolDiagnosticOmission struct {
	hasAdditionalRoots bool
	sensitiveCalls     map[string]bool
}

func newToolDiagnosticOmission() *toolDiagnosticOmission {
	return &toolDiagnosticOmission{sensitiveCalls: make(map[string]bool)}
}

func (o *toolDiagnosticOmission) observe(hasAdditionalRoots bool) {
	o.hasAdditionalRoots = o.hasAdditionalRoots || hasAdditionalRoots
}

func (o *toolDiagnosticOmission) omit(eventType events.EventType, payload any) bool {
	return omitToolDiagnostics(eventType, payload, o.hasAdditionalRoots, o.sensitiveCalls)
}

func (e *Engine) newRunToolDiagnosticOmission(ctx context.Context, conversationID string, options RunOptions) *toolDiagnosticOmission {
	omission := newToolDiagnosticOmission()
	if (options.Source == "" || options.Source == storage.RunSourceChat) && e.resolver != nil {
		omission.observe(e.hasAdditionalRoots(ctx, conversationID))
	}
	return omission
}

func (e *Engine) additionalRootsInstruction(ctx context.Context, conversationID string) string {
	if e.resolver == nil {
		return ""
	}
	roots, err := e.resolver.ListRoots(ctx, conversationID)
	if err != nil {
		return ""
	}
	var additional []string
	for _, root := range roots {
		if root.Kind == workspacepkg.RootAdditional {
			additional = append(additional, root.Path)
		}
	}
	if len(additional) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("\n\n## 只读附加工作区\n以下目录已由用户授权当前会话只读访问，可使用绝对路径调用 file_read、dir_list、grep；file_write 和 Shell 不支持：\n")
	for _, path := range additional {
		sb.WriteString("- ")
		sb.WriteString(path)
		sb.WriteByte('\n')
	}
	return sb.String()
}

func (e *Engine) buildWorkspaceInstruction(ctx context.Context, preset *Preset, workspace string) string {
	toolNames := preset.Tools
	if e.toolReg != nil {
		if entries, err := e.toolReg.SnapshotWhitelist(preset.Tools); err == nil {
			toolNames = make([]string, 0, len(entries))
			for _, entry := range entries {
				toolNames = append(toolNames, entry.Name)
			}
		}
	}
	return e.buildWorkspaceInstructionForTools(ctx, preset, workspace, toolNames)
}

func (e *Engine) buildWorkspaceInstructionForTools(ctx context.Context, preset *Preset, workspace string, availableToolNames []string) string {
	return e.buildWorkspaceInstructionForRun(ctx, preset, workspace, availableToolNames, RunOptions{WorkspaceBound: workspace != ""})
}

func (e *Engine) buildWorkspaceInstructionForRun(ctx context.Context, preset *Preset, workspace string, availableToolNames []string, options RunOptions) string {
	sb := preset.SystemPrompt

	// AGENTS.md 项目记忆（工作区根目录）
	if workspace != "" {
		if root, err := os.OpenRoot(workspace); err == nil {
			defer root.Close()
			data, readErr := root.ReadFile("AGENTS.md")
			if tools.ObserveWorkspaceFile(ctx, "AGENTS.md", data, readErr) != nil {
				data = nil
			}
			content := strings.TrimSpace(string(data))
			if len(content) > 8000 {
				content = content[:8000] + "\n（AGENTS.md 过长已截断）"
			}
			if content != "" {
				sb += "\n\n## 项目记忆（AGENTS.md）\n以下是本项目的长期指令，优先于一般惯例：\n\n" + content
			}
		}
	}

	if !options.stableInstructionOnly && e.projectContextEnhancementsEnabled(ctx) {
		runtimeInfo := e.runtimeInfo
		runtimeInfo.CurrentDate = time.Now().Format("2006-01-02")
		runtimeInfo.ProgressSchema = ""
		if options.progressVersion == storage.ProgressVersionOrdered {
			runtimeInfo.ProgressSchema = "ordered/v2"
		}
		permission := preset.PermissionMode
		if options.ApprovalMode != "" {
			permission = options.ApprovalMode
		}
		hostSummary := ""
		if e.hostCapabilities != nil {
			hostSummary = hostprobe.FormatSummary(e.hostCapabilities())
		}
		if brief := runtimeContextInstruction(runtimeInfo, options.WorkspaceBound, permission, preset.ID, hostSummary); brief != "" {
			sb += "\n\n" + brief
		}
		sb += e.projectContextInstruction(ctx, workspace)
	}

	available := make(map[string]bool, len(availableToolNames))
	wildcard := false
	for _, name := range availableToolNames {
		available[name] = true
		wildcard = wildcard || name == "*"
	}
	if wildcard {
		available["load_skill"] = true
		available["recall_memory"] = true
	}
	if available["load_skill"] && e.skills != nil {
		idx := e.skillIndexForTools(availableToolNames)
		if len(idx) > 0 {
			sb += "\n\n## 可用技能\n任务与某技能匹配时，用 load_skill 工具加载其完整指令后遵循：\n"
			for _, s := range idx {
				sb += fmt.Sprintf("- %s：%s\n", s.Name, s.Description)
			}
		}
	}

	if available["recall_memory"] && e.memory != nil {
		if idx := e.memory.IndexText(context.Background()); idx != "" {
			sb += "\n\n" + idx
		}
	}

	if !options.stableInstructionOnly && e.plugins != nil {
		if idx := e.plugins.IndexTextForTools(availableToolNames); idx != "" {
			sb += "\n\n" + idx
		}
	}
	return sb
}

// skillIndexForTools 只暴露本轮实际工具集可满足的技能，避免内部依赖元数据泄漏到不可用预设。
func (e *Engine) skillIndexForTools(availableToolNames []string) []skills.Summary {
	if e.skills == nil {
		return nil
	}
	available := make(map[string]bool, len(availableToolNames))
	wildcard := false
	for _, name := range availableToolNames {
		available[name] = true
		wildcard = wildcard || name == "*"
	}
	index := e.skills.Index()
	out := make([]skills.Summary, 0, len(index))
	for _, summary := range index {
		matches := true
		for _, required := range summary.RequiredTools {
			if !wildcard && !available[required] {
				matches = false
				break
			}
		}
		if matches {
			out = append(out, summary)
		}
	}
	return out
}

// runADK 是 ADK 驱动的单轮执行主流程（后台执行），返回 Run 终态摘要。
func (e *Engine) runADK(
	ctx context.Context,
	finishCtx context.Context,
	runID string,
	conv *storage.Conversation,
	assistantMsg *storage.Message,
	providerID, modelID string,
	preset *Preset,
	options RunOptions,
) (result RunResult) {
	source := options.Source
	if source == "" {
		source = storage.RunSourceChat
	}
	metrics := runMetrics{started: time.Now(), payload: events.RunMetricsPayload{Source: source}}
	metrics.projectContext.Variant, metrics.projectContext.WorkspaceKey = e.projectContextMetricsIdentity(ctx, options)
	seq := &seqCounter{}
	identities := newRunIdentityRegistry()
	currentSegmentID := ""
	bgCtx := finishCtx
	diagnostics := e.newRunLog(runID, conv.ID, assistantMsg.ID, source, options, metrics.started)
	diagnostics.detail.Info("run.started", zap.String("model", logModel(modelID)))
	ctx, usageObserver := e.observeRunUsage(ctx, bgCtx, runID, options, providerID, modelID, diagnostics.detail)
	recordUsage := func(usage *schema.TokenUsage) {
		result.InputTokens += usage.PromptTokens
		result.OutputTokens += usage.CompletionTokens
		metrics.recordUsage(usage)
	}

	toolDiagnostics := e.newRunToolDiagnosticOmission(ctx, conv.ID, options)
	internalRun := source == storage.RunSourceGoalCriteria
	publishWithOmit := func(t events.EventType, payload any, omitDiagnostics bool) {
		// 完成标准推导是内部协议，不向对话推送正文、工具或测速事件；用量仍通过独立计量提交。
		if internalRun && t != events.EventConversationObservabilityChanged {
			return
		}
		e.bus.Publish("chat:event", events.StreamEvent{
			ConversationID:  conv.ID,
			MessageID:       assistantMsg.ID,
			RunID:           runID,
			RunSegmentID:    currentSegmentID,
			Type:            t,
			Seq:             seq.Next(),
			Payload:         payload,
			Timestamp:       time.Now().UnixMilli(),
			OmitDiagnostics: omitDiagnostics || t == events.EventConversationProgressChanged || t == events.EventConversationObservabilityChanged || t == events.EventContextCompressionStatus || t == events.EventRunFileChanged,
		})
	}
	publish := func(t events.EventType, payload any) { publishWithOmit(t, payload, false) }
	emit := func(t events.EventType, payload any) {
		now := time.Now()
		if t == events.EventDone || t == events.EventError {
			publish(events.EventRunMetrics, metrics.snapshot(now, false))
		}
		if (options.Source == "" || options.Source == storage.RunSourceChat) && e.resolver != nil {
			toolDiagnostics.observe(e.hasAdditionalRoots(ctx, conv.ID))
		}
		publishWithOmit(t, payload, toolDiagnostics.omit(t, payload))
		if t == events.EventUsage {
			publish(events.EventRunMetrics, metrics.snapshot(now, true))
		}
	}
	publish(events.EventRunMetrics, metrics.snapshot(metrics.started, true))
	var progress *conversationProgress
	var writes *gitdiff.WriteHistory
	modelCtx := ctx
	if options.progressVersion == storage.ProgressVersionOrdered {
		var stop context.CancelCauseFunc
		modelCtx, stop = context.WithCancelCause(ctx)
		defer stop(nil)
		progress = newConversationProgressWithIdentities(e.msgRepo, identities, storage.ProgressOwner{ConversationID: conv.ID, RunID: runID, MessageID: assistantMsg.ID}, bgCtx,
			func(payload events.ConversationProgressChangedPayload) {
				publish(events.EventConversationProgressChanged, payload)
			}, stop)
		progress.availability = diagnostics.availability
		progress.onDisplayFailure = func(err error) {
			diagnostics.detail.Warn("progress.display_degraded", append(diagnosticFields(err), zap.Bool("progress_degraded", true))...)
		}
	}
	finish := func(status, failurePhase, failureReason string) error {
		if access := options.fullAccess; access != nil {
			access.grant.Revoke()
		}
		if e.runRepo != nil {
			input := storage.FinishRunInput{
				RunID: runID, ConversationID: conv.ID, AssistantMessageID: assistantMsg.ID,
				MessageStatus: status, FailurePhase: failurePhase, FailureReason: failureReason,
				FailureCode: string(result.FailureCode), StopReason: result.StopReason,
			}
			if writes != nil {
				if expected := writes.WrittenHashes(); len(expected) > 0 {

					dir := options.Workspace
					if options.ValidateWorkspace != nil && options.ValidateWorkspace(bgCtx) != nil {
						dir = ""
					}
					input.FileConflicts = workspacepkg.SnapshotConflicts(dir, expected)
				}
			}
			if usageObserver != nil {
				input.UsageMetrics = runUsageMetrics(metrics.started, metrics.payload.FirstReplyMs)
				input.UsageMetricsRevision = new(int64)
			}
			if metrics.projectContext.Variant != "" {
				input.ProjectContext = &storage.ProjectContextRunMetrics{
					Variant: metrics.projectContext.Variant, WorkspaceKey: metrics.projectContext.WorkspaceKey,
					MapCalls: metrics.projectContext.MapCalls, MapCacheHits: metrics.projectContext.MapCacheHits,
					MapOutputTokens: metrics.projectContext.MapOutputTokens, DirListCalls: metrics.projectContext.DirListCalls,
					GrepCalls: metrics.projectContext.GrepCalls, FileReadCalls: metrics.projectContext.FileReadCalls,
					ToolCalls: metrics.projectContext.ToolCalls, ModelRounds: metrics.projectContext.ModelRounds,
				}
			}
			applyCheckpointFailure := func(err error) error {
				if bgCtx.Err() != nil {
					return bgCtx.Err()
				}
				// 终态检查点失败一律降级为 TaskCheckpointUnavailable（§5.7）：
				// 绝不改写 Run 的 status、failure_code、stop_reason、failure_phase 或 message status，也不清空已验证基线。
				preserved, preserveErr := e.preservedTaskCheckpointInput(bgCtx, conv.ID, runID)
				if preserveErr != nil {
					diagnostics.detail.Warn("task.checkpoint_preserve_degraded", zap.String("error", storage.DiagnosticErrorText(preserveErr)))
					input.Checkpoint = &storage.TaskCheckpointInput{Step: "attempt_finished", Summary: "终态工作区检查未完成，保留已提交结果"}
				} else {
					input.Checkpoint = preserved
				}
				input.TaskCheckpointUnavailable = true
				input.TaskScopeChanged = errors.Is(err, errTaskScopeChanged) || errors.Is(err, tools.ErrWorkspaceIdentity)
				input.CompletionCheck = nil
				diagnostics.detail.Warn("task.checkpoint_degraded", zap.Bool("scope_changed", input.TaskScopeChanged),
					zap.String("error", storage.DiagnosticErrorText(err)))
				return nil
			}
			if e.workTasks != nil && managesConversationTask(options) {
				if input.StopReason != storage.RunStopScopeChanged && input.StopReason != storage.RunStopUnknownEffect && result.FailureCode != storage.RunFailureWorkspaceInspection {
					var checkpoint *storage.TaskCheckpointInput
					var err error
					if options.Workspace != "" && options.workspaceIdentity != "" {
						currentIdentity, idErr := TaskWorkspaceIdentity(options.Workspace)
						switch {
						case idErr != nil:
							err = workspaceScopeOrInspectionError(idErr)
						case currentIdentity != options.workspaceIdentity:
							err = wrapTaskScopeChanged(errors.New("终态检查发现主工作区目录身份已变化"))
						}
					}
					if err == nil {
						checkpoint, err = e.buildTaskCheckpoint(bgCtx, options.Workspace, conv.ID, runID)
						if err == nil && checkpoint != nil {
							err = storage.ValidateTaskCheckpointInput(*checkpoint)
						}
					}
					if err != nil {
						if classifyErr := applyCheckpointFailure(err); classifyErr != nil {
							return classifyErr
						}
					} else {
						input.Checkpoint = checkpoint
					}
				}
			}
			if progress != nil {
				input.ProgressTail = progress.terminalTail()
				input.ProgressCommit = &storage.ProgressCommit{}
			}
			if e.workTasks != nil && managesConversationTask(options) && (input.MessageStatus == storage.StatusDone || input.MessageStatus == storage.StatusError) {
				input.CompletionCheck = e.finalCompletionCheck(bgCtx, conv.ID, runID, options)
			}
			if err := e.runRepo.SaveFinalization(bgCtx, input); err != nil {
				return err
			}
			if err := e.runRepo.Finish(bgCtx, input); err != nil {
				if !errors.Is(err, storage.ErrTaskCheckpointValidation) && !errors.Is(err, storage.ErrTaskNeedsReview) {
					return err
				}
				// 检查点校验或操作状态竞态变化只降级检查点，不阻断 Run 终态提交。
				if classifyErr := applyCheckpointFailure(err); classifyErr != nil {
					return classifyErr
				}
				if err := e.runRepo.SaveFinalization(bgCtx, input); err != nil {
					return err
				}
				if retryErr := e.runRepo.Finish(bgCtx, input); retryErr != nil {
					return retryErr
				}
			}
			if len(input.FileConflicts) > 0 {
				diagnostics.detail.Info("snapshot.conflict", zap.Int("file_count", len(input.FileConflicts)))
			}
			if progress != nil {
				progress.announce(input.ProgressCommit, "")
			}
			if input.UsageMetricsRevision != nil && *input.UsageMetricsRevision > 0 {
				publish(events.EventConversationObservabilityChanged, events.ConversationObservabilityChangedPayload{Revision: *input.UsageMetricsRevision})
			}
			return nil
		}
		if err := e.msgRepo.UpdateStatus(bgCtx, assistantMsg.ID, status); err != nil {
			return fmt.Errorf("update message status: %w", err)
		}
		if err := e.convRepo.Touch(bgCtx, conv.ID); err != nil {
			return fmt.Errorf("touch conversation: %w", err)
		}
		return nil
	}
	persistenceFailure := func(at string, persistenceErr error, prior string, primaryErr error) RunResult {
		var extra []zap.Field
		if prior != "" {
			extra = []zap.Field{zap.String("prior_failure_code", string(result.FailureCode)), zap.String("prior_observed_at", prior)}
		}
		persistenceCode, persistenceNotice := storage.RunFailureTerminalPersistence, "执行已结束，但终态保存失败。请重试保存结果，不会重新执行。"
		if errors.Is(persistenceErr, storage.ErrTaskConflict) {
			persistenceCode, persistenceNotice = storage.RunFailureTaskStateConflict, "执行已结束，但任务状态保存冲突。请重试保存结果，不会重新执行。"
		}
		failureCode, notice := persistenceCode, persistenceNotice
		if result.FailureCode != "" {
			failureCode = result.FailureCode
			if result.notice != "" {
				notice = result.notice
			}
		}
		combinedErr := persistenceErr
		if primaryErr != nil {
			combinedErr = withSecondaryDiagnostic(primaryErr, persistenceErr)
		} else if result.Err != nil {
			combinedErr = withSecondaryDiagnostic(result.Err, persistenceErr)
		}
		if result.FailureCode == "" {
			result.StopReason = storage.RunStopTemporaryFailure
		}
		result.FailureCode = failureCode
		if e.runRepo != nil {
			if recordErr := e.runRepo.RecordFinalizationFailure(bgCtx, conv.ID, runID, persistenceCode); recordErr != nil && !errors.Is(recordErr, storage.ErrNotFound) {
				diagnostics.detail.Warn("run.finalization_failure_record_degraded", append(diagnosticFields(recordErr), zap.String("run_id", runID))...)
			}
		}
		e.publishTaskSnapshot(conv.ID, runID)
		diagnostics.finish("run.persistence_failed", at, at, result, combinedErr, extra...)
		emit(events.EventError, events.ErrorPayload{Code: string(failureCode), Message: notice, Retryable: false, FailureCode: string(result.FailureCode)})
		result.Status, result.Err, result.notice = storage.StatusError, combinedErr, notice
		if options.fullAccess != nil {
			result.Err = &runFailure{notice, combinedErr}
		}
		return result
	}
	cancelRun := func() RunResult {
		result.StopReason = storage.RunStopUserCancelled
		result.FailureCode = storage.RunFailureUserCancelled
		switch {
		case e.lifecycle != nil && e.lifecycle.State() != lifecycle.StateRunning:
			result.StopReason, result.FailureCode = storage.RunStopInterrupted, storage.RunFailureInterrupted
		case errors.Is(context.Cause(ctx), ErrFullAccessExpired):
			result.StopReason, result.FailureCode = storage.RunStopAuthorizationExpired, storage.RunFailureAuthExpired
		case errors.Is(context.Cause(ctx), ErrFullAccessRevoked):
			result.StopReason, result.FailureCode = storage.RunStopAuthorizationRevoked, storage.RunFailureAuthRevoked
		case options.tokenBudget != nil && errors.Is(ctx.Err(), context.DeadlineExceeded):
			result.StopReason, result.FailureCode = storage.RunStopBudgetExhausted, storage.RunFailureBudgetExhausted
		}
		result.notice = "执行已停止。"
		if err := finish(storage.StatusCancelled, "", ""); err != nil {
			return persistenceFailure("run.finish", err, "", context.Cause(ctx))
		}
		diagnostics.finish("run.cancelled", "", "", result, nil)
		emit(events.EventDone, events.DonePayload{Status: "cancelled"})
		result.Status, result.Err = storage.StatusCancelled, ctx.Err()
		return result
	}
	fail := func(code, at string, err error) RunResult {
		stopReason, failureCode := classifyTaskFailureAt(code, at, err, options.tokenBudget != nil && errors.Is(ctx.Err(), context.DeadlineExceeded))
		if ctx.Err() != nil {
			// 外层 Run 上下文已结束一律按取消/停机/撤权边界收尾，不被工具批次或高风险回执改判。
			return cancelRun()
		}
		result.StopReason, result.FailureCode = stopReason, failureCode
		notice := "本轮执行遇到未预期的错误，已停止。可查看执行记录了解详情。"
		retryable := stopReason == storage.RunStopTemporaryFailure
		switch failureCode {
		case storage.RunFailureUsagePersistence:
			notice, retryable = "无法保存模型请求计量，已停止执行。请检查本地存储。", false
		case storage.RunFailureModelRouteChanged:
			notice, retryable = provider.UsageRouteChangedNotice, false
		case storage.RunFailureOperationEvidence:
			notice, retryable = "无法保存工具操作证据，已停止本轮。请检查本地存储后查看执行诊断。", false
			if stage, _, ok := tools.OperationEvidenceDetails(err); ok {
				switch stage {
				case tools.OperationEvidenceFileSnapshot:
					notice = "无法保存写入前文件快照证据，已停止本轮。请核对目标文件状态与本地存储后重试。"
				case tools.OperationEvidenceFileReceipt:
					notice = "无法生成写入后文件哈希回执证据，已停止本轮。请核对目标文件状态。"
				case tools.OperationEvidenceRegister:
					notice = "无法登记工具操作身份，本次未执行且已停止本轮。请检查本地存储后重试。"
				case tools.OperationEvidenceFinish:
					notice = "无法保存工具操作回执，已停止本轮。请先核对现场实际状态再决定是否继续。"
				}
			}
		case storage.RunFailureOperationEvidenceNotStarted:
			notice, retryable = "无法保存操作记录，本次操作未执行，已停止执行。请检查本地存储后可继续。", false
		case storage.RunFailureOperationEvidenceUnconfirmed:
			notice, retryable = "操作回执保存失败，操作可能已执行。请先核对目标文件或现场实际状态，再决定是否继续。", false
		case storage.RunFailureProviderTLS:
			notice, retryable = "模型接口证书校验失败，请检查证书配置或系统时间。", false
		case storage.RunFailurePlanReadOnly:
			notice, retryable = "计划模式下已阻止运行外部命令脚本，本轮未执行修改。如需执行修改，请退出计划模式后重试。", false
		case storage.RunFailureContextLoadFailed:
			notice, retryable = "无法读取会话历史或恢复任务上下文，已暂停本轮。请检查本地存储后重试。", true
		case storage.RunFailureRunPrepareFailed:
			notice, retryable = "本次执行未能启动，请检查工作区与模型配置后重试。", false
		case storage.RunFailureInternal:
			notice = "本轮执行遇到未预期的错误，已停止。可查看执行记录了解详情。"
		case storage.RunFailureOperationUnknown:
			notice, retryable = "高风险操作执行结果未完全确认，已暂停本轮等待核验。请先核对现场实际状态。", false
		case storage.RunFailureWorkspaceChanged:
			notice, retryable = "主工作区目录身份、绑定或权限已变化，已停止本轮。请核对工作区后继续。", false
		case storage.RunFailureWorkspaceInspection:
			notice, retryable = "工作区现场检查暂时失败，已暂停本轮；已验证的检查点已保留，可稍后继续。", true
		case storage.RunFailureTaskStateConflict:
			notice, retryable = "任务状态或执行归属在保存时已变化，已停止本轮。可基于当前任务状态继续。", true
		case storage.RunFailureToolFailed:
			notice, retryable = "工具调用未能完成，已停止本轮。可查看执行详情后继续推进。", true
			if code == "tools_error" {
				notice = "无法准备本次执行所需的工具。"
			}
		case storage.RunFailureTerminalPersistence:
			notice, retryable = "无法保存助手正文或执行记录，请检查本地存储。", false
		}
		// 只对明确来自供应商或模型流/模型节点（或有真实 HTTP/网络类型）的错误采用 provider 文案，避免工具错误被模糊匹配误导。
		if code == "provider_error" || at == "model.stream.recv" || isProviderOriginError(err) || isModelNodeRunError(err) {
			var typed *provider.ClassifiedError
			if errors.As(provider.ClassifyError(err), &typed) && (code == "provider_error" || providerFailureCode(typed.Code) == failureCode) {
				notice, retryable = typed.Message, typed.Retryable
			}
		}
		switch {
		case stopReason == storage.RunStopBudgetExhausted:
			notice, retryable = errGoalTokenBudget.Error(), false
		case stopReason == storage.RunStopIterationLimit:
			notice, retryable = iterationLimitMessage, false
		case stopReason == storage.RunStopNoProgress:
			notice, retryable = errNoProgress.Error(), false
		}
		// §4.2：ErrorPayload.code、日志 code 与落库 failure_code 同一分类值；failure_phase 固定写阶段标识 at。
		code = string(result.FailureCode)
		// 两种流错误路径共用安全提示，保留底层错误给执行者处理。
		if options.fullAccess == nil && (at == "adk.event" || at == "model.stream.recv") {
			if partErr := e.msgRepo.AppendPart(bgCtx, &storage.MessagePart{MessageID: assistantMsg.ID, Type: storage.PartError, Content: notice}); partErr != nil {
				// 错误提示片段属于展示附加信息，写失败只降级记录日志，绝不把原始失败升级为 terminal_persistence。
				diagnostics.detail.Warn("run.error_part_degraded", zap.String("error", storage.DiagnosticErrorText(partErr)))
			}
		}
		result.notice = notice
		if finishErr := finish(storage.StatusError, at, notice); finishErr != nil {
			return persistenceFailure("run.finish", finishErr, at, err)
		}
		diagnostics.finish("run.failed", at, at, result, err)
		emit(events.EventError, events.ErrorPayload{Code: code, Message: notice, Retryable: retryable, FailureCode: string(result.FailureCode)})
		result.Status, result.Err, result.notice = storage.StatusError, err, notice
		if options.fullAccess != nil {
			result.Err = &runFailure{notice, err}
		}
		return result
	}
	emitDelta := func(modelID string, role schema.RoleType, text string) error {
		payload := events.DeltaPayload{Text: text}
		if progress != nil && role == schema.Assistant {
			var err error
			payload, err = progress.delta(modelID, text)
			if err != nil {
				return err
			}
		}
		emit(events.EventDelta, payload)
		now := time.Now()
		if role == schema.Assistant && metrics.observeReply(now, text) {
			publish(events.EventRunMetrics, metrics.snapshot(now, true))
			if usageObserver != nil {
				// The terminal transaction retries the timing even if the live write is unavailable.
				if revision, err := e.usageRepo.RecordRunFirstReply(bgCtx, runID, metrics.started, *metrics.payload.FirstReplyMs); err == nil && revision > 0 {
					publish(events.EventConversationObservabilityChanged, events.ConversationObservabilityChangedPayload{Revision: revision})
				}
			}
		}
		return nil
	}
	curProviderID, curModelID := providerID, modelID
	stream := newRunStream(runStreamConfig{
		ctx: ctx, options: options, progress: progress, identities: identities, availability: diagnostics.availability, flushBytes: e.flushBytes,
		emit: emit, emitDelta: emitDelta,
		appendPart: func(part *storage.MessagePart) error {
			part.MessageID = assistantMsg.ID
			return e.msgRepo.AppendPart(bgCtx, part)
		},
		recordUsage: func(usage *schema.TokenUsage, providerID, modelID string, timing textStreamTiming, role schema.RoleType, streamErr error) {
			if role == schema.Assistant && streamErr == nil && ctx.Err() == nil {
				if rate := timing.tokensPerSecond(usage); rate > 0 {
					metrics.payload.OutputTokensPerSecond = rate
				}
			}
			recordUsage(usage)
			emit(events.EventUsage, events.UsagePayload{InputTokens: usage.PromptTokens, OutputTokens: usage.CompletionTokens, ProviderID: providerID, Model: modelID})
		},
		currentModel: func() (string, string) { return curProviderID, curModelID },
		onModelRound: metrics.observeModelRound,
		fail:         fail,
		cancelRun:    cancelRun,
		onDisplayFailure: func(err error) {
			diagnostics.detail.Warn("progress.display_degraded", append(diagnosticFields(err), zap.Bool("progress_degraded", true))...)
		},
		onOutputDegenerated: func(stats outputDegenerationStats) {
			diagnostics.detail.Warn("model.output_degenerated",
				zap.Int("repeat_count", stats.RepeatCount),
				zap.Int("unit_runes", stats.UnitRunes),
				zap.Int("observed_bytes", stats.ObservedBytes),
				zap.String("pattern_hash", stats.PatternHash),
			)
		},
	})
	defer func() { result.Text = stream.text() }()
	if ctx.Err() != nil {
		return cancelRun()
	}
	var taskFacts *storage.TaskResumeFacts
	if e.workTasks != nil && (managesConversationTask(options) || options.PlanID != "") {
		facts, err := e.workTasks.ResumeFacts(ctx, conv.ID, runID)
		if err != nil && !errors.Is(err, storage.ErrNotFound) {
			return fail("task_context", "task.resume", err)
		}
		taskFacts = facts
		if options.TaskContinuation != nil {
			if facts == nil || facts.Task == nil {
				return fail("task_context", "task.resume", fmt.Errorf("%w: 续作任务记录不存在", storage.ErrTaskConflict))
			}
			inspection, err := e.inspectTaskWorkspace(ctx, conv.ID, options.Workspace, facts)
			if err != nil {
				return fail("task_context", "task.resume", err)
			}
			if len(inspection.Changes) > 0 {
				task, err := e.reconcileTaskWorkspace(ctx, conv.ID, runID, facts, inspection)
				if err != nil {
					return fail("task_context", "task.resume", err)
				}
				diagnostics.detail.Info("task.workspace_reconciled", zap.Int("change_count", len(inspection.Changes)), zap.Int("stale_operation_count", len(inspection.StaleOperationIDs)))
				publish(events.EventConversationTaskChanged, events.ConversationTaskChangedPayload{
					TaskID: task.ID, Revision: task.Revision, ActiveRunID: task.ActiveRunID, ActiveMessageID: assistantMsg.ID,
				})
				facts, err = e.workTasks.ResumeFacts(ctx, conv.ID, runID)
				if err != nil {
					return fail("task_context", "task.resume", err)
				}
				taskFacts = facts
			}
		}
	}
	if options.PlanMode {
		for _, event := range []string{hooks.EventPreToolUse, hooks.EventPostToolUse} {
			if matches := e.hooks.Matching(event, preset.Tools); len(matches) > 0 {
				return fail("plan_read_only", "plan.check", fmt.Errorf("plan mode blocks executable %s hook matching %q before any model or hook call", event, matches[0].Matcher))
			}
		}
	}

	// 1. 历史 + 系统提示（M6 T8：超窗时中间历史经小模型摘要压缩）
	var err error
	var msgs []*schema.Message
	if options.Source == storage.RunSourceGoalCriteria {
		msgs, err = e.messagesForInternalRun(ctx, conv, runID)
	} else {
		msgs, err = e.messagesForTurn(ctx, conv, assistantMsg.ID, options.attachment)
	}
	if err != nil {
		return fail("history_error", "history.load", err)
	}
	if taskFacts != nil {
		previous, err := e.previousTaskRun(ctx, conv.ID, runID, options.previousTaskRunID, taskFacts)
		if err != nil {
			return fail("task_context", "task.resume", err)
		}
		resumeText, err := taskResumeText(taskFacts, previous)
		if err != nil {
			return fail("task_context", "task.resume", err)
		}
		msgs = withTaskResumeMessage(msgs, resumeText)
	}

	// 2. ChatModel
	var cm model.ToolCallingChatModel
	if access := options.fullAccess; access != nil {
		cm, err = e.registry.OpenFullAccessModel(ctx, access.scope.endpoint, options.ValidateWorkspace)
	} else {
		cm, err = e.chatModelWithEffort(ctx, providerID, modelID, options.ReasoningEffort)
	}
	if err != nil {
		return fail("provider_error", "model.open", err)
	}
	limits := e.modelLimits(providerID, modelID)
	if budget := options.tokenBudget; budget != nil {
		cm = &goalBudgetModel{ToolCallingChatModel: cm, budget: budget, limits: limits}
	}

	// 3. 工具集（守卫包装 + 白名单过滤 + Hooks 链）
	runTools, err := e.buildRunTools(conv.ID, assistantMsg.ID, runID, preset, options)
	if err != nil {
		return fail("tools_error", "tools.prepare", err)
	}
	runTools.context.ObserveToolCall = metrics.observeToolCall

	// 4. 多模型故障转移（M6 T6/D4）：settings failover.chain 配置化转移链，
	// 经 ADK 原生 ModelFailoverConfig 装配；未配置时返回 nil，行为与现状一致。
	failoverSettings := e.loadFailoverSettings(ctx)
	if options.PinModel {
		failoverSettings.Enabled = false
	}
	desktopOrdinary := options.origin == originDesktop && !options.PlanMode && source == storage.RunSourceChat
	failoverCfg, resetFailover := e.buildFailoverConfigWithPolicy(failoverSettings, MakeModelRef(providerID, modelID),
		func(fromRef, toRef string, attempt uint, reason string) {
			if p, m, perr := ParseModelRef(toRef); perr == nil {
				// 用量归属随实际模型切换（usage 事件带 providerId/model，落库不变）
				curProviderID, curModelID = p, m
			}
			diagnostics.detail.Warn("model.failover", zap.Uint("attempt", attempt), zap.String("model", logModel(curModelID)))
			emit(events.EventModelFailover, modelFailoverPayload{FromModel: fromRef, ToModel: toRef, Reason: reason, Attempt: attempt})
		}, desktopOrdinary)

	// 5. 创建 ADK Agent + Runner
	instruction := preset.SystemPrompt
	if !options.OmitLocalContext {
		availableToolNames := make([]string, 0, len(runTools.allowedTools))
		for name := range runTools.allowedTools {
			availableToolNames = append(availableToolNames, name)
		}
		instruction = e.buildWorkspaceInstructionForRun(ctx, preset, options.Workspace, availableToolNames, options)
		if len(runTools.allowedTools) > 0 && runTools.context.AdditionalRoots != nil {
			instruction += e.additionalRootsInstruction(ctx, conv.ID)
		}
	}
	if taskFacts != nil {
		instruction += taskResumeSystemInstruction
	}
	if !options.WorkspaceBound {
		instruction += "\n\n当前会话未绑定主工作区。请仅使用本轮实际提供的工具；需要本地文件或命令时，先请用户绑定工作区。"
	}
	if runTools.allowedTools["file_write"] != nil && runTools.allowedTools["shell_exec"] != nil {
		fileInstruction := legacyFileInstruction
		if runTools.allowedTools[documentRenderToolName] != nil {
			fileInstruction = documentFileInstruction
		}
		instruction += "\n\n" + fileInstruction
	}
	handlers, err := e.contextHandlers(ctx, MakeModelRef(providerID, modelID), cm, limits, options, func() {
		publish(events.EventContextCompressionStatus, events.ContextCompressionStatusPayload{Status: "running"})
	})
	if err != nil {

		return fail("agent_error", "agent.prepare", err)
	}
	loopGuard := &toolLoopGuard{}
	iterationGuard := &runIterationGuard{max: runMaxIterations(options)}
	segmentSnapshot := &segmentSnapshotMiddleware{}
	if (source == storage.RunSourceChat || source == storage.RunSourceGoal) && !options.PlanMode {

		// 在 Eino 清理旧工具结果之前观察本轮最后一个完整批次。
		handlers = append([]adk.ChatModelAgentMiddleware{loopGuard}, handlers...)
	}
	handlers = append(handlers, iterationGuard, segmentSnapshot)
	stream.allowed = make(map[string]bool, len(runTools.allowedTools))
	for name := range runTools.allowedTools {
		stream.allowed[name] = true
	}
	if progress != nil {
		progress.allowed = stream.allowed
		handlers = append(handlers, progress)
	}
	if usageObserver != nil {
		handlers = append(handlers, &usageLogicalMiddleware{})
	}
	graphTools := runTools.selectedTools
	if len(graphTools) == 0 {
		// ADK 的零工具快速路径会丢弃模型工具调用；占位节点保留未知工具回执，
		// 再由前置中间件从真实模型请求中移除，确保既不授权工具也不暴露占位工具。
		graphTools = []tool.BaseTool{toolFreePlaceholder{}}
		handlers = append([]adk.ChatModelAgentMiddleware{&toolFreeGraphMiddleware{}}, handlers...)
		cm = &toolFreeModel{ToolCallingChatModel: cm}
	}
	agent, err := adk.NewChatModelAgent(bgCtx, &adk.ChatModelAgentConfig{
		Name:             "walle",
		Description:      "walle 个人智能体",
		Instruction:      instruction,
		Model:            cm,
		ModelRetryConfig: e.modelRetryConfig(bgCtx, assistantMsg.ID, publish, diagnostics.detail),
		ToolsConfig: adk.ToolsConfig{
			ToolsNodeConfig: compose.ToolsNodeConfig{
				Tools:               graphTools,
				UnknownToolsHandler: diagnostics.unknownToolHandler(progress),
				ExecuteSequentially: true, // 审批场景下串行更可控
			},
		},
		MaxIterations:       runMaxIterations(options),
		ModelFailoverConfig: failoverCfg,
		Handlers:            handlers,
	})
	if err != nil {
		return fail("agent_error", "agent.prepare", err)
	}
	runner := adk.NewRunner(bgCtx, adk.RunnerConfig{Agent: agent, EnableStreaming: true})

	// RunContext 注入：守卫工具据此审批
	e.configureRunContext(bgCtx, runTools, conv.ID, runID, options, taskFacts, progress)
	runTools.context.Logger = diagnostics.detail.Named("tools")
	runTools.context.NotifyRunFileChanged = func(change tools.RunFileChange) {
		publish(events.EventRunFileChanged, events.RunFileChangedPayload{
			Path: change.Path, Source: change.Source, State: change.State,
			Added: change.Added, Removed: change.Removed, Recorded: change.Recorded,
			BatchID: change.BatchID, CallID: change.CallID,
		})
	}
	if runTools.context.Writes == nil {
		runTools.context.Writes = &gitdiff.WriteHistory{}
	}
	writes = runTools.context.Writes

	// 6. 迭代事件并翻译。默认只执行一段；装配 segmentController 时在同一 Run 内串行推进。
	segmentInput := msgs
	beforeFacts := taskFacts
	maxSegments := 1
	if options.segmentController != nil && options.segmentController.MaxSegments > 0 {
		maxSegments = options.segmentController.MaxSegments
	}
	for segmentIndex := 1; ; segmentIndex++ {
		segmentRetries := 0
		if segmentIndex > 1 && options.ValidateWorkspace != nil {
			if err := options.ValidateWorkspace(ctx); err != nil {
				return fail("task_context", "task.segment", err)
			}
		}
		currentSegmentID = fmt.Sprintf("%s:segment-%d", runID, segmentIndex)
		resetFailover()
		for segmentAttempt := 1; ; segmentAttempt++ {
			if ctx.Err() != nil {
				return cancelRun()
			}
			curProviderID, curModelID = providerID, modelID
			stream.beginSegment(currentSegmentID)
			segmentCtx := withRunSegment(modelCtx, currentSegmentID)
			segmentRunCtx := tools.WithRunContext(segmentCtx, runTools.context)
			attempt := stream.consumeAttempt(runner.Run(segmentRunCtx, segmentInput, diagnostics.callbacks()...))
			if attempt.Cancelled {
				return cancelRun()
			}
			if attempt.Status == storage.StatusDone {
				break
			}
			canRetry := desktopOrdinary && options.segmentController != nil && options.segmentController.RetryFirstGeneration &&
				segmentRetries < maxSegmentRetries && attempt.NoEffects && retryableSegmentFailure(attempt.Err) && ctx.Err() == nil
			if !canRetry {
				cause := attempt.Err
				if len(attempt.Stack) > 0 {
					cause = &observedRunFailure{cause: cause, stack: attempt.Stack}
				}
				return fail(attempt.Code, attempt.At, cause)
			}
			if e.lifecycle != nil && e.lifecycle.State() != lifecycle.StateRunning {
				return cancelRun()
			}
			segmentRetries++
			if err := e.retrySleep(ctx, segmentRetryBackoff(segmentRetries, e.retryJitter)); err != nil {
				return cancelRun()
			}
		}
		snapshot := segmentSnapshot.take()
		if len(snapshot) == 0 {
			return fail("agent_error", "agent.snapshot", errors.New("missing segment snapshot"))
		}
		if segmentIndex >= maxSegments || options.segmentController == nil || options.segmentController.ShouldContinue == nil {
			break
		}
		afterFacts, err := e.taskFactsForSegment(bgCtx, conv.ID, runID)
		if err != nil {
			return fail("task_context", "task.resume", err)
		}
		shouldContinue, err := options.segmentController.ShouldContinue(bgCtx, segmentDecisionInput{
			Segment: segmentIndex, RunID: runID, ConversationID: conv.ID,
			Before: beforeFacts, After: afterFacts, Snapshot: snapshot,
		})
		if err != nil {
			return fail("task_context", "task.segment", err)
		}
		if !shouldContinue {
			break
		}
		if progress != nil {
			_ = progress.commitSegment()
		}
		segmentInput = continuationMessages(snapshot, instruction, afterFacts)
		beforeFacts = afterFacts
	}
	if stop := diagnostics.availability.stopReason(); stop != "" {
		result.StopReason = stop
	}
	if usageObserver != nil && usageObserver.failed() {
		return fail("usage_persistence", "usage.commit", usageObserver.persistenceError())
	}
	if err := finish(storage.StatusDone, "", ""); err != nil {
		return persistenceFailure("run.finish", err, "", nil)
	}
	diagnostics.finish("run.finished", "", "", result, nil)
	emit(events.EventDone, events.DonePayload{Status: string(result.Status)})
	result.Status = storage.StatusDone
	if options.AllowTitleSummary && usageObserver != nil && curProviderID == providerID && curModelID == modelID {
		e.startTitleSummary(conv.ID, runID, MakeModelRef(providerID, modelID), stream.text(), cm)
	}
	return result
}

// buildMessages 组装模型输入：system + 历史（排除本次 assistant 占位与 error 消息）。
// 容量处理在 ADK 调用模型前进行，此时还能看到工具定义和执行结果。
func (e *Engine) buildMessages(ctx context.Context, conv *storage.Conversation, excludeMessageID string) ([]*schema.Message, error) {
	return e.messagesForTurn(ctx, conv, excludeMessageID, nil)
}

func (e *Engine) messagesForTurn(ctx context.Context, conv *storage.Conversation, excludeMessageID string, attachment *attachmentTurn) ([]*schema.Message, error) {
	history, err := e.msgRepo.ListByConversationWithAttachments(ctx, conv.ID)
	if err != nil {
		return nil, err
	}

	msgs := make([]*schema.Message, 0, len(history)+1)
	if conv.SystemPrompt != "" {
		msgs = append(msgs, schema.SystemMessage(conv.SystemPrompt))
	}
	for _, mwp := range history {
		m := mwp.Message
		if m.ID == excludeMessageID || m.Status == storage.StatusError {
			continue
		}
		if attachment != nil && m.ID == attachment.messageID {
			if attachment.input != nil {
				msgs = append(msgs, attachment.input)
			}
			continue
		}
		if attachment != nil && attachment.historyInputs[m.ID] != nil {
			msgs = append(msgs, attachment.historyInputs[m.ID])
			continue
		}
		var text strings.Builder
		for _, p := range mwp.Parts {
			if p.Type == storage.PartText {
				text.WriteString(p.Content)
			}
		}
		if mwp.HasAttachments {
			loaded := 0
			if attachment != nil {
				for _, info := range mwp.Attachments {
					if attachment.loaded[info.ID] {
						loaded++
					}
				}
			}
			switch {
			case loaded == 0:
				text.WriteString("\n【历史附件保留在会话中，本轮未载入。】")
			case loaded < len(mwp.Attachments):
				text.WriteString("\n【部分历史附件未载入本轮上下文。】")
			}
		}
		if text.Len() == 0 {
			continue
		}
		switch m.Role {
		case storage.RoleUser:
			msgs = append(msgs, schema.UserMessage(text.String()))
		case storage.RoleAssistant:
			msgs = append(msgs, schema.AssistantMessage(text.String(), nil))
		}
	}

	return msgs, nil
}

func (e *Engine) messagesForInternalRun(ctx context.Context, conv *storage.Conversation, runID string) ([]*schema.Message, error) {
	history, err := e.msgRepo.ListByConversationWithInternal(ctx, conv.ID)
	if err != nil {
		return nil, err
	}
	currentUserID := ""
	if e.runRepo != nil {
		run, err := e.runRepo.Get(ctx, runID)
		if err != nil {
			return nil, err
		}
		currentUserID = run.UserMessageID
		if currentUserID == "" {
			return nil, errors.New("内部执行缺少持久输入归属")
		}
	} else {
		// 兼容未注入 RunRepo 的独立测试；生产入口始终使用持久归属。
		for i := len(history) - 1; i >= 0; i-- {
			if history[i].Message.Role == storage.RoleUser {
				currentUserID = history[i].Message.ID
				break
			}
		}
	}
	if currentUserID == "" {
		return nil, errors.New("内部执行缺少当前输入")
	}
	msgs := make([]*schema.Message, 0, 2)
	if conv.SystemPrompt != "" {
		msgs = append(msgs, schema.SystemMessage(conv.SystemPrompt))
	}
	for _, mwp := range history {
		if mwp.Message.ID != currentUserID {
			continue
		}
		var text strings.Builder
		for _, part := range mwp.Parts {
			if part.Type == storage.PartText {
				text.WriteString(part.Content)
			}
		}
		if text.Len() == 0 {
			return nil, errors.New("内部执行输入为空")
		}
		msgs = append(msgs, schema.UserMessage(text.String()))
		return msgs, nil
	}
	return nil, errors.New("内部执行输入不存在")
}

func toolCallPayload(id, name, args, status string) map[string]any {
	p := map[string]any{
		"toolCallId": id,
		"name":       name,
		"status":     status,
	}
	// 流式分片阶段的参数不是合法 JSON：塞进 json.RawMessage 会使整个事件
	// json.Marshal 失败、被 Wails 静默丢弃（前端工具卡片永不渲染）；
	// 非法时降级为字符串透传，完整参数由引擎流结束时的补发事件保证。
	if raw := []byte(args); json.Valid(raw) {
		p["input"] = json.RawMessage(raw)
	} else if args != "" {
		p["input"] = args
	}
	return p
}

// toolResultPayloadWithDuration 带执行耗时的工具结果负载（durationMs 供前端展示）。
func toolResultPayloadWithDuration(callID, name, output, status, errMsg string, durationMs int64) map[string]any {
	return map[string]any{
		"toolCallId": callID,
		"name":       name,
		"output":     output,
		"status":     status,
		"error":      errMsg,
		"durationMs": durationMs,
	}
}

func toolCallPayloadWithIdentity(upstreamID, internalID, name, args, status string) map[string]any {
	payload := toolCallPayload(upstreamID, name, args, status)
	payload["internalCallId"] = internalID
	payload["upstreamToolCallId"] = upstreamID
	return payload
}

func toolResultPayloadWithIdentity(upstreamID, internalID, name, output, status, errMsg string, durationMs int64) map[string]any {
	payload := toolResultPayloadWithDuration(upstreamID, name, output, status, errMsg, durationMs)
	payload["internalCallId"] = internalID
	payload["upstreamToolCallId"] = upstreamID
	return payload
}

type seqCounter struct{ n int64 }

func (s *seqCounter) Next() int64 { return atomic.AddInt64(&s.n, 1) }

func newRunID() string {
	return "run-" + uuid.NewString()
}

// 确保 model 包被引用（ChatModel 返回类型）
var _ model.ToolCallingChatModel
