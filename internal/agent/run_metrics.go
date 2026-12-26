package agent

import (
	"strings"
	"time"

	"walle-agent/internal/events"
	"walle-agent/internal/provider"

	"github.com/cloudwego/eino/schema"
)

type runMetrics struct {
	started        time.Time
	payload        events.RunMetricsPayload
	projectContext projectContextRunMetrics
}

type projectContextRunMetrics struct {
	Variant         string
	WorkspaceKey    string
	MapCalls        int
	MapCacheHits    int
	MapOutputTokens int
	DirListCalls    int
	GrepCalls       int
	FileReadCalls   int
	ToolCalls       int
	ModelRounds     int
}

func (m *runMetrics) snapshot(now time.Time, running bool) events.RunMetricsPayload {
	payload := m.payload
	payload.StartedAtMs = m.started.UnixMilli()
	payload.ElapsedMs = now.Sub(m.started).Milliseconds()
	payload.Running = running
	return payload
}

func (m *runMetrics) observeReply(now time.Time, text string) bool {
	if m.payload.FirstReplyMs != nil || strings.TrimSpace(text) == "" {
		return false
	}
	firstReply := now.Sub(m.started).Milliseconds()
	m.payload.FirstReplyMs = &firstReply
	return true
}

func (m *runMetrics) recordUsage(usage *schema.TokenUsage) {
	input := max(0, usage.PromptTokens)
	output := max(0, usage.CompletionTokens)
	total := usage.TotalTokens
	if total <= 0 {
		total = input + output
	}
	m.payload.TotalTokens += total
	m.payload.InputTokens += input
	m.payload.OutputTokens += output
	m.payload.CacheHitTokens += max(0, usage.PromptTokenDetails.CachedTokens)
}

func (m *runMetrics) observeModelRound() {
	m.projectContext.ModelRounds++
}

func (m *runMetrics) observeToolCall(name, output string, err error) {
	m.projectContext.ToolCalls++
	switch name {
	case "dir_list":
		m.projectContext.DirListCalls++
	case "grep":
		m.projectContext.GrepCalls++
	case "file_read":
		m.projectContext.FileReadCalls++
	case "project_map":
		m.projectContext.MapCalls++
		if strings.Contains(output, "cache: hit") {
			m.projectContext.MapCacheHits++
		}
		if err == nil {
			m.projectContext.MapOutputTokens += provider.EstimateTextTokens(output)
		}
	}
}

// textStreamTiming 记录单次文本流实际到达引擎的正文窗口，排除工具与推理。
type textStreamTiming struct {
	first, last time.Time
	textChunks  int
	nonText     bool
}

func (s *textStreamTiming) observe(chunk *schema.Message, now time.Time) {
	if chunk.ReasoningContent != "" || len(chunk.ToolCalls) != 0 {
		s.nonText = true
	}
	if strings.TrimSpace(chunk.Content) == "" {
		return
	}
	if s.textChunks == 0 {
		s.first = now
	}
	s.last = now
	s.textChunks++
}

func (s *textStreamTiming) tokensPerSecond(usage *schema.TokenUsage) float64 {
	// 过短的间隔主要反映 SDK 交付缓冲分片的速度。
	const minObservedInterval = 100 * time.Millisecond
	interval := s.last.Sub(s.first)
	if s.nonText || s.textChunks < 2 || interval < minObservedInterval || usage.CompletionTokens <= 0 || usage.CompletionTokensDetails.ReasoningTokens > 0 {
		return 0
	}
	return float64(usage.CompletionTokens) / interval.Seconds()
}
