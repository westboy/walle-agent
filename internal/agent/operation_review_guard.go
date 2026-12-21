package agent

import (
	"context"
	"fmt"
	"strings"

	"walle-agent/internal/storage"
	"walle-agent/internal/workitem"
)

// checkOperationCircuit 在具体工具调用前核验同键失败历史。熔断只阻止该操作的原样
// 重试，纠正提示作为工具结果返回模型；不得因此终止整个 Run。
func (e *Engine) checkOperationCircuit(ctx context.Context, conversationID, runID, operationKey string) (string, bool) {
	if e.workTasks == nil {
		return "", false
	}
	decision, err := e.workTasks.ReviewOperationsForRun(ctx, conversationID, runID)
	if err != nil {
		return "无法核验操作历史，本次工具调用未执行。请停止原样重试并向用户报告系统错误。", true
	}
	if decision.Facts == nil {
		return "", false
	}
	reviewFacts := storage.TaskOperationReviewFacts{
		Operations:  decision.Facts.Operations,
		Attempts:    decision.Facts.Attempts,
		Resolutions: decision.Facts.Resolutions,
	}
	code, operationIDs := workitem.CheckTaskOperationCircuit(reviewFacts, operationKey)
	if code == storage.RunFailureNone {
		return "", false
	}
	ids := strings.Join(operationIDs, ", ")
	if ids == "" {
		ids = "（未返回操作 ID）"
	}
	return fmt.Sprintf(`操作已熔断（%s）：同一操作键已连续失败至少 3 次且没有推进。本次调用未执行。
失败操作 ID：%s
不要原样重试。请读取失败输出，修改命令、参数、路径或执行方案；如符合 TaskComplete 契约，使用 acceptedFailureOperationIds 明确接受失败，或用后续成功结果替代；结果未知时必须报告并等待显式处理，写冲突优先读取当前版本并局部重放，无法安全处理时在最终统一汇总。`, code, ids), true
}
