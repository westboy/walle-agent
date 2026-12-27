package agent

import "time"

// unfinishedToolCall 描述运行结束时仍未收到结果的工具调用。
type unfinishedToolCall struct {
	ID         string
	UpstreamID string
	Name       string
	DurationMs int64
}

// toolCallTracker 记录工具调用起点与终态，用于为漏收的调用补发 error 结果。
type toolCallTracker struct {
	start      map[string]time.Time
	names      map[string]string
	upstream   map[string]string
	finished   map[string]bool
	byUpstream map[string][]string
}

func newToolCallTracker() *toolCallTracker {
	return &toolCallTracker{
		start:      make(map[string]time.Time),
		names:      make(map[string]string),
		upstream:   make(map[string]string),
		finished:   make(map[string]bool),
		byUpstream: make(map[string][]string),
	}
}

func (t *toolCallTracker) started(id, name string, at time.Time) {
	t.startedCall(id, id, name, at)
}

func (t *toolCallTracker) startedCall(id, upstreamID, name string, at time.Time) {
	t.start[id] = at
	t.names[id] = name
	t.upstream[id] = upstreamID
	t.byUpstream[upstreamID] = append(t.byUpstream[upstreamID], id)
}

func (t *toolCallTracker) finishedCall(id string) {
	t.finished[id] = true
}

// resolveUpstream 在当前模型输出身份漂移时仍能找到已宣布的调用，避免把真实工具结果误报为“未返回”。
func (t *toolCallTracker) resolveUpstream(upstreamID string) (string, bool) {
	ids := t.byUpstream[upstreamID]
	for index := len(ids) - 1; index >= 0; index-- {
		if !t.finished[ids[index]] {
			return ids[index], true
		}
	}
	return "", false
}

func (t *toolCallTracker) unfinished(now time.Time) []unfinishedToolCall {
	out := make([]unfinishedToolCall, 0, len(t.start))
	for id, start := range t.start {
		if t.finished[id] {
			continue
		}
		out = append(out, unfinishedToolCall{ID: id, UpstreamID: t.upstream[id], Name: t.names[id], DurationMs: now.Sub(start).Milliseconds()})
	}
	return out
}
