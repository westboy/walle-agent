package agent

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/schema"
)

var errNoProgress = errors.New("模型或工具执行没有新的进展，已暂停任务。")

// toolLoopGuard 只在一次 Run 内保留上个工具批次的摘要，调用 ID 随请求变化，不参与比较。
// 前三次相同结果允许模型读取诊断并修正；第四次仍无变化时才作为最终兜底终止。
type toolLoopGuard struct {
	adk.BaseChatModelAgentMiddleware
	last  [sha256.Size]byte
	count int
}

func (g *toolLoopGuard) BeforeModelRewriteState(ctx context.Context, state *adk.ChatModelAgentState, _ *adk.ModelContext) (context.Context, *adk.ChatModelAgentState, error) {
	msgs := state.Messages
	i := len(msgs)
	for i > 0 && msgs[i-1].Role == schema.Tool {
		i--
	}
	if i == 0 || i == len(msgs) || msgs[i-1].Role != schema.Assistant || len(msgs[i-1].ToolCalls) != len(msgs)-i {
		// 阶段回答、内部继续提示和上下文压缩不是新的完整工具批次，不能清零连续批次计数。
		return ctx, state, nil
	}
	h := sha256.New()
	for j, call := range msgs[i-1].ToolCalls {
		for _, value := range []string{call.Function.Name, call.Function.Arguments, msgs[i+j].Content} {
			fmt.Fprintf(h, "%d:%s", len(value), value)
		}
	}
	sum := [sha256.Size]byte(h.Sum(nil))
	if sum != g.last {
		g.last, g.count = sum, 0
	}
	g.count++
	if g.count >= 4 {
		return ctx, state, errNoProgress
	}
	return ctx, state, nil
}
