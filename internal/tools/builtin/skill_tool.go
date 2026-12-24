package builtin

import (
	"context"

	"walle-agent/internal/skills"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
)

type loadSkillInput struct {
	Name string `json:"name" jsonschema_description:"技能名；留空返回可用技能列表"`
	File string `json:"file,omitempty" jsonschema_description:"可选：技能内资源文件的相对路径（如 references/guide.md）；留空返回技能正文"`
}

// NewLoadSkill 创建 load_skill 工具：按需加载技能全文（节省上下文）。
func NewLoadSkill(reg *skills.Registry) (tool.InvokableTool, error) {
	return utils.InferTool("load_skill", "加载一个技能的完整指令。当任务与某个技能的描述匹配时调用；name 留空可查看可用技能列表。标准 Claude 技能的资源文件（references/scripts/assets）可传 file 读取。", func(ctx context.Context, in loadSkillInput) (string, error) {
		if in.Name == "" {
			return reg.Load("")
		}
		if in.File != "" {
			return reg.LoadFile(in.Name, in.File)
		}
		return reg.Load(in.Name)
	})
}
