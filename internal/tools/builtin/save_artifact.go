package builtin

import (
	"context"
	"fmt"
	"strings"

	"walle-agent/internal/artifact"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
)

type saveArtifactInput struct {
	Type       string `json:"type" jsonschema_description:"产物类型：markdown / code / html / svg"`
	Title      string `json:"title" jsonschema_description:"产物标题（简短概括；留空取内容首行）"`
	Content    string `json:"content" jsonschema_description:"完整内容（长文档/代码/HTML 全文）"`
	ArtifactID string `json:"artifactId,omitempty" jsonschema_description:"更新已有产物时传其 ID；新建留空"`
}

// NewSaveArtifact 创建 save_artifact 工具（中风险，balanced 模式下需审批）：
// 把长文档/代码/HTML 保存为右侧产物面板的版本化产物，避免淹没消息流。
// artifactId 为空时新建（v1），非空时对该产物追加新版本；
// 会话与 Run 上下文经 tools.RunContextFrom 注入（引擎 RunContext 透传）。
// 失败以可读文本返回而非 error：工具 error 会中断整个 ADK Run
// （同 shell_exec 非零退出码惯例，M3 真机验证），输入类错误应让模型自行纠正。
func NewSaveArtifact(mgr *artifact.Manager) (tool.InvokableTool, error) {
	return utils.InferTool("save_artifact",
		"把长篇内容（文档/代码/HTML/SVG）保存为产物面板中可编辑、可版本切换的产物。当内容较长、直接放在回复里会淹没信息流时使用；更新已保存的产物时传入其 artifactId。",
		func(ctx context.Context, in saveArtifactInput) (string, error) {
			rc, ok := tools.RunContextFrom(ctx)
			if !ok {
				tools.ReportToolEffect(ctx, storage.TaskOperationFailed, tools.EffectEvidence{Summary: "缺少会话上下文，产物未保存"})
				return "保存失败：工具缺少会话上下文", nil
			}
			if strings.TrimSpace(in.ArtifactID) == "" {
				a, err := mgr.Create(ctx, rc.ConversationID, rc.RunID, in.Type, in.Title, in.Content)
				if err != nil {
					return fmt.Sprintf("保存失败：%v", err), nil
				}
				tools.ReportToolEffect(ctx, storage.TaskOperationSucceeded, tools.EffectEvidence{Summary: "产物版本已保存"})
				return fmt.Sprintf("已保存产物《%s》（artifactId=%s，version=%d）。后续更新请传同一 artifactId。",
					a.Title, a.ID, a.CurrentVersion), nil
			}
			// 更新路径：校验产物归属当前会话，防止跨会话误改
			a, _, err := mgr.Detail(ctx, in.ArtifactID)
			if err != nil {
				tools.ReportToolEffect(ctx, storage.TaskOperationFailed, tools.EffectEvidence{Summary: "无法读取已有产物，更新未开始"})
				return fmt.Sprintf("保存失败：%v", err), nil
			}
			if a.ConversationID != rc.ConversationID {
				tools.ReportToolEffect(ctx, storage.TaskOperationFailed, tools.EffectEvidence{Summary: "产物不属于当前会话，更新未开始"})
				return "保存失败：该产物不属于当前会话", nil
			}
			updated, err := mgr.UpdateForRun(ctx, in.ArtifactID, in.Content, rc.RunID)
			if err != nil {
				return fmt.Sprintf("保存失败：%v", err), nil
			}
			tools.ReportToolEffect(ctx, storage.TaskOperationSucceeded, tools.EffectEvidence{Summary: "产物版本已更新"})
			return fmt.Sprintf("已更新产物《%s》（artifactId=%s，version=%d，历史版本可在面板回切）。",
				updated.Title, updated.ID, updated.CurrentVersion), nil
		})
}
