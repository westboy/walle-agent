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
	start    map[string]time.Time
	names    map[string]string
	upstream map[string]string
	finished map[string]bool
}

func newToolCallTracker() *toolCallTracker {
	return &toolCallTracker{
		start:    make(map[string]time.Time),
		names:    make(map[string]string),
		upstream: make(map[string]string),
		finished: make(map[string]bool),
	}
}

func (t *toolCallTracker) started(id, name string, at time.Time) {
	t.startedCall(id, id, name, at)
}

func (t *toolCallTracker) startedCall(id, upstreamID, name string, at time.Time) {
	t.start[id] = at
	t.names[id] = name
	t.upstream[id] = upstreamID
}

func (t *toolCallTracker) finishedCall(id string) {
	t.finished[id] = true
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
