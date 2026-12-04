// Package agent 是 walle 的 Agent 运行时：基于 Eino ADK 的 ReAct 引擎、
// 子智能体派生（task / task_batch）、Git Worktree 隔离、多模型故障转移与上下文压缩。
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"strings"
	"sync"
	"sync/atomic"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/hooks"
	"walle-agent/internal/memory"
	"walle-agent/internal/plugin"
	"walle-agent/internal/provider"
	"walle-agent/internal/skills"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"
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

// Preset 是运行模式预设（T9 落库前的内存形态）。
type Preset struct {
	ID             string
	Name           string
	SystemPrompt   string
	Tools          []string // 白名单；["*"] 全部
	PermissionMode tools.PermissionMode
	MaxIterations  int
	Builtin        bool
}

// BuiltinPresets 内置预设（T9 迁移到 presets 表）。
// BuiltinPresets 返回内置预设定义（启动时种子落库）。
func BuiltinPresets() []Preset {
	return []Preset{
		{
			ID: "standard", Name: "标准", Builtin: true,
			SystemPrompt:   "你是 walle，一个本地优先的个人智能体。回答使用与用户相同的语言，简洁直接。遇到多步骤任务时，使用 TaskCreate 建立本轮工作项，开始和完成时用 TaskUpdate 更新状态，并用 TaskList/TaskGet 跟踪本轮进度。",
			Tools:          []string{"*"},
			PermissionMode: tools.PermBalanced,
			MaxIterations:  25,
		},
		{
			ID: "plan", Name: "计划", Builtin: true,
			SystemPrompt:   "你是 walle 的计划模式。只读地分析问题并输出实施计划，不做任何修改。计划用编号步骤列出，标注涉及的文件。",
			Tools:          []string{"file_read", "dir_list", "grep", "web_fetch"},
			PermissionMode: tools.PermStrict,
			MaxIterations:  10,
		},
		{
			ID: "minimal", Name: "极简", Builtin: true,
			SystemPrompt:   "你是 walle 的极简模式。",
			Tools:          []string{"file_read", "file_write", "shell_exec"},
			PermissionMode: tools.PermStrict,
			MaxIterations:  10,
		},
		{
			ID: "creator", Name: "创造", Builtin: true,
			SystemPrompt:   "你是 walle 的创造模式：按用户需求创建可复用的工具插件。遵循 load_skill(\"plugin-dev\") 加载的插件开发规范；create_tool 生成 → test_tool 验证 → register_tool 固化，三步缺一不可。",
			Tools:          []string{"file_read", "dir_list", "grep", "web_fetch", "create_tool", "test_tool", "register_tool"},
			PermissionMode: tools.PermBalanced,
			MaxIterations:  20,
		},
		{
			ID: "ptc", Name: "编排", Builtin: true,
			SystemPrompt:   "你是 walle 的编排模式（PTC）：优先用 run_program 编写 JavaScript 程序编排多个工具调用，中间结果在程序内处理，只把最终结果返回给用户。单步简单操作可直接调用工具。",
			Tools:          []string{"*"},
			PermissionMode: tools.PermBalanced,
			MaxIterations:  15,
		},
		{
			ID: "auto", Name: "自动", Builtin: true,
			SystemPrompt:   "你是 walle 的自动模式：所有工具直接执行，无需逐次审批。适用于可信的自动化场景（headless/定时任务）；Hooks 仍可拦截。",
			Tools:          []string{"*"},
			PermissionMode: tools.PermAuto,
			MaxIterations:  25,
		},
	}
}

// DefaultPreset 返回标准预设。
func DefaultPreset() *Preset {
	p := BuiltinPresets()[0]
	return &p
}

// Engine 是 walle 的 Agent 运行时（M2：基于 Eino ADK）。
type Engine struct {
	bus          *eventbus.Bus
	registry     *provider.Registry
	convRepo     *storage.ConversationRepo
	msgRepo      *storage.MessageRepo
	toolReg      *tools.Registry
	approval     *tools.ApprovalManager
	hooks        *hooks.Engine
	skills       *skills.Registry
	plugins      *plugin.Registry
	memory       *memory.Manager
	workspace    string
	presets      map[string]*Preset
	settings     *storage.SettingsRepo // M6：故障转移链 / 上下文压缩等运行期配置
	modelFactory func(providerID, modelID string) (model.ToolCallingChatModel, error)
	flushPeriod  time.Duration
	flushBytes   int

	mu     sync.Mutex
	active map[string]string // conversationID → runID（同会话同时只允许一个活跃 Run）

	cancels sync.Map // runID → context.CancelFunc
	done    sync.Map // runID → chan RunResult（Run 完成通道）
}

// EngineDeps 引擎依赖。
type EngineDeps struct {
	Bus        *eventbus.Bus
	Registry   *provider.Registry
	ConvRepo   *storage.ConversationRepo
	MsgRepo    *storage.MessageRepo
	ToolReg    *tools.Registry
	Approval   *tools.ApprovalManager
	Hooks      *hooks.Engine
	Skills     *skills.Registry
	Plugins    *plugin.Registry
	PresetRepo *storage.PresetRepo
	Memory     *memory.Manager
	Workspace  string
	// Settings 运行期配置（M6：failover.* 故障转移链、context.* 上下文压缩）。
	Settings *storage.SettingsRepo
	// ModelFactory 测试注入点：非空时替代 Registry 创建模型。
	ModelFactory func(providerID, modelID string) (model.ToolCallingChatModel, error)
}

// NewEngine 创建执行引擎。
func NewEngine(d EngineDeps) *Engine {
	presets := make(map[string]*Preset)
	for i := range BuiltinPresets() {
		p := BuiltinPresets()[i]
		presets[p.ID] = &p
	}
	// 数据库预设覆盖内置（T9 落库）
	if d.PresetRepo != nil {
		stored, err := d.PresetRepo.List(context.Background())
		if err == nil {
			for i := range stored {
				presets[stored[i].ID] = presetFromStorage(&stored[i])
			}
		}
	}
	hooksEngine := d.Hooks
	if hooksEngine == nil {
		hooksEngine = hooks.Empty()
	}
	return &Engine{
		bus:          d.Bus,
		registry:     d.Registry,
		convRepo:     d.ConvRepo,
		msgRepo:      d.MsgRepo,
		toolReg:      d.ToolReg,
		approval:     d.Approval,
		hooks:        hooksEngine,
		plugins:      d.Plugins,
		skills:       d.Skills,
		memory:       d.Memory,
		workspace:    d.Workspace,
		presets:      presets,
		settings:     d.Settings,
		modelFactory: d.ModelFactory,
		flushPeriod:  500 * time.Millisecond,
		flushBytes:   2048,
		active:       make(map[string]string),
	}
}

// Preset 返回指定预设（不存在时返回标准预设）。
func (e *Engine) Preset(id string) *Preset {
	if id != "" {
		if p, ok := e.presets[id]; ok {
			return p
		}
	}
	return DefaultPreset()
}

// presetFromStorage 转换存储形态为引擎形态。
// presetFromStorage 把存储形态预设转换为引擎形态。
func presetFromStorage(sp *storage.Preset) *Preset {
	return &Preset{
		ID:             sp.ID,
		Name:           sp.Name,
		SystemPrompt:   sp.SystemPrompt,
		Tools:          storage.UnmarshalTools(sp.ToolsJSON),
		PermissionMode: tools.PermissionMode(sp.PermissionMode),
		MaxIterations:  sp.MaxIterations,
		Builtin:        sp.Builtin,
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
	Err          error
}

// RunOptions 是单次发送的运行期覆盖项；空值使用模型或会话默认值。
type RunOptions struct {
	ReasoningEffort string
}

// Run 执行一轮对话：发送用户消息，ADK 驱动 ReAct 循环。
// 同步返回创建的消息 ID 与完成通道；流式过程通过 chat:event 推送。
// 前台运行：同一会话同时只允许一个活跃 Run。
func (e *Engine) Run(ctx context.Context, conversationID, content, modelRef, presetID string) (*storage.Message, *storage.Message, <-chan RunResult, error) {
	return e.RunWithOptions(ctx, conversationID, content, modelRef, presetID, RunOptions{})
}

// RunWithOptions 执行一轮对话，并应用本次发送的运行期覆盖项。
func (e *Engine) RunWithOptions(ctx context.Context, conversationID, content, modelRef, presetID string, options RunOptions) (*storage.Message, *storage.Message, <-chan RunResult, error) {
	e.mu.Lock()
	if _, busy := e.active[conversationID]; busy {
		e.mu.Unlock()
		return nil, nil, nil, fmt.Errorf("conversation %s is already generating", conversationID)
	}
	e.mu.Unlock()

	reasoningEffort := strings.TrimSpace(options.ReasoningEffort)
	if e.registry != nil {
		providerID, modelID, err := ParseModelRef(modelRef)
		if err != nil {
			return nil, nil, nil, err
		}
		reasoningEffort, err = e.registry.ResolveReasoningEffort(providerID, modelID, reasoningEffort)
		if err != nil {
			return nil, nil, nil, err
		}
	}
	return e.run(ctx, conversationID, content, modelRef, presetID, reasoningEffort, nil)
}

// RunBackground 后台运行：不占用会话互斥位，可与前台 Run 并发。
// 供后台任务、定时任务、Goal 迭代使用。
func (e *Engine) RunBackground(ctx context.Context, conversationID, content, modelRef, presetID string) (*storage.Message, *storage.Message, <-chan RunResult, error) {
	return e.run(ctx, conversationID, content, modelRef, presetID, "", nil)
}

// RunWithPreset 同 Run，但直接指定预设（子智能体用：剔除 task 防递归）。
func (e *Engine) RunWithPreset(ctx context.Context, conversationID, content, modelRef string, preset *Preset) (*storage.Message, *storage.Message, <-chan RunResult, error) {
	e.mu.Lock()
	if _, busy := e.active[conversationID]; busy {
		e.mu.Unlock()
		return nil, nil, nil, fmt.Errorf("conversation %s is already generating", conversationID)
	}
	e.mu.Unlock()
	return e.run(ctx, conversationID, content, modelRef, "", "", preset)
}

// run 是各 Run 变体的共同实现；preset 非空时优先使用。
func (e *Engine) run(ctx context.Context, conversationID, content, modelRef, presetID, reasoningEffort string, preset *Preset) (*storage.Message, *storage.Message, <-chan RunResult, error) {
	providerID, modelID, err := ParseModelRef(modelRef)
	if err != nil {
		return nil, nil, nil, err
	}

	conv, err := e.convRepo.Get(ctx, conversationID)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("conversation not found: %w", err)
	}

	userMsg := &storage.Message{ConversationID: conversationID, Role: storage.RoleUser, Status: storage.StatusDone}
	if err := e.msgRepo.Create(ctx, userMsg); err != nil {
		return nil, nil, nil, err
	}
	if err := e.msgRepo.AppendPart(ctx, &storage.MessagePart{MessageID: userMsg.ID, Type: storage.PartText, Content: content}); err != nil {
		return nil, nil, nil, err
	}

	runID := newRunID()
	assistantMsg := &storage.Message{ConversationID: conversationID, Role: storage.RoleAssistant, Status: storage.StatusStreaming, RunID: runID}
	if err := e.msgRepo.Create(ctx, assistantMsg); err != nil {
		return nil, nil, nil, err
	}

	done := make(chan RunResult, 1)
	e.done.Store(runID, done)

	e.mu.Lock()
	e.active[conversationID] = runID
	e.mu.Unlock()

	runCtx, cancel := context.WithCancel(context.Background())
	e.cancels.Store(runID, cancel)

	go func() {
		defer func() {
			e.mu.Lock()
			delete(e.active, conversationID)
			e.mu.Unlock()
			e.cancels.Delete(runID)
			// sessionAllow 不在此清理："本会话总是允许"跨 Run 生效，
			// 仅在会话删除时清理（ChatService.DeleteConversation）。
		}()
		// 预设优先级：显式 preset > presetID 参数 > 会话绑定 > 标准
		effectivePreset := preset
		if effectivePreset == nil {
			id := presetID
			if id == "" {
				id = conv.PresetID
			}
			effectivePreset = e.Preset(id)
		}
		result := e.runADK(runCtx, runID, conv, assistantMsg, providerID, modelID, effectivePreset, reasoningEffort)
		done <- result
		close(done)
		e.done.Delete(runID)
	}()
	return userMsg, assistantMsg, done, nil
}

// buildInstruction 组装系统提示：预设提示词 + AGENTS.md + 记忆索引 + 技能索引。
func (e *Engine) buildInstruction(preset *Preset) string {
	sb := preset.SystemPrompt

	// AGENTS.md 项目记忆（工作区根目录）
	if e.workspace != "" {
		if data, err := os.ReadFile(filepath.Join(e.workspace, "AGENTS.md")); err == nil {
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
	runID string,
	conv *storage.Conversation,
	assistantMsg *storage.Message,
	providerID, modelID string,
	preset *Preset,
	reasoningEffort string,
) RunResult {
	seq := &seqCounter{}
	bgCtx := context.Background()
	var usage events.UsagePayload // 累计最后一次 usage（Goal 预算与结果回传）

	emit := func(t events.EventType, payload any) {
		e.bus.Publish("chat:event", events.StreamEvent{
			ConversationID: conv.ID,
			MessageID:      assistantMsg.ID,
			RunID:          runID,
			Type:           t,
			Seq:            seq.Next(),
			Payload:        payload,
			Timestamp:      time.Now().UnixMilli(),
		})
	}
	finish := func(status string) {
		e.msgRepo.UpdateStatus(bgCtx, assistantMsg.ID, status)
		e.convRepo.Touch(bgCtx, conv.ID)
	}

	// 1. 历史 + 系统提示（M6 T8：超窗时中间历史经小模型摘要压缩）
	msgs, err := e.buildMessages(bgCtx, conv, assistantMsg.ID, providerID, modelID)
	if err != nil {
		emit(events.EventError, events.ErrorPayload{Code: "history_error", Message: err.Error()})
		finish(storage.StatusError)
		return RunResult{Status: storage.StatusError, Err: err}
	}

	// 2. ChatModel
	cm, err := e.chatModelWithEffort(ctx, providerID, modelID, reasoningEffort)
	if err != nil {
		emit(events.EventError, events.ErrorPayload{Code: "provider_error", Message: err.Error()})
		finish(storage.StatusError)
		return RunResult{Status: storage.StatusError, Err: err}
	}

	// 3. 工具集（守卫包装 + 白名单过滤 + Hooks 链）
	preHook := func(ctx context.Context, name string, input json.RawMessage) error {
		return e.hooks.RunPre(ctx, hooks.HookContext{
			Event: hooks.EventPreToolUse, Tool: name, Input: input,
			Workspace: e.workspace, ConversationID: conv.ID, RunID: runID,
		})
	}
	postHook := func(ctx context.Context, name string, input json.RawMessage, output string, execErr error) {
		e.hooks.RunPost(ctx, hooks.HookContext{
			Event: hooks.EventPostToolUse, Tool: name, Input: input, Output: output,
			Workspace: e.workspace, ConversationID: conv.ID, RunID: runID,
		})
	}
	guarded, err := e.toolReg.WrapWhitelist(preset.Tools, preHook, postHook)
	if err != nil {
		emit(events.EventError, events.ErrorPayload{Code: "tools_error", Message: err.Error()})
		finish(storage.StatusError)
		return RunResult{Status: storage.StatusError, Err: err}
	}

	// 4. 多模型故障转移（M6 T6/D4）：settings failover.chain 配置化转移链，
	// 经 ADK 原生 ModelFailoverConfig 装配；未配置时返回 nil，行为与现状一致。
	curProviderID, curModelID := providerID, modelID
	failoverCfg := e.buildFailoverConfig(e.loadFailoverSettings(bgCtx), MakeModelRef(providerID, modelID),
		func(fromRef, toRef string, attempt uint, reason string) {
			if p, m, perr := ParseModelRef(toRef); perr == nil {
				// 用量归属随实际模型切换（usage 事件带 providerId/model，落库不变）
				curProviderID, curModelID = p, m
			}
			emit(events.EventModelFailover, modelFailoverPayload{FromModel: fromRef, ToModel: toRef, Reason: reason, Attempt: attempt})
		})

	// 5. 创建 ADK Agent + Runner
	agent, err := adk.NewChatModelAgent(bgCtx, &adk.ChatModelAgentConfig{
		Name:        "walle",
		Description: "walle 个人智能体",
		Instruction: e.buildInstruction(preset),
		Model:       cm,
		ToolsConfig: adk.ToolsConfig{
			ToolsNodeConfig: compose.ToolsNodeConfig{
				Tools:               guarded,
				ExecuteSequentially: true, // 审批场景下串行更可控
			},
		},
		MaxIterations:       preset.MaxIterations,
		ModelFailoverConfig: failoverCfg,
	})
	if err != nil {
		emit(events.EventError, events.ErrorPayload{Code: "agent_error", Message: err.Error()})
		finish(storage.StatusError)
		return RunResult{Status: storage.StatusError, Err: err}
	}
	runner := adk.NewRunner(bgCtx, adk.RunnerConfig{Agent: agent, EnableStreaming: true})

	// RunContext 注入：守卫工具据此审批
	runCtx := tools.WithRunContext(ctx, &tools.RunContext{
		ConversationID: conv.ID,
		RunID:          runID,
		MessageID:      assistantMsg.ID,
		PermissionMode: preset.PermissionMode,
		Approval:       e.approval,
	})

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

	ticker := time.NewTicker(e.flushPeriod)
	defer ticker.Stop()
	flush := func() {
		if buf.Len() > 0 {
			content := buf.String()
			buf.Reset()
			e.msgRepo.AppendPart(bgCtx, &storage.MessagePart{MessageID: assistantMsg.ID, Type: storage.PartText, Content: content})
		}
		if thinkBuf.Len() > 0 {
			content := thinkBuf.String()
			thinkBuf.Reset()
			e.msgRepo.AppendPart(bgCtx, &storage.MessagePart{MessageID: assistantMsg.ID, Type: storage.PartThinking, Content: content})
		}
	}

	iter := runner.Run(runCtx, msgs)
	for {
		ev, ok := iter.Next()
		if !ok {
			break
		}

		if ev.Err != nil {
			flush()
			if errors.Is(ev.Err, context.Canceled) {
				cancelled = true
				break
			}
			e.msgRepo.AppendPart(bgCtx, &storage.MessagePart{MessageID: assistantMsg.ID, Type: storage.PartError, Content: ev.Err.Error()})
			flushUnfinishedTools()
			emit(events.EventError, events.ErrorPayload{Code: "run_error", Message: ev.Err.Error(), Retryable: true})
			finish(storage.StatusError)
			return RunResult{Status: storage.StatusError, Err: ev.Err}
		}

		if ev.Output == nil || ev.Output.MessageOutput == nil {
			continue
		}
		mo := ev.Output.MessageOutput

		if mo.IsStreaming {
			// 流式：逐 chunk 消费
			if mo.MessageStream != nil {
				for {
					chunk, recvErr := mo.MessageStream.Recv()
					if recvErr != nil {
						break
					}
					if chunk.ReasoningContent != "" {
						thinkBuf.WriteString(chunk.ReasoningContent)
						emit(events.EventThinking, map[string]any{"text": chunk.ReasoningContent})
					}
					if chunk.Content != "" {
						buf.WriteString(chunk.Content)
						emit(events.EventDelta, events.DeltaPayload{Text: chunk.Content})
						if buf.Len() >= e.flushBytes {
							flush()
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
						usage = events.UsagePayload{InputTokens: rm.Usage.PromptTokens, OutputTokens: rm.Usage.CompletionTokens, ProviderID: curProviderID, Model: curModelID}
						emit(events.EventUsage, usage)
					}
				}
				// 模型流结束：补发累积完整的工具调用（此时参数才是合法 JSON）
				flushToolFrags()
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
				emit(events.EventDelta, events.DeltaPayload{Text: msg.Content})
			}
			if rm := msg.ResponseMeta; rm != nil && rm.Usage != nil {
				usage = events.UsagePayload{InputTokens: rm.Usage.PromptTokens, OutputTokens: rm.Usage.CompletionTokens, ProviderID: curProviderID, Model: curModelID}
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

	flush()
	if cancelled || ctx.Err() != nil {
		flushUnfinishedTools()
		finish(storage.StatusCancelled)
		emit(events.EventDone, events.DonePayload{Status: "cancelled"})
		return RunResult{Status: storage.StatusCancelled, InputTokens: usage.InputTokens, OutputTokens: usage.OutputTokens}
	}
	flushUnfinishedTools()
	finish(storage.StatusDone)
	emit(events.EventDone, events.DonePayload{Status: "done"})
	return RunResult{Status: storage.StatusDone, InputTokens: usage.InputTokens, OutputTokens: usage.OutputTokens}
}

// buildMessages 组装模型输入：system + 历史（排除本次 assistant 占位与 error 消息）。
// M6 T8/D8：估算超窗时中间历史经小模型摘要压缩，保留 system + 最近 N 轮。
func (e *Engine) buildMessages(ctx context.Context, conv *storage.Conversation, excludeMessageID, providerID, modelID string) ([]*schema.Message, error) {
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

	cfg := e.loadCompressSettings(ctx)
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
	return fmt.Sprintf("run-%d", time.Now().UnixNano())
}

// 确保 model 包被引用（ChatModel 返回类型）
var _ model.ToolCallingChatModel
