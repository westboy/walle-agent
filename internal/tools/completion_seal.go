package tools

import (
	"errors"
	"sync"
)

var (
	// ErrTaskCompletionInFlight 表示完成候选不能在副作用仍在执行时提交。
	ErrTaskCompletionInFlight = errors.New("仍有工具正在执行，请等待结果收尾后再提交完成")
	// ErrTaskCompletionPending 表示另一个完成候选正在提交。
	ErrTaskCompletionPending = errors.New("另一个完成请求正在提交，请等待结果后重试")
	// ErrTaskCompletionSealed 表示当前 Run 已进入完成候选提交或已封口。
	ErrTaskCompletionSealed = errors.New("当前 Run 正在提交或已提交完成候选，不能再执行新的副作用工具；请先完成清理与验证再提交候选，或显式开启新 Run")
)

// completionGate 是单个 Run 内唯一的完成封口状态。它只存在于内存，不新增持久状态。
type completionGate struct {
	mu                sync.Mutex
	sealed            bool
	completionPending bool
	effectfulInFlight int
}

// ReserveTaskCompletion 在候选写入前预约完成封口，并阻止新副作用进入。
// 返回的 finish 必须调用一次：committed=true 时永久封口，false 时仅解除预约。
func (rc *RunContext) ReserveTaskCompletion() (finish func(bool), err error) {
	if rc == nil || rc.completion == nil {
		return nil, errors.New("缺少 Run 上下文")
	}
	gate := rc.completion
	gate.mu.Lock()
	if gate.sealed {
		gate.mu.Unlock()
		// 已封口后仍允许 TaskComplete 进入存储层做同一 RequestID 的幂等处理；
		// 不同 RequestID 会由 RecordCompletion 的现有唯一候选规则拒绝。
		return func(bool) {}, nil
	}
	if gate.effectfulInFlight != 0 {
		gate.mu.Unlock()
		return nil, ErrTaskCompletionInFlight
	}
	if gate.completionPending {
		gate.mu.Unlock()
		return nil, ErrTaskCompletionPending
	}
	gate.completionPending = true
	gate.mu.Unlock()
	var once sync.Once
	return func(committed bool) {
		once.Do(func() {
			gate.mu.Lock()
			gate.completionPending = false
			if committed {
				gate.sealed = true
			}
			gate.mu.Unlock()
		})
	}, nil
}

// admitEffect 在副作用实际发生前增加在途计数；封口或完成候选提交期间拒绝新副作用。
func (rc *RunContext) admitEffect() (release func(), err error) {
	if rc == nil || rc.completion == nil {
		return nil, errors.New("缺少 Run 上下文")
	}
	gate := rc.completion
	gate.mu.Lock()
	if gate.sealed || gate.completionPending {
		gate.mu.Unlock()
		return nil, ErrTaskCompletionSealed
	}
	gate.effectfulInFlight++
	gate.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			gate.mu.Lock()
			gate.effectfulInFlight--
			gate.mu.Unlock()
		})
	}, nil
}

// completionReadOnlyTool 是封口后仍可执行的只读工具白名单。
// EffectNone 还包含任务域写入和记忆/产物写入，因此不能仅按 EffectNone 放行；未知工具默认按副作用处理。
func completionReadOnlyTool(entry Entry) bool {
	if entry.Effect != EffectNone {
		return false
	}
	switch entry.Name {
	case "file_read", "dir_list", "grep", "web_fetch", "load_skill", "knowledge_search", "recall_memory", "project_map",
		"TaskList", "TaskGet", "TaskComplete", "run_program", "worktree_review":
		return true
	default:
		return false
	}
}

// completionBlocksEffects 表示当前 Run 已进入完成候选提交或已封口。
// 只读工具此时可以继续，但不得再运行可能改变外部状态的 Hook。
func (rc *RunContext) completionBlocksEffects() bool {
	if rc == nil || rc.completion == nil {
		return false
	}
	rc.completion.mu.Lock()
	defer rc.completion.mu.Unlock()
	return rc.completion.sealed || rc.completion.completionPending
}
