package builtin

import (
	"context"

	"walle-agent/internal/memory"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
)

type saveMemoryInput struct {
	Category string `json:"category" jsonschema_description:"类别：profile(用户画像)/preference(偏好)/project(项目背景)/fact(事实)"`
	Content  string `json:"content" jsonschema_description:"要记住的内容，一句话"`
}

type recallMemoryInput struct {
	Query string `json:"query" jsonschema_description:"检索关键词；留空返回全部记忆"`
}

// NewSaveMemory 创建 save_memory 工具（中风险，balanced 模式下需审批）。
func NewSaveMemory(mgr *memory.Manager) (tool.InvokableTool, error) {
	return utils.InferTool("save_memory", "把用户的偏好、事实或项目背景存入长期记忆，跨会话生效。仅在用户明确要求记住，或信息对后续对话有长期价值时使用。", func(ctx context.Context, in saveMemoryInput) (string, error) {
		out, err := mgr.Save(ctx, in.Category, in.Content, "agent")
		if err == nil {
			tools.ReportToolEffect(ctx, storage.TaskOperationSucceeded, tools.EffectEvidence{Summary: "记忆操作已返回已知结果"})
		}
		return out, err
	})
}

// NewRecallMemory 创建 recall_memory 工具。
func NewRecallMemory(mgr *memory.Manager) (tool.InvokableTool, error) {
	return utils.InferTool("recall_memory", "检索长期记忆。当回答依赖用户偏好/历史事实/项目背景，或系统提示中的记忆索引提到相关内容时调用。", func(ctx context.Context, in recallMemoryInput) (string, error) {
		return mgr.Recall(ctx, in.Query)
	})
}
