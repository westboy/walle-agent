package agent

import (
	"sync"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

// toolAvailability 只保存安全的工具能力分类，不记录模型提供的名称、参数或输出。
// 已注册但被本轮配置过滤的工具属于可恢复的阻塞，不应通过自动续作重复尝试。
type toolAvailability struct {
	mu             sync.Mutex
	registry       *tools.Registry
	workspaceBound bool
	stop           storage.RunStopReason
}

func newToolAvailability(registry *tools.Registry, workspaceBound bool) *toolAvailability {
	return &toolAvailability{registry: registry, workspaceBound: workspaceBound}
}

func (a *toolAvailability) classify(name string) storage.RunStopReason {
	if a == nil || a.registry == nil {
		return ""
	}
	entry, ok := a.registry.Get(name)
	if !ok {
		return ""
	}
	if entry.Disabled {
		return storage.RunStopCapabilityUnavailable
	}
	if !a.workspaceBound && len(tools.WhitelistForWorkspace([]string{name}, false)) == 0 {
		return storage.RunStopWorkspaceUnbound
	}
	return storage.RunStopCapabilityUnavailable
}

func (a *toolAvailability) record(name string) storage.RunStopReason {
	reason := a.classify(name)
	if reason == "" {
		return ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stop == "" || reason == storage.RunStopWorkspaceUnbound {
		a.stop = reason
	}
	return reason
}

func (a *toolAvailability) stopReason() storage.RunStopReason {
	if a == nil {
		return ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stop
}
