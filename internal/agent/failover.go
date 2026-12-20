package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"walle-agent/internal/provider"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"
)

// M6 T6/D4：多模型故障转移。转移链配置存 settings（failover.chain：JSON 数组，主模型在前），
// 经 Eino ADK 原生 adk.ModelFailoverConfig 装配在 runADK 的 NewChatModelAgent 处。
// settings key 命名空间 failover.*（M6 设计文档 §4.2 规则 7，防多代理覆盖）。
const (
	settingFailoverEnabled    = "failover.enabled"    // 总开关，"0" 关闭，缺省开
	settingFailoverChain      = "failover.chain"      // JSON 数组：["providerID::modelID", ...]
	settingFailoverMaxRetries = "failover.maxRetries" // 转移次数上限；缺省链长-1
)

// modelFailoverPayload 故障转移事件负载：{fromModel, toModel, reason, attempt}（D10）。
type modelFailoverPayload struct {
	FromModel string `json:"fromModel"`
	ToModel   string `json:"toModel"`
	Reason    string `json:"reason"`
	Attempt   uint   `json:"attempt"`
}

// FailoverSettings 故障转移配置（settings failover.* 的解析形态，M6 T6）。
type FailoverSettings struct {
	Enabled    bool     // 总开关（缺省开）
	Chain      []string // 转移链（模型引用，主模型在前）；空 = 不启用故障转移
	MaxRetries uint     // 转移次数上限
}

// parseFailoverChain 解析 failover.chain 原始值：JSON 数组 → 合法模型引用列表。
// 空值返回空链；非法项跳过（配置容忍单点笔误，不阻断其余转移目标）。
func parseFailoverChain(raw string) ([]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var refs []string
	if err := json.Unmarshal([]byte(raw), &refs); err != nil {
		return nil, fmt.Errorf("failover.chain 应为 JSON 数组: %w", err)
	}
	out := make([]string, 0, len(refs))
	for _, ref := range refs {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			continue
		}
		if _, _, err := ParseModelRef(ref); err != nil {
			continue
		}
		out = append(out, ref)
	}
	return out, nil
}

// loadFailoverSettings 从 settings 读取故障转移配置（缺省：开、无链）。
func (e *Engine) loadFailoverSettings(ctx context.Context) FailoverSettings {
	fs := FailoverSettings{Enabled: true}
	if e.settings == nil {
		return fs
	}
	if v, err := e.settings.Get(ctx, settingFailoverEnabled); err == nil && v == "0" {
		fs.Enabled = false
	}
	if raw, err := e.settings.Get(ctx, settingFailoverChain); err == nil {
		if chain, perr := parseFailoverChain(raw); perr == nil {
			fs.Chain = chain
		}
	}
	if v, err := e.settings.Get(ctx, settingFailoverMaxRetries); err == nil {
		if n, perr := strconv.ParseUint(strings.TrimSpace(v), 10, 32); perr == nil {
			fs.MaxRetries = uint(n)
		}
	}
	if fs.MaxRetries == 0 && len(fs.Chain) > 1 {
		fs.MaxRetries = uint(len(fs.Chain) - 1)
	}
	return fs
}

// buildFailoverConfig 装配 ADK 故障转移配置（M6 T6/D4）。
// 未启用、链为空或链上无转移目标时返回 nil（行为与现状一致）。
// onFailover 在每次成功选定备用模型时回调（runADK 据此切换用量归属并发 model_failover 事件）。
func (e *Engine) buildFailoverConfig(fs FailoverSettings, currentRef string, onFailover func(fromRef, toRef string, attempt uint, reason string)) *adk.ModelFailoverConfig[*schema.Message] {
	config, _ := e.buildFailoverConfigWithReset(fs, currentRef, onFailover)
	return config
}

// buildFailoverConfigWithReset 返回段级游标重置能力。同一 Run 的新段从主模型重新开始，
// 但不会通过重置游标获得新的故障重入次数。
func (e *Engine) buildFailoverConfigWithReset(fs FailoverSettings, currentRef string, onFailover func(fromRef, toRef string, attempt uint, reason string)) (*adk.ModelFailoverConfig[*schema.Message], func()) {
	return e.buildFailoverConfigWithPolicy(fs, currentRef, onFailover, false)
}

// buildFailoverConfigWithPolicy 允许桌面普通入口收紧 401、402、429 的端点转移。
func (e *Engine) buildFailoverConfigWithPolicy(fs FailoverSettings, currentRef string, onFailover func(fromRef, toRef string, attempt uint, reason string), desktop bool) (*adk.ModelFailoverConfig[*schema.Message], func()) {
	if !fs.Enabled || len(fs.Chain) == 0 {
		return nil, func() {}
	}
	maxRetries := fs.MaxRetries
	if maxRetries == 0 {
		maxRetries = uint(len(fs.Chain) - 1)
	}
	if maxRetries == 0 {
		// 链上只有当前模型，没有转移目标
		return nil, func() {}
	}
	chain := fs.Chain
	cursor := 0 // 链上推进位置（同一段内跨 attempt 保持，避免重复选中同一模型）
	reset := func() { cursor = 0 }
	return &adk.ModelFailoverConfig[*schema.Message]{
		MaxRetries: maxRetries,
		ShouldFailover: func(ctx context.Context, outputMessage *schema.Message, outputErr error) bool {
			if desktop {
				return shouldDesktopFailover(ctx, outputMessage, outputErr)
			}
			return shouldFailover(ctx, outputMessage, outputErr)
		},
		GetFailoverModel: func(ctx context.Context, fctx *adk.FailoverContext[*schema.Message]) (model.BaseModel[*schema.Message], []*schema.Message, error) {
			for cursor < len(chain) {
				ref := chain[cursor]
				cursor++
				if ref == currentRef {
					continue // 跳过当前（刚失败的）模型
				}
				providerID, modelID, err := ParseModelRef(ref)
				if err != nil {
					continue
				}
				cm, err := e.chatModel(ctx, providerID, modelID)
				if err != nil {
					return nil, nil, fmt.Errorf("创建备用模型 %s 失败: %w", ref, err)
				}
				if onFailover != nil {
					onFailover(currentRef, ref, fctx.FailoverAttempt, failoverReason(fctx.LastErr))
				}
				prepared := e.prepareFailoverHistory(ctx, providerID, modelID, fctx.InputMessages)
				return cm, prepared, nil
			}
			return nil, nil, fmt.Errorf("故障转移链已耗尽: %w", fctx.LastErr)
		},
	}, reset
}

// shouldFailover 判定错误是否值得切换到备用模型（M6 T6/D4 触发策略）：
// 用户取消、Hook/审批中断、已产出部分输出的流错误 → 不切换（避免前端已渲染 delta 被重头生成）；
// 网络错误与 401/402/429/5xx → 切换。
func shouldFailover(ctx context.Context, lastOutput *schema.Message, err error) bool {
	if err == nil {
		return false
	}
	if ctx != nil && ctx.Err() != nil {
		return false
	}
	if _, ok := compose.ExtractInterruptInfo(err); ok {
		return false
	}
	if hasPartialOutput(lastOutput) {
		return false
	}
	return isTransientModelError(err)
}

func shouldDesktopFailover(ctx context.Context, lastOutput *schema.Message, err error) bool {
	if !shouldFailover(ctx, lastOutput, err) {
		return false
	}
	classified := provider.ClassifyError(err)
	var typed *provider.ClassifiedError
	if !errors.As(classified, &typed) {
		return false
	}
	switch typed.Code {
	case provider.ErrorTimeout, provider.ErrorNetwork, provider.ErrorServer:
		return true
	default:
		return false
	}
}

// hasPartialOutput 判断失败 attempt 是否已产出内容（流式场景的 LastOutputMessage）。
func hasPartialOutput(m *schema.Message) bool {
	if m == nil {
		return false
	}
	return m.Content != "" || m.ReasoningContent != "" || len(m.ToolCalls) > 0
}

// isTransientModelError 分类：网络类与 401/402/429/5xx 可转移；400/404 等确定性错误不转移。
// 说明：用户取消由 ctx.Err() 前置拦截（ADK 亦如此）；模型自身超时（含其返回的
// context.DeadlineExceeded）属瞬时故障，应转移。
func isTransientModelError(err error) bool {
	msg := strings.ToLower(err.Error())
	for _, marker := range []string{
		"429", "500", "502", "503", "504", "401", "402",
		"timeout", "timed out", "deadline exceeded", "connection", "network", "dial",
		"eof", "reset by peer", "too many requests", "rate limit",
		"unavailable", "bad gateway", "tls", "ssl",
	} {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}

// failoverReason 把错误归类为简短原因码（事件负载与用户提示用）。
func failoverReason(err error) string {
	if err == nil {
		return ""
	}
	m := strings.ToLower(err.Error())
	switch {
	case strings.Contains(m, "429") || strings.Contains(m, "too many requests") || strings.Contains(m, "rate limit"):
		return "rate_limited"
	case strings.Contains(m, "401"):
		return "unauthorized"
	case strings.Contains(m, "402"):
		return "insufficient_balance"
	case strings.Contains(m, "timeout") || strings.Contains(m, "timed out"):
		return "timeout"
	case strings.Contains(m, "connection") || strings.Contains(m, "network") || strings.Contains(m, "dial") || strings.Contains(m, "eof"):
		return "network"
	case strings.Contains(m, "500") || strings.Contains(m, "502") || strings.Contains(m, "503") || strings.Contains(m, "504") || strings.Contains(m, "unavailable") || strings.Contains(m, "bad gateway"):
		return "server_error"
	default:
		return "unknown"
	}
}
