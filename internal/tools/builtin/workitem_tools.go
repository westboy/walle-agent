package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/workitem"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/compose"
)

type taskCreateInput struct {
	Subject     string `json:"subject" jsonschema_description:"工作项主题，一句话说明要完成什么"`
	Description string `json:"description,omitempty" jsonschema_description:"详细描述、验收标准或执行上下文"`
	ActiveForm  string `json:"activeForm,omitempty" jsonschema_description:"进行中时向用户展示的文本，例如“正在实现登录流程”"`
}

type taskUpdateInput struct {
	TaskID      string  `json:"taskId" jsonschema_description:"要更新的工作项 ID"`
	Status      string  `json:"status,omitempty" jsonschema_description:"pending / in_progress / completed / deleted"`
	Subject     *string `json:"subject,omitempty" jsonschema_description:"新主题；未传表示不修改"`
	Description *string `json:"description,omitempty" jsonschema_description:"新描述；传空字符串表示清空"`
	ActiveForm  *string `json:"activeForm,omitempty" jsonschema_description:"新的进行中显示文本；传空字符串表示清空"`
}

type taskGetInput struct {
	TaskID string `json:"taskId" jsonschema_description:"要查询的工作项 ID"`
}

type taskOperationCorrectionInput struct {
	RejectedOperationID       string `json:"rejectedOperationId" jsonschema_description:"可信写前拒绝的操作 ID"`
	RejectedResultRevision    int64  `json:"rejectedResultRevision" jsonschema_description:"该拒绝最新失败回执的任务修订号"`
	ReplacementOperationID    string `json:"replacementOperationId" jsonschema_description:"同一工作项下更晚成功的 file_write 操作 ID"`
	ReplacementResultRevision int64  `json:"replacementResultRevision" jsonschema_description:"替代成功回执的任务修订号"`
}

type taskCompleteInput struct {
	Summary                     string                         `json:"summary" jsonschema_description:"明确说明任务已经完成及最终交付结果"`
	Evidence                    string                         `json:"evidence,omitempty" jsonschema_description:"可核验的完成依据，例如验证结果、文件或产物引用"`
	SupersededOperationIDs      []string                       `json:"supersededOperationIds,omitempty" jsonschema_description:"可选：仅填写工具回执中已经明确提供过 ID 的失败操作（如文件写前拒绝的 rejectedOperationId），且须满足同路径或既有替代契约。普通 Shell 已知失败不单独阻止完成，同命令成功已由系统自动替代，无需重复填写；不要猜测或编造操作 ID"`
	CorrectedOperations         []taskOperationCorrectionInput `json:"correctedOperations,omitempty" jsonschema_description:"显式关联同一非空工作项下的写前拒绝与更晚的成功写入；适用于纠正到不同目标路径的情况"`
	AcceptedFailureOperationIDs []string                       `json:"acceptedFailureOperationIds,omitempty" jsonschema_description:"仅列出可证明未执行且不在写冲突范围内的 file_write 写前拒绝 ID；evidence 必须说明放弃本次操作的理由"`
}

type taskToolView struct {
	ID          string `json:"id"`
	Subject     string `json:"subject"`
	Description string `json:"description,omitempty"`
	ActiveForm  string `json:"activeForm,omitempty"`
	Status      string `json:"status"`
	CreatedAt   string `json:"createdAt,omitempty"`
	UpdatedAt   string `json:"updatedAt,omitempty"`
}

type taskToolSummary struct {
	ID      string `json:"id"`
	Subject string `json:"subject"`
	Status  string `json:"status"`
}

// NewTaskCreate 创建 TaskCreate 工具。
func NewTaskCreate(mgr *workitem.Manager) (tool.InvokableTool, error) {
	return utils.InferTool("TaskCreate",
		"在当前执行绑定的会话任务中创建工作项。用于多步骤工作、用户给出的清单或需要持续跟踪的工作；创建后返回工作项 ID。",
		func(ctx context.Context, in taskCreateInput) (string, error) {
			conversationID, runID, ok := workItemContext(ctx)
			if !ok {
				return taskToolFailure(ctx, "工作项创建失败：工具缺少 Run 上下文")
			}
			item, err := mgr.Create(ctx, conversationID, runID, workitem.CreateInput{
				Subject: in.Subject, Description: in.Description, ActiveForm: in.ActiveForm,
			})
			if err != nil {
				return taskToolFailure(ctx, fmt.Sprintf("工作项创建失败：%v", err))
			}
			return taskToolJSON(map[string]any{"task": toTaskToolView(item)}), nil
		})
}

// NewTaskList 创建 TaskList 工具。
func NewTaskList(mgr *workitem.Manager) (tool.InvokableTool, error) {
	return utils.InferTool("TaskList",
		"列出当前执行绑定任务的工作项摘要（id、subject、status），用于读取已有进度和选择下一步工作。",
		func(ctx context.Context, _ struct{}) (string, error) {
			_, runID, ok := workItemContext(ctx)
			if !ok {
				return taskToolFailure(ctx, "工作项查询失败：工具缺少 Run 上下文")
			}
			items, err := mgr.List(ctx, runID)
			if err != nil {
				return taskToolFailure(ctx, fmt.Sprintf("工作项查询失败：%v", err))
			}
			summaries := make([]taskToolSummary, 0, len(items))
			for i := range items {
				summaries = append(summaries, taskToolSummary{ID: items[i].ID, Subject: items[i].Subject, Status: items[i].Status})
			}
			return taskToolJSON(map[string]any{"tasks": summaries}), nil
		})
}

// NewTaskGet 创建 TaskGet 工具。
func NewTaskGet(mgr *workitem.Manager) (tool.InvokableTool, error) {
	return utils.InferTool("TaskGet",
		"获取当前任务指定工作项的完整详情，包括描述和进行中显示文本。",
		func(ctx context.Context, in taskGetInput) (string, error) {
			_, runID, ok := workItemContext(ctx)
			if !ok {
				return taskToolFailure(ctx, "工作项查询失败：工具缺少 Run 上下文")
			}
			if strings.TrimSpace(in.TaskID) == "" {
				return taskToolFailure(ctx, "工作项查询失败：taskId 不能为空")
			}
			item, err := mgr.Get(ctx, runID, in.TaskID)
			if errors.Is(err, storage.ErrNotFound) {
				return taskToolJSON(map[string]any{"task": nil}), nil
			}
			if err != nil {
				return taskToolFailure(ctx, fmt.Sprintf("工作项查询失败：%v", err))
			}
			return taskToolJSON(map[string]any{"task": toTaskToolView(item)}), nil
		})
}

// NewTaskUpdate 创建 TaskUpdate 工具。
func NewTaskUpdate(mgr *workitem.Manager) (tool.InvokableTool, error) {
	return utils.InferTool("TaskUpdate",
		"更新当前任务工作项的状态、主题、描述或进行中显示文本。status=deleted 表示删除工作项。",
		func(ctx context.Context, in taskUpdateInput) (string, error) {
			_, runID, ok := workItemContext(ctx)
			if !ok {
				return taskToolFailure(ctx, "工作项更新失败：工具缺少 Run 上下文")
			}
			if strings.TrimSpace(in.TaskID) == "" {
				return taskToolFailure(ctx, "工作项更新失败：taskId 不能为空")
			}
			if in.Status == "deleted" {
				if err := mgr.Delete(ctx, runID, in.TaskID); err != nil {
					return taskToolFailure(ctx, fmt.Sprintf("工作项删除失败：%v", err))
				}
				return taskToolJSON(map[string]any{"deleted": true, "taskId": in.TaskID}), nil
			}
			item, err := mgr.Update(ctx, runID, in.TaskID, workitem.UpdateInput{
				Status: in.Status, Subject: in.Subject, Description: in.Description, ActiveForm: in.ActiveForm,
			})
			if err != nil {
				return taskToolFailure(ctx, fmt.Sprintf("工作项更新失败：%v", err))
			}
			return taskToolJSON(map[string]any{"task": toTaskToolView(item)}), nil
		})
}

// NewTaskComplete creates the explicit task completion tool.
func NewTaskComplete(mgr *workitem.Manager) (tool.InvokableTool, error) {
	return utils.InferTool("TaskComplete",
		"当当前会话任务的全部工作项、操作结果和完成条件都已满足时，明确提交任务完成证据。未完成、待核验、存在未解除熔断或仅完成部分步骤时不要调用；若因条件未满足被拒绝，先根据返回原因推进工作或向用户说明现状，不要用相同参数反复重试。",
		func(ctx context.Context, in taskCompleteInput) (string, error) {
			conversationID, runID, ok := workItemContext(ctx)
			if !ok {
				return taskToolFailure(ctx, "任务完成失败：工具缺少 Run 上下文")
			}
			corrections := make([]storage.TaskOperationCorrection, 0, len(in.CorrectedOperations))
			for _, correction := range in.CorrectedOperations {
				corrections = append(corrections, storage.TaskOperationCorrection{
					RejectedOperationID: correction.RejectedOperationID, RejectedResultRevision: correction.RejectedResultRevision,
					ReplacementOperationID: correction.ReplacementOperationID, ReplacementResultRevision: correction.ReplacementResultRevision,
				})
			}
			requestID := compose.GetToolCallID(ctx)
			if identity, ok := tools.ProgressCallIdentityFromContext(ctx); ok && identity.CallID != "" {
				requestID = identity.CallID
			}
			input := storage.TaskCompletionInput{
				Summary: in.Summary, Evidence: in.Evidence, SupersededOperationIDs: in.SupersededOperationIDs,
				CorrectedOperations: corrections, AcceptedFailureOperationIDs: in.AcceptedFailureOperationIDs, RequestID: requestID,
			}
			rc, _ := tools.RunContextFrom(ctx)
			finishCompletion, err := rc.ReserveTaskCompletion()
			if err != nil {
				return taskToolFailure(ctx, fmt.Sprintf("任务完成失败：%v", err))
			}
			committed := false
			defer func() { finishCompletion(committed) }()
			if rc.VerifyTaskCompletion != nil {
				if err := rc.VerifyTaskCompletion(ctx, conversationID, runID, &input); err != nil {
					return taskToolFailure(ctx, fmt.Sprintf("任务完成失败：%v", err))
				}
			}
			completion, err := mgr.Complete(ctx, conversationID, runID, input)
			if err != nil {
				return taskToolFailure(ctx, fmt.Sprintf("任务完成失败：%v", err))
			}
			committed = true
			return taskToolJSON(map[string]any{"completion": map[string]string{
				"id": completion.ID, "summary": completion.Summary, "evidence": completion.Evidence,
			}}), nil
		})
}

func taskToolFailure(ctx context.Context, message string) (string, error) {
	tools.ReportToolEffect(ctx, storage.TaskOperationFailed, tools.EffectEvidence{Summary: "工作项操作失败"})
	return message, nil
}

func workItemContext(ctx context.Context) (conversationID, runID string, ok bool) {
	rc, ok := tools.RunContextFrom(ctx)
	if !ok || rc == nil || strings.TrimSpace(rc.ConversationID) == "" || strings.TrimSpace(rc.RunID) == "" {
		return "", "", false
	}
	return rc.ConversationID, rc.RunID, true
}

func toTaskToolView(item *storage.WorkItem) taskToolView {
	if item == nil {
		return taskToolView{}
	}
	return taskToolView{
		ID: item.ID, Subject: item.Subject, Description: item.Description, ActiveForm: item.ActiveForm,
		Status:    item.Status,
		CreatedAt: item.CreatedAt.UTC().Format("2006-01-02T15:04:05Z07:00"),
		UpdatedAt: item.UpdatedAt.UTC().Format("2006-01-02T15:04:05Z07:00"),
	}
}

func taskToolJSON(value any) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}
