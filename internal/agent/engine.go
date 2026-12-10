// Package agent 是 walle 的 Agent 运行时：基于 Eino ADK 的 ReAct 引擎、
// 子智能体派生（task / task_batch）、Git Worktree 隔离、多模型故障转移与上下文压缩。
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/hooks"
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
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"
	"github.com/google/uuid"
)

// ModelRefSeparator 是对话中引用模型的格式分隔符："providerID::modelID"。
const ModelRefSeparator = "::"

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

// Preset 是随程序发布的运行模式定义。
type Preset struct {
	SchemaVersion  int                  `json:"schemaVersion"`
	ID             string               `json:"id"`
	Name           string               `json:"name"`
	Description    string               `json:"description"`
	Icon           string               `json:"icon"`
	Capabilities   []string             `json:"capabilities"`
	SystemPrompt   string               `json:"systemPrompt"`
	ModelRef       string               `json:"modelRef"`
	Tools          []string             `json:"tools"` // 白名单；["*"] 全部
	PermissionMode tools.PermissionMode `json:"permissionMode"`
	Skills         []string             `json:"skills"`
	MaxIterations  int                  `json:"maxIterations"`
	Builtin        bool                 `json:"builtin"`
	Selectable     bool                 `json:"selectable"`
	Order          int                  `json:"order"`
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
	hooks                *hooks.Engine
	skills               *skills.Registry
	plugins              *plugin.Registry
	memory               *memory.Manager
	workspace            string
	presets              map[string]*Preset
	presetRepo           *storage.PresetRepo
	settings             *storage.SettingsRepo // M6：故障转移链 / 上下文压缩等运行期配置
	modelFactory         func(providerID, modelID string) (model.ToolCallingChatModel, error)
	resolver             *workspacepkg.Resolver
	lifecycle            *lifecycle.Manager
	conversationProgress bool
	flushBytes           int

	mu     sync.Mutex
	active map[string]string // conversationID → runID（同会话同时只允许一个活跃 Run）

	cancels          sync.Map // runID → context.CancelFunc
	taskPreparations sync.Map // taskRequestKey → preparation completion channel
}

// EngineDeps 引擎依赖。
type EngineDeps struct {
	Bus              *eventbus.Bus
	Registry         *provider.Registry
	ConvRepo         *storage.ConversationRepo
	MsgRepo          *storage.MessageRepo
	RunRepo          *storage.RunRepo
	UsageRepo        *storage.UsageRepo
	OnUsageCommitted func(*storage.UsageAttempt)
	WorkTasks        *workitem.Manager
	TaskRepo         *storage.ConversationTaskRepo
	ToolReg          *tools.Registry
	Approval         *tools.ApprovalManager
	Hooks            *hooks.Engine
	Skills           *skills.Registry
	Plugins          *plugin.Registry
	PresetRepo       *storage.PresetRepo
	Memory           *memory.Manager
	Workspace        string
	// Settings 运行期配置（M6：failover.* 故障转移链、context.* 上下文压缩）。
	Settings *storage.SettingsRepo
	// ModelFactory 测试注入点：非空时替代 Registry 创建模型。
	ModelFactory func(providerID, modelID string) (model.ToolCallingChatModel, error)
	// Lifecycle 登记 Run；为空时用于独立测试或不接入应用停机的场景。
	Lifecycle *lifecycle.Manager
	// Resolver 按会话持久状态解析有效根；为空时兼容应用级 workspace。
	Resolver                   *workspacepkg.Resolver
	EnableConversationProgress bool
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
	return &Engine{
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
		hooks:                hooksEngine,
		plugins:              d.Plugins,
		skills:               d.Skills,
		memory:               d.Memory,
		workspace:            d.Workspace,
		presets:              presets,
		presetRepo:           d.PresetRepo,
		settings:             d.Settings,
		modelFactory:         d.ModelFactory,
		resolver:             d.Resolver,
		lifecycle:            d.Lifecycle,
		conversationProgress: d.EnableConversationProgress,
		flushBytes:           2048,
		active:               make(map[string]string),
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
				return nil, fmt.Errorf("预设 %q 的审批模式无效，请重新选择运行模式", id)
			}
			return presetFromStorage(stored), nil
		}
		if !errors.Is(err, storage.ErrNotFound) {
			return nil, fmt.Errorf("读取预设 %q: %w", id, err)
		}
	}
	return nil, fmt.Errorf("预设 %q 不存在，请重新选择运行模式", id)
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
		MaxIterations:  sp.MaxIterations,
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
	StopReason   storage.RunStopReason
	FailureCode  storage.RunFailureCode
}

// RunOptions 是单次发送的运行期覆盖项；空值使用模型或会话默认值。
type RunOptions struct {
	ReasoningEffort    string
	Workspace          string // 子智能体独立 Worktree 的有效文件根
	WorkspaceOverride  bool   // 显式覆盖会话根；空值表示无目录
	WorkspaceBound     bool
	WorkspaceMode      string
	ProjectID          string
	ToolCeilings       map[string]tools.ToolCeiling
	PermissionCeiling  tools.PermissionMode
	ApprovalMode       tools.PermissionMode // 空值沿用预设默认审批档位
	Source             string
	ParentRunID        string
	PlanID             string
	PlanVersion        int
	PlanMode           bool              // 计划生成、细化与重新规划的强制只读边界
	ValidationCommands map[string]string // 仅用于当前实施 Run 的已确认验证项
	EndpointID         string
	PinModel           bool // 固定数据出口和实际执行模型
	OmitLocalContext   bool // 对比只使用用户提供的共同上下文
	tokenBudget        *goalTokenBudget
	ValidateWorkspace  func(context.Context) error
	fullAccess         *fullAccessExecution
	TaskContinuation   *RunTaskContinuation
	TaskAutoContinue   bool
	taskTokenBudget    *goalTokenBudget
	taskDeadline       time.Time
	GoalID             string
	ScheduleTaskID     string
	workspaceIdentity  string
	previousTaskRunID  string
	progressVersion    int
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
func (e *Engine) run(ctx context.Context, conversationID, content, modelRef, presetID string, preset *Preset, options RunOptions, background bool) (*storage.Message, *storage.Message, <-chan RunResult, error) {
	op, err := e.beginRunOperation(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	ctx = op.Context
	started := false
	defer func() {
		if !started {
			op.Done()
		}
	}()
	if options.TaskContinuation != nil {
		if background || options.PlanMode || (options.Source != "" && options.Source != storage.RunSourceChat) || e.workTasks == nil || e.runRepo == nil {
			return nil, nil, nil, fmt.Errorf("当前执行入口不能领取对话任务")
		}
		releasePreparation, err := e.lockTaskPreparation(ctx, conversationID, options.TaskContinuation)
		if err != nil {
			return nil, nil, nil, err
		}
		defer releasePreparation()
		existing, err := e.runRepo.FindTaskContinuation(ctx, conversationID, options.TaskContinuation.storageInput(), content)
		if err == nil {
			return existing.UserMessage, existing.AssistantMessage, nil, nil
		}
		if !errors.Is(err, storage.ErrNotFound) {
			return nil, nil, nil, err
		}
	}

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
	release := func() {}
	if !background {
		e.mu.Lock()
		_, busy := e.active[conversationID]
		if !busy {
			e.active[conversationID] = runID
		}
		e.mu.Unlock()
		if busy {
			return nil, nil, nil, fmt.Errorf("conversation %s is already generating", conversationID)
		}
		release = func() {
			e.mu.Lock()
			delete(e.active, conversationID)
			e.mu.Unlock()
		}
	}
	defer func() {
		if !started {
			release()
		}
	}()

	conv, err := e.convRepo.Get(ctx, conversationID)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("conversation not found: %w", err)
	}
	options.ProjectID = conv.ProjectID
	workspaceExplicit := options.WorkspaceOverride || options.Workspace != ""
	switch {
	case options.WorkspaceOverride:
		if options.Workspace == "" {
			options.WorkspaceBound = false
			options.WorkspaceMode = storage.WorkspaceUnbound
			break
		}
		canonical, _, err := workspacepkg.CanonicalizeDirectory(options.Workspace)
		if err != nil {
			return nil, nil, nil, err
		}
		options.Workspace = canonical
		options.WorkspaceBound = true
		options.WorkspaceMode = storage.WorkspaceBound
	case options.Workspace != "":
		canonical, _, err := workspacepkg.CanonicalizeDirectory(options.Workspace)
		if err != nil {
			return nil, nil, nil, err
		}
		options.Workspace = canonical
		options.WorkspaceBound = true
		options.WorkspaceMode = storage.WorkspaceBound
	case e.resolver != nil:
		effective, err := e.resolver.Resolve(ctx, conversationID)
		if err != nil {
			return nil, nil, nil, err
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
				return nil, nil, nil, err
			}
			options.Workspace = canonical
			options.WorkspaceMode = storage.WorkspaceLegacy
		}
	}
	options.ValidateWorkspace = func(validateCtx context.Context) error {
		if workspaceExplicit {
			if !options.WorkspaceBound {
				return nil
			}
			canonical, _, err := workspacepkg.CanonicalizeDirectory(options.Workspace)
			if err != nil {
				return err
			}
			if canonical != options.Workspace {
				return fmt.Errorf("workspace changed during run")
			}
			return nil
		}
		if e.resolver != nil {
			effective, err := e.resolver.Resolve(validateCtx, conversationID)
			if err != nil {
				return err
			}
			if effective.Mode != options.WorkspaceMode || effective.Path != options.Workspace {
				return fmt.Errorf("conversation workspace changed during run")
			}
			return nil
		}
		if options.WorkspaceBound {
			canonical, _, err := workspacepkg.CanonicalizeDirectory(options.Workspace)
			if err != nil {
				return err
			}
			if canonical != options.Workspace {
				return fmt.Errorf("workspace changed during run")
			}
		}
		return nil
	}
	if e.workTasks != nil && (managesConversationTask(options) || options.PlanID != "") {
		if err := prepareTaskDirectory(&options); err != nil {
			return nil, nil, nil, err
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
		preset.Tools = append([]string(nil), access.scope.ToolNames...)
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
				grant.Revoke()
				access.onScopeChanged()
				return err
			}
			return nil
		}
	}

	prepared, err := e.prepareRun(ctx, runID, conv, content, modelRef, providerID, modelID, preset, options)
	if err != nil {
		return nil, nil, nil, err
	}
	if prepared.replayed {
		if options.fullAccess != nil && options.fullAccess.grant != nil {
			options.fullAccess.grant.Revoke()
			options.fullAccess.grant = nil
		}
		return prepared.UserMessage, prepared.AssistantMessage, nil, nil
	}
	return e.startPrepared(ctx, op, prepared, release, &started)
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
	if options.PlanMode {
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
		RunID: runID, ConversationID: conv.ID, ProjectID: options.ProjectID, Source: source,
		Status: storage.RunRunning, Content: content, PlanID: options.PlanID, PlanVersion: options.PlanVersion,
		ParentRunID: options.ParentRunID, ModelRef: modelRef, EndpointID: options.EndpointID,
		PresetID: preset.ID, WorkspacePath: options.Workspace, WorkspaceMode: options.WorkspaceMode,
		ConfigJSON:        string(configJSON),
		WorkspaceIdentity: options.workspaceIdentity, GoalID: options.GoalID, ScheduleTaskID: options.ScheduleTaskID,
		ProgressVersion: e.ConversationProgressVersion(source),
	}
	if options.TaskContinuation != nil {
		continuation := options.TaskContinuation.storageInput()
		recordInput.TaskContinuation = &continuation
	}
	if options.fullAccess != nil {
		recordInput.FullAccess = &options.fullAccess.authorization
	}
	record, err := e.runRepo.Prepare(ctx, recordInput)
	if err != nil {
		return nil, err
	}
	prepared.UserMessage, prepared.AssistantMessage = record.UserMessage, record.AssistantMessage
	prepared.Options.previousTaskRunID = record.Run.ContinuationOfRunID
	prepared.Options.progressVersion = record.ProgressVersion
	prepared.replayed = record.Replayed
	return prepared, nil
}

// RunPrepared 执行已经完成持久化准备的 Run；不再创建初始消息或重新分配 Run ID。
func (e *Engine) RunPrepared(ctx context.Context, prepared *PreparedRun) (*storage.Message, *storage.Message, <-chan RunResult, error) {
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
	op, err := e.beginRunOperation(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	ctx = op.Context
	started := false
	defer func() {
		if !started {
			op.Done()
		}
	}()
	release := func() {}
	e.mu.Lock()
	_, busy := e.active[prepared.Conversation.ID]
	if !busy {
		e.active[prepared.Conversation.ID] = prepared.RunID
	}
	e.mu.Unlock()
	if busy {
		return nil, nil, nil, fmt.Errorf("conversation %s is already generating", prepared.Conversation.ID)
	}
	release = func() {
		e.mu.Lock()
		delete(e.active, prepared.Conversation.ID)
		e.mu.Unlock()
	}
	defer func() {
		if !started {
			release()
		}
	}()
	if prepared.Options.ValidateWorkspace != nil {
		if err := prepared.Options.ValidateWorkspace(ctx); err != nil {
			return nil, nil, nil, err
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
	case storage.RunSourcePlanGeneration, storage.RunSourceCompare:
		return storage.ProgressVersionLegacy
	default:
		return storage.ProgressVersionOrdered
	}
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
	if !strings.Contains(effective.SystemPrompt, plan.StructuredOutputInstruction) {
		effective.SystemPrompt += plan.StructuredOutputInstruction
	}
	return &effective, nil
}

func (e *Engine) startPrepared(ctx context.Context, op *lifecycle.Operation, prepared *PreparedRun, release func(), started *bool) (*storage.Message, *storage.Message, <-chan RunResult, error) {
	done := make(chan RunResult, 1)
	loopCtx, loopCancel := context.WithCancel(ctx)
	*started = true
	go func() {
		defer loopCancel()
		defer op.Done()
		current := prepared
		var result RunResult
		for {
			runCtx, runCancel := context.WithCancel(loopCtx)
			var deadlineCancel context.CancelFunc
			if !current.Options.taskDeadline.IsZero() {
				runCtx, deadlineCancel = context.WithDeadline(runCtx, current.Options.taskDeadline)
			}
			e.cancels.Store(current.RunID, loopCancel)
			result = e.runADK(runCtx, op.FinishContext, current.RunID, current.Conversation, current.AssistantMessage,
				current.ProviderID, current.ModelID, current.Preset, current.Options)
			runCancel()
			if deadlineCancel != nil {
				deadlineCancel()
			}
			if access := current.Options.fullAccess; access != nil {
				access.grant.Revoke()
			}
			if e.approval != nil {
				e.approval.ClearRunAllow(current.Conversation.ID, current.RunID)
			}
			if !current.Options.TaskAutoContinue || current.Options.fullAccess != nil {
				e.cancels.Delete(current.RunID)
				break
			}
			if loopCtx.Err() != nil {
				e.publishTaskSnapshot(current.Conversation.ID, current.RunID)
				e.cancels.Delete(current.RunID)
				break
			}
			next, err := e.prepareTaskAutoContinuation(loopCtx, current)
			if err != nil {
				log.Printf("[walle] task auto-continuation stopped run=%s: %v", current.RunID, err)
				e.publishTaskSnapshot(current.Conversation.ID, current.RunID)
			}
			e.cancels.Delete(current.RunID)
			if next == nil {
				break
			}
			current = next
		}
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

func (e *Engine) buildWorkspaceInstruction(ctx context.Context, preset *Preset, workspace string) string {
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

	if e.skills != nil {
		idx := e.skills.Index()
		if len(idx) > 0 {
			sb += "\n\n## 可用技能\n任务与某技能匹配时，用 load_skill 工具加载其完整指令后遵循：\n"
			for _, s := range idx {
				sb += fmt.Sprintf("- %s：%s\n", s.Name, s.Description)
			}
		}
	}

	if e.memory != nil {
		if idx := e.memory.IndexText(context.Background()); idx != "" {
			sb += "\n\n" + idx
		}
	}

	if e.plugins != nil {
		if idx := e.plugins.IndexText(); idx != "" {
			sb += "\n\n" + idx
		}
	}
	return sb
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
	seq := &seqCounter{}
	bgCtx := finishCtx
	ctx, usageObserver := e.observeRunUsage(ctx, bgCtx, runID, options, providerID, modelID)
	var fullText strings.Builder
	defer func() { result.Text = fullText.String() }()
	recordUsage := func(usage *schema.TokenUsage) {
		result.InputTokens += usage.PromptTokens
		result.OutputTokens += usage.CompletionTokens
		metrics.recordUsage(usage)
	}

	publish := func(t events.EventType, payload any) {
		e.bus.Publish("chat:event", events.StreamEvent{
			ConversationID:  conv.ID,
			MessageID:       assistantMsg.ID,
			RunID:           runID,
			Type:            t,
			Seq:             seq.Next(),
			Payload:         payload,
			Timestamp:       time.Now().UnixMilli(),
			OmitDiagnostics: options.fullAccess != nil || t == events.EventConversationProgressChanged || t == events.EventConversationObservabilityChanged,
		})
	}
	emit := func(t events.EventType, payload any) {
		now := time.Now()
		if t == events.EventDone || t == events.EventError {
			publish(events.EventRunMetrics, metrics.snapshot(now, false))
		}
		publish(t, payload)
		if t == events.EventUsage {
			publish(events.EventRunMetrics, metrics.snapshot(now, true))
		}
	}
	publish(events.EventRunMetrics, metrics.snapshot(metrics.started, true))
	var progress *conversationProgress
	modelCtx := ctx
	if options.progressVersion == storage.ProgressVersionOrdered {
		var stop context.CancelCauseFunc
		modelCtx, stop = context.WithCancelCause(ctx)
		defer stop(nil)
		progress = newConversationProgress(e.msgRepo, storage.ProgressOwner{ConversationID: conv.ID, RunID: runID, MessageID: assistantMsg.ID}, bgCtx,
			func(payload events.ConversationProgressChangedPayload) {
				publish(events.EventConversationProgressChanged, payload)
			}, stop)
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
			if usageObserver != nil {
				input.UsageMetrics = runUsageMetrics(metrics.started, metrics.payload.FirstReplyMs)
				input.UsageMetricsRevision = new(int64)
			}
			if e.workTasks != nil && managesConversationTask(options) {
				if input.StopReason != storage.RunStopScopeChanged && input.StopReason != storage.RunStopUnknownEffect {
					checkpoint, err := e.buildTaskCheckpoint(bgCtx, options.Workspace, conv.ID, runID)
					if err != nil {
						input.TaskCheckpointUnavailable = true
					} else {
						input.Checkpoint = checkpoint
					}
				}
			}
			if progress != nil {
				input.ProgressTail = progress.terminalTail()
				input.ProgressCommit = &storage.ProgressCommit{}
			}
			if err := e.runRepo.Finish(bgCtx, input); err != nil {
				return err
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
	persistenceFailure := func(err error) RunResult {
		result.FailureCode = storage.RunFailureInternal
		emit(events.EventError, events.ErrorPayload{Code: "persistence_error", Message: err.Error(), Retryable: true, FailureCode: string(result.FailureCode)})
		result.Status, result.Err = storage.StatusError, err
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
		case (options.tokenBudget != nil || !options.taskDeadline.IsZero()) && errors.Is(ctx.Err(), context.DeadlineExceeded):
			result.StopReason, result.FailureCode = storage.RunStopBudgetExhausted, storage.RunFailureBudgetExhausted
		}
		if err := finish(storage.StatusCancelled, "", ""); err != nil {
			return persistenceFailure(err)
		}
		emit(events.EventDone, events.DonePayload{Status: "cancelled"})
		result.Status, result.Err = storage.StatusCancelled, ctx.Err()
		return result
	}
	fail := func(code string, err error) RunResult {
		stopReason, failureCode := classifyTaskFailure(code, err, taskBudgetDeadlineActive(options, ctx))
		if ctx.Err() != nil && stopReason != storage.RunStopUnknownEffect {
			return cancelRun()
		}
		result.StopReason, result.FailureCode = stopReason, failureCode
		log.Printf("[walle] run failed code=%s stop_reason=%s failure_code=%s", code, stopReason, failureCode)
		notice := err.Error()
		retryable := stopReason == storage.RunStopTemporaryFailure
		if code == "provider_error" || code == "run_error" || code == "agent_error" {
			if classified := provider.ClassifyError(err); classified != err {
				var typed *provider.ClassifiedError
				if errors.As(classified, &typed) {
					notice = typed.Message
					retryable = typed.Retryable
				}
			}
		}
		if stopReason == storage.RunStopIterationLimit {
			code = "iteration_limit"
			notice = iterationLimitMessage
			retryable = true
		}
		if errors.Is(err, tools.ErrConversationProgress) {
			code = "conversation_progress"
			notice = tools.ErrConversationProgress.Error()
			err = tools.ErrConversationProgress
		}
		if options.fullAccess != nil && (code == "run_error" || code == "provider_error") {
			err = fmt.Errorf("完全访问 Run 无法继续，已停止本轮")
			notice = err.Error()
		}
		if finishErr := finish(storage.StatusError, code, notice); finishErr != nil {
			return persistenceFailure(finishErr)
		}
		emit(events.EventError, events.ErrorPayload{Code: code, Message: notice, Retryable: retryable, FailureCode: string(result.FailureCode)})
		result.Status, result.Err = storage.StatusError, err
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
	if ctx.Err() != nil {
		return cancelRun()
	}
	var taskFacts *storage.TaskResumeFacts
	if e.workTasks != nil && (managesConversationTask(options) || options.PlanID != "") {
		facts, err := e.workTasks.ResumeFacts(ctx, conv.ID, runID)
		if err != nil && !errors.Is(err, storage.ErrNotFound) {
			return fail("task_context", err)
		}
		taskFacts = facts
		if options.TaskContinuation != nil {
			if facts == nil || facts.Task == nil {
				return fail("task_context", errTaskScopeChanged)
			}
			if err := verifyTaskEvidence(ctx, options.Workspace, facts); err != nil {
				return fail("task_context", err)
			}
			if err := verifyTaskBaseline(ctx, options.Workspace, facts.Checkpoint, facts.Operations); err != nil {
				return fail("task_context", err)
			}
		}
	}
	if options.PlanMode {
		for _, event := range []string{hooks.EventPreToolUse, hooks.EventPostToolUse} {
			if matches := e.hooks.Matching(event, preset.Tools); len(matches) > 0 {
				return fail("plan_read_only", fmt.Errorf("plan mode blocks executable %s hook matching %q before any model or hook call", event, matches[0].Matcher))
			}
		}
	}

	// 1. 历史 + 系统提示（M6 T8：超窗时中间历史经小模型摘要压缩）
	msgs, err := e.buildRunMessages(ctx, conv, assistantMsg.ID, providerID, modelID, options.PinModel)
	if err != nil {
		return fail("history_error", err)
	}
	if taskFacts != nil {
		previous, err := e.previousTaskRun(ctx, conv.ID, runID, options.previousTaskRunID, taskFacts)
		if err != nil {
			return fail("task_context", err)
		}
		msgs = withTaskResumeMessage(msgs, taskResumeText(taskFacts, previous))
	}

	// 2. ChatModel
	var cm model.ToolCallingChatModel
	if access := options.fullAccess; access != nil {
		cm, err = e.registry.OpenFullAccessModel(ctx, access.scope.endpoint, options.ValidateWorkspace)
	} else {
		cm, err = e.chatModelWithEffort(ctx, providerID, modelID, options.ReasoningEffort)
	}
	if err != nil {
		return fail("provider_error", err)
	}
	if budget := options.tokenBudget; budget != nil {
		cm = &goalBudgetModel{ToolCallingChatModel: cm, budget: budget, contextWindow: e.modelContextWindow(providerID, modelID)}
	} else if options.taskTokenBudget != nil {
		cm = &goalBudgetModel{ToolCallingChatModel: cm, budget: options.taskTokenBudget, contextWindow: e.modelContextWindow(providerID, modelID)}
	}

	// 3. 工具集（守卫包装 + 白名单过滤 + Hooks 链）
	var preHook tools.PreToolHook = func(ctx context.Context, name string, input json.RawMessage) error {
		return e.executeTaskPreHook(ctx, hooks.EventPreToolUse, hooks.HookContext{
			Event: hooks.EventPreToolUse, Tool: name, Input: input,
			Workspace: options.Workspace, ConversationID: conv.ID, RunID: runID,
		})
	}
	var postHook tools.PostToolHook = func(ctx context.Context, name string, input json.RawMessage, output string, execErr error) error {
		hook := hooks.HookContext{
			Event: hooks.EventPostToolUse, Tool: name, Input: input, Output: output,
			Workspace: options.Workspace, ConversationID: conv.ID, RunID: runID,
		}
		return e.executeTaskHook(ctx, hooks.EventPostToolUse, hook, func(callCtx context.Context) error {
			reportTaskHookResult(callCtx, e.hooks.RunPostResult(callCtx, hook))
			return nil
		})
	}
	if options.fullAccess != nil {
		preHook, postHook = nil, nil
	}
	guarded, err := e.toolReg.WrapWhitelist(preset.Tools, preHook, postHook)
	if err != nil {
		return fail("tools_error", err)
	}
	allowedTools := make(map[string]*tools.GuardedTool, len(guarded))
	selectedTools := guarded[:0]
	toolCeilings := make(map[string]tools.ToolCeiling, len(guarded))
	for _, base := range guarded {
		guard := base.(*tools.GuardedTool)
		if options.Source == storage.RunSourceGoal && options.tokenBudget != nil && (guard.Name == "task" || guard.Name == "task_batch") {
			continue
		}
		allowedTools[guard.Name] = guard
		selectedTools = append(selectedTools, guard)
		toolCeilings[guard.Name] = tools.ToolCeiling{Identity: guard.Identity, Version: guard.Version, Revision: guard.Revision, Risk: guard.Risk}
	}
	invokeTool := func(ctx context.Context, name, args string) (string, error) {
		guard := allowedTools[name]
		if guard == nil {
			return "", fmt.Errorf("当前运行模式未启用工具 %q", name)
		}
		return guard.InvokableRun(tools.WithoutToolCallProgress(ctx), args)
	}

	// 4. 多模型故障转移（M6 T6/D4）：settings failover.chain 配置化转移链，
	// 经 ADK 原生 ModelFailoverConfig 装配；未配置时返回 nil，行为与现状一致。
	curProviderID, curModelID := providerID, modelID
	failoverSettings := e.loadFailoverSettings(ctx)
	if options.PinModel {
		failoverSettings.Enabled = false
	}
	failoverCfg := e.buildFailoverConfig(failoverSettings, MakeModelRef(providerID, modelID),
		func(fromRef, toRef string, attempt uint, reason string) {
			if p, m, perr := ParseModelRef(toRef); perr == nil {
				// 用量归属随实际模型切换（usage 事件带 providerId/model，落库不变）
				curProviderID, curModelID = p, m
			}
			emit(events.EventModelFailover, modelFailoverPayload{FromModel: fromRef, ToModel: toRef, Reason: reason, Attempt: attempt})
		})

	// 5. 创建 ADK Agent + Runner
	instruction := preset.SystemPrompt
	if !options.OmitLocalContext {
		instruction = e.buildWorkspaceInstruction(ctx, preset, options.Workspace)
	}
	if taskFacts != nil {
		instruction += taskResumeSystemInstruction
	}
	var handlers []adk.ChatModelAgentMiddleware
	if progress != nil {
		progress.allowed = make(map[string]bool, len(allowedTools))
		for name := range allowedTools {
			progress.allowed[name] = true
		}
		handlers = append(handlers, progress)
	}
	if usageObserver != nil {
		handlers = append(handlers, &usageLogicalMiddleware{})
	}
	agent, err := adk.NewChatModelAgent(bgCtx, &adk.ChatModelAgentConfig{
		Name:        "walle",
		Description: "walle 个人智能体",
		Instruction: instruction,
		Model:       cm,
		ToolsConfig: adk.ToolsConfig{
			ToolsNodeConfig: compose.ToolsNodeConfig{
				Tools:               selectedTools,
				ExecuteSequentially: true, // 审批场景下串行更可控
			},
		},
		MaxIterations:       preset.MaxIterations,
		ModelFailoverConfig: failoverCfg,
		Handlers:            handlers,
	})
	if err != nil {
		return fail("agent_error", err)
	}
	runner := adk.NewRunner(bgCtx, adk.RunnerConfig{Agent: agent, EnableStreaming: true})

	// 只把确认过的验证项交给对应实施 Run。子 Run 不继承父 Run 的证据身份。
	var verification *tools.RunVerification
	if options.Source == storage.RunSourcePlanImplementation && !options.PlanMode && options.PlanID != "" && options.PlanVersion > 0 && len(options.ValidationCommands) > 0 {
		verification = &tools.RunVerification{
			PlanID: options.PlanID, Version: options.PlanVersion, Commands: options.ValidationCommands, FinishContext: bgCtx,
		}
	}
	// RunContext 注入：守卫工具据此审批
	toolContext := &tools.RunContext{
		ConversationID:       conv.ID,
		ProjectID:            options.ProjectID,
		RunID:                runID,
		MessageID:            assistantMsg.ID,
		Workspace:            options.Workspace,
		WorkspaceMode:        options.WorkspaceMode,
		WorkspaceBound:       options.WorkspaceBound,
		ToolCeilings:         toolCeilings,
		ValidateWorkspace:    options.ValidateWorkspace,
		InvokeTool:           invokeTool,
		PermissionMode:       preset.PermissionMode,
		Approval:             e.approval,
		Verification:         verification,
		RequireFreshApproval: options.TaskContinuation != nil || options.Source == storage.RunSourcePlanImplementation || options.Source == storage.RunSourceGoal,
	}
	if e.workTasks != nil && managesConversationTask(options) {
		toolContext.OperationJournal = e.workTasks
		toolContext.OperationFinishContext = bgCtx
		toolContext.AuthorizedOperationRetries = taskOperationRetries(taskFacts)
		toolContext.ApprovalWaiting = tools.NewApprovalWaitState(bgCtx, func(waitCtx context.Context, waiting bool) error {
			return e.workTasks.SetApprovalWaiting(waitCtx, conv.ID, runID, waiting)
		})
	}
	if options.fullAccess != nil {
		toolContext.FullAccess = options.fullAccess.grant
		toolContext.MarkFullAccessUnverified = func(callCtx context.Context) error {
			return e.runRepo.MarkFullAccessUnverified(callCtx, runID)
		}
	}
	if progress != nil {
		toolContext.Progress = progress
	}
	runCtx := tools.WithRunContext(modelCtx, toolContext)

	// 6. 迭代事件并翻译
	var buf strings.Builder
	tracker := newToolCallTracker()
	// 运行结束时有工具未返回结果（取消/异常/事件缺失）→ 补发 error 结果，避免前端永久运行中
	flushUnfinishedTools := func() {
		for _, call := range tracker.unfinished(time.Now()) {
			emit(events.EventToolResult, toolResultPayloadWithDuration(call.ID, call.Name, "", "error", "运行结束，但工具未返回结果", call.DurationMs))
			tracker.finishedCall(call.ID)
		}
	}
	// 流式工具调用分片累积：OpenAI 兼容流按 chunk 下发参数片段，片段不是合法 JSON，
	// 直接 emit 会令整个事件序列化失败被 Wails 丢弃（前端工具卡片永不渲染）；
	// 按 toolCallId 累积（无 id 的后续分片按 index 归位），流结束时补发参数完整的调用。
	type toolCallFrag struct {
		id    string
		name  string
		args  strings.Builder
		start time.Time
	}
	toolFrags := make(map[string]*toolCallFrag)
	var toolFragOrder []string
	fragKeyByIndex := map[int]string{} // chunk.ToolCalls[].Index → 分片归属 key
	lastFragKey := ""
	flushToolFrags := func() {
		for _, key := range toolFragOrder {
			frag := toolFrags[key]
			if frag.id == "" {
				continue // 无 id 的调用无法与 tool_result 关联，跳过
			}
			emit(events.EventToolCall, toolCallPayload(frag.id, frag.name, frag.args.String(), "running"))
			tracker.started(frag.id, frag.name, frag.start)
		}
		toolFrags = make(map[string]*toolCallFrag)
		toolFragOrder = nil
		fragKeyByIndex = map[int]string{}
		lastFragKey = ""
	}
	var thinkBuf strings.Builder
	cancelled := false

	flush := func() error {
		if buf.Len() > 0 {
			content := buf.String()
			if progress == nil {
				if err := e.msgRepo.AppendPart(bgCtx, &storage.MessagePart{MessageID: assistantMsg.ID, Type: storage.PartText, Content: content}); err != nil {
					return fmt.Errorf("append assistant text: %w", err)
				}
			}
			buf.Reset()
			fullText.WriteString(content)
		}
		if thinkBuf.Len() > 0 {
			content := thinkBuf.String()
			if err := e.msgRepo.AppendPart(bgCtx, &storage.MessagePart{MessageID: assistantMsg.ID, Type: storage.PartThinking, Content: content}); err != nil {
				return fmt.Errorf("append assistant thinking: %w", err)
			}
			thinkBuf.Reset()
		}
		return nil
	}

	iter := runner.Run(runCtx, msgs)
	for {
		ev, ok := iter.Next()
		if progress != nil {
			if err := progress.failure(); err != nil {
				if flushErr := flush(); flushErr != nil {
					flushUnfinishedTools()
					return fail("persistence_error", flushErr)
				}
				flushUnfinishedTools()
				return fail("conversation_progress", err)
			}
		}
		if !ok {
			break
		}

		if ev.Err != nil {
			if err := flush(); err != nil {
				flushUnfinishedTools()
				return fail("persistence_error", err)
			}
			if ctx.Err() != nil || errors.Is(ev.Err, context.Canceled) {
				cancelled = true
				break
			}
			if options.fullAccess == nil {
				notice := ev.Err.Error()
				if errors.Is(ev.Err, tools.ErrConversationProgress) {
					notice = tools.ErrConversationProgress.Error()
				}
				if stopReason, _ := classifyTaskFailure("run_error", ev.Err, taskBudgetDeadlineActive(options, ctx)); stopReason == storage.RunStopIterationLimit {
					notice = iterationLimitMessage
				}
				if err := e.msgRepo.AppendPart(bgCtx, &storage.MessagePart{MessageID: assistantMsg.ID, Type: storage.PartError, Content: notice}); err != nil {
					return persistenceFailure(err)
				}
			}
			flushUnfinishedTools()
			return fail("run_error", ev.Err)
		}

		if ev.Output == nil || ev.Output.MessageOutput == nil {
			continue
		}
		mo := ev.Output.MessageOutput

		if mo.IsStreaming {
			// 流式：逐 chunk 消费
			if mo.MessageStream != nil {
				var usage *schema.TokenUsage
				var streamErr error
				var timing textStreamTiming
				var modelOutputID string
				for {
					chunk, recvErr := mo.MessageStream.Recv()
					if recvErr != nil {
						if !errors.Is(recvErr, io.EOF) {
							streamErr = recvErr
						}
						break
					}
					if chunk == nil {
						continue
					}
					if modelOutputID == "" {
						modelOutputID = adk.GetMessageID(chunk)
					}
					timing.observe(chunk, time.Now())
					if chunk.ReasoningContent != "" {
						thinkBuf.WriteString(chunk.ReasoningContent)
						if progress != nil {
							if err := progress.thinking(modelOutputID, chunk.ReasoningContent); err != nil {
								streamErr = err
								break
							}
						}
						emit(events.EventThinking, map[string]any{"text": chunk.ReasoningContent})
					}
					if chunk.Content != "" {
						if progress == nil || mo.Role == schema.Assistant {
							buf.WriteString(chunk.Content)
						}
						if err := emitDelta(modelOutputID, mo.Role, chunk.Content); err != nil {
							streamErr = err
							break
						}
						if buf.Len() >= e.flushBytes {
							if err := flush(); err != nil {
								mo.MessageStream.Close()
								flushUnfinishedTools()
								return fail("persistence_error", err)
							}
						}
					}
					for _, tc := range chunk.ToolCalls {
						idx := 0
						if tc.Index != nil {
							idx = *tc.Index
						}
						// 归位：有 id 用 id；无 id 的后续分片按 index 找同一调用（并行调用交错时靠 index）
						key := tc.ID
						if key == "" {
							if k, ok := fragKeyByIndex[idx]; ok {
								key = k
							} else {
								key = lastFragKey
							}
						} else {
							fragKeyByIndex[idx] = key
						}
						frag, ok := toolFrags[key]
						if !ok {
							frag = &toolCallFrag{id: tc.ID, name: tc.Function.Name, start: time.Now()}
							toolFrags[key] = frag
							toolFragOrder = append(toolFragOrder, key)
						}
						if frag.name == "" {
							frag.name = tc.Function.Name
						}
						frag.args.WriteString(tc.Function.Arguments)
						lastFragKey = key
					}
					if rm := chunk.ResponseMeta; rm != nil && rm.Usage != nil {
						usage = rm.Usage
					}
				}
				mo.MessageStream.Close()
				if usage != nil {
					if mo.Role == schema.Assistant && streamErr == nil && ctx.Err() == nil {
						if rate := timing.tokensPerSecond(usage); rate > 0 {
							metrics.payload.OutputTokensPerSecond = rate
						}
					}
					entry := events.UsagePayload{InputTokens: usage.PromptTokens, OutputTokens: usage.CompletionTokens, ProviderID: curProviderID, Model: curModelID}
					recordUsage(usage)
					emit(events.EventUsage, entry)
				}
				// 模型流结束：补发累积完整的工具调用（此时参数才是合法 JSON）
				flushToolFrags()
				if streamErr != nil {
					if err := flush(); err != nil {
						flushUnfinishedTools()
						return fail("persistence_error", err)
					}
					flushUnfinishedTools()
					if progress != nil {
						if err := progress.failure(); err != nil {
							return fail("conversation_progress", err)
						}
					}
					if errors.Is(streamErr, tools.ErrConversationProgress) {
						return fail("conversation_progress", streamErr)
					}
					return fail("run_error", streamErr)
				}
			}
			continue
		}

		// 非流式：整条消息
		msg := mo.Message
		if msg == nil {
			continue
		}
		switch mo.Role {
		case schema.Assistant:
			for _, tc := range msg.ToolCalls {
				emit(events.EventToolCall, toolCallPayload(tc.ID, tc.Function.Name, tc.Function.Arguments, "running"))
				tracker.started(tc.ID, tc.Function.Name, time.Now())
			}
			if msg.Content != "" {
				buf.WriteString(msg.Content)
				if err := emitDelta(adk.GetMessageID(msg), mo.Role, msg.Content); err != nil {
					if flushErr := flush(); flushErr != nil {
						flushUnfinishedTools()
						return fail("persistence_error", flushErr)
					}
					flushUnfinishedTools()
					return fail("conversation_progress", err)
				}
			}
			if rm := msg.ResponseMeta; rm != nil && rm.Usage != nil {
				usage := events.UsagePayload{InputTokens: rm.Usage.PromptTokens, OutputTokens: rm.Usage.CompletionTokens, ProviderID: curProviderID, Model: curModelID}
				recordUsage(rm.Usage)
				emit(events.EventUsage, usage)
			}
		case schema.Tool:
			status := "done"
			var durationMs int64
			if start, ok := tracker.start[msg.ToolCallID]; ok {
				durationMs = time.Since(start).Milliseconds()
			}
			tracker.finishedCall(msg.ToolCallID)
			emit(events.EventToolResult, toolResultPayloadWithDuration(msg.ToolCallID, mo.ToolName, msg.Content, status, "", durationMs))
		}
	}

	if err := flush(); err != nil {
		flushUnfinishedTools()
		return fail("persistence_error", err)
	}
	if cancelled || ctx.Err() != nil {
		flushUnfinishedTools()
		return cancelRun()
	}
	flushUnfinishedTools()
	if usageObserver != nil && usageObserver.failed.Load() {
		return fail("usage_persistence", provider.ErrUsagePersistence)
	}
	if err := finish(storage.StatusDone, "", ""); err != nil {
		return persistenceFailure(err)
	}
	emit(events.EventDone, events.DonePayload{Status: "done"})
	result.Status = storage.StatusDone
	return result
}

// buildMessages 组装模型输入：system + 历史（排除本次 assistant 占位与 error 消息）。
// M6 T8/D8：估算超窗时中间历史经小模型摘要压缩，保留 system + 最近 N 轮。
func (e *Engine) buildMessages(ctx context.Context, conv *storage.Conversation, excludeMessageID, providerID, modelID string) ([]*schema.Message, error) {
	return e.buildRunMessages(ctx, conv, excludeMessageID, providerID, modelID, false)
}

func (e *Engine) buildRunMessages(ctx context.Context, conv *storage.Conversation, excludeMessageID, providerID, modelID string, pinModel bool) ([]*schema.Message, error) {
	history, err := e.msgRepo.ListByConversation(ctx, conv.ID)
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
		var text strings.Builder
		for _, p := range mwp.Parts {
			if p.Type == storage.PartText {
				text.WriteString(p.Content)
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

	if pinModel {
		setUsageCompression(ctx, "pinned")
		return msgs, nil
	}
	cfg := e.loadCompressSettings(ctx)
	if cfg.SummarizeModel == "" && usageObservationFrom(ctx) != nil {
		cfg.SummarizeModel = MakeModelRef(providerID, modelID)
	}
	maxTokens := e.resolveMaxTokens(ctx, cfg, providerID, modelID)
	return e.compressHistory(ctx, msgs, cfg, maxTokens), nil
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

type seqCounter struct{ n int64 }

func (s *seqCounter) Next() int64 { return atomic.AddInt64(&s.n, 1) }

func newRunID() string {
	return "run-" + uuid.NewString()
}

// 确保 model 包被引用（ChatModel 返回类型）
var _ model.ToolCallingChatModel
