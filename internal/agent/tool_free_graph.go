package agent

import (
	"context"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
)

// toolFreePlaceholder 只用于让 ADK 保留工具节点；真实模型请求会在 BeforeAgent 中移除它。
type toolFreePlaceholder struct{}

func (toolFreePlaceholder) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{Name: "__walle_tool_free__", Desc: "内部占位工具"}, nil
}

func (toolFreePlaceholder) InvokableRun(context.Context, string, ...tool.Option) (string, error) {
	return capabilityUnavailableNotice, nil
}

// toolFreeGraphMiddleware 确保零工具预设仍能接收并回执模型幻觉的工具调用。
type toolFreeGraphMiddleware struct {
	adk.BaseChatModelAgentMiddleware
}

func (m *toolFreeGraphMiddleware) BeforeAgent(ctx context.Context, runCtx *adk.ChatModelAgentContext) (context.Context, *adk.ChatModelAgentContext, error) {
	runCtx.Tools = nil
	return ctx, runCtx, nil
}

// toolFreeModel 过滤 ADK 为保留工具节点而绑定的内部占位工具，真实模型仍收到空工具集。
type toolFreeModel struct {
	model.ToolCallingChatModel
}

func (m *toolFreeModel) WithTools(infos []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	filtered := make([]*schema.ToolInfo, 0, len(infos))
	for _, info := range infos {
		if info != nil && info.Name == "__walle_tool_free__" {
			continue
		}
		filtered = append(filtered, info)
	}
	bound, err := m.ToolCallingChatModel.WithTools(filtered)
	if err != nil {
		return nil, err
	}
	m.ToolCallingChatModel = bound
	return m, nil
}

func (m *toolFreeModel) Generate(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	opts = append(opts, model.WithTools(nil), model.WithDeferredTools(nil))
	return m.ToolCallingChatModel.Generate(ctx, in, opts...)
}

func (m *toolFreeModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	opts = append(opts, model.WithTools(nil), model.WithDeferredTools(nil))
	return m.ToolCallingChatModel.Stream(ctx, in, opts...)
}
