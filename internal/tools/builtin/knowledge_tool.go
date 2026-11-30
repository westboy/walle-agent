package builtin

import (
	"context"
	"fmt"
	"strings"

	"walle-agent/internal/rag"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
)

type knowledgeSearchInput struct {
	Query string `json:"query" jsonschema_description:"检索问题或关键词"`
	TopK  int    `json:"topK" jsonschema_description:"返回结果条数（默认 5，最大 10）"`
}

// NewKnowledgeSearch 创建 knowledge_search 工具（低风险）：
// 检索本地知识库，返回带引用编号的片段，供模型基于资料回答。
func NewKnowledgeSearch(store *rag.Store) (tool.InvokableTool, error) {
	return utils.InferTool("knowledge_search", "检索本地知识库（已导入的文档）。当问题可能涉及用户导入的资料时使用；回答时引用 [n] 编号对应来源。", func(ctx context.Context, in knowledgeSearchInput) (string, error) {
		topK := in.TopK
		if topK <= 0 {
			topK = 5
		}
		if topK > 10 {
			topK = 10
		}
		citations, err := store.Search(ctx, in.Query, topK)
		if err != nil {
			return "", err
		}
		if len(citations) == 0 {
			return "（知识库中没有相关内容）", nil
		}
		var sb strings.Builder
		for i, c := range citations {
			fmt.Fprintf(&sb, "[%d] 来源：%s（第 %d 段）\n%s\n\n", i+1, c.DocumentName, c.Seq, c.Content)
		}
		return strings.TrimSpace(sb.String()), nil
	})
}
