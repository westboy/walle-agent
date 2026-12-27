package builtin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
)

type webFetchInput struct {
	URL string `json:"url" jsonschema_description:"要抓取的网页 URL（http/https）"`
}

const maxWebFetchBytes = 100 * 1024

// NewWebFetch 创建 web_fetch 工具。
// NewWebFetch 创建 web_fetch 工具（中风险）：抓取网页并提取正文（去脚本样式与标签）。
func NewWebFetch() (tool.InvokableTool, error) {
	client := &http.Client{Timeout: 30 * time.Second}
	return utils.InferTool("web_fetch", "抓取网页并提取正文文本（去除脚本样式和标签）。用于查阅在线文档。", func(ctx context.Context, in webFetchInput) (string, error) {
		if !strings.HasPrefix(in.URL, "http://") && !strings.HasPrefix(in.URL, "https://") {
			tools.ReportToolNotStarted(ctx, tools.EffectEvidence{Summary: "HTTP 请求未发起", Reason: "invalid_url"})
			return "", fmt.Errorf("%w: 仅支持 http/https 链接", tools.ErrToolInput)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, in.URL, nil)
		if err != nil {
			// 不回显原始 URL（可能携带查询参数凭据），只提示模型检查链接格式。
			tools.ReportToolNotStarted(ctx, tools.EffectEvidence{Summary: "HTTP 请求未发起", Reason: "request_build_failed"})
			return "", fmt.Errorf("%w: 链接格式无法解析，请检查 URL 是否合法", tools.ErrToolInput)
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; walle/0.1)")
		req.Header.Set("Accept", "text/html,application/xhtml+xml,text/plain")
		if err := ctx.Err(); err != nil {
			tools.ReportToolNotStarted(ctx, tools.EffectEvidence{Summary: "HTTP 请求未发起", Reason: "canceled_before_dispatch"})
			return "", err
		}

		resp, err := client.Do(req)
		if err != nil {
			// Do 已调用后无法证明请求未到达服务端；超时、断网、TLS/DNS 与重定向失败均保持未知边界。
			tools.ReportToolEffect(ctx, storage.TaskOperationUnknown, tools.EffectEvidence{Summary: "HTTP 请求已派发，结果待核验", Reason: "http_request_failed"})
			if ctxErr := ctx.Err(); ctxErr != nil {
				return "", ctxErr
			}
			// 本地网络失败/HTTP 客户端超时属于工具业务失败，绝不包装 context.DeadlineExceeded 外泄为 provider_timeout。
			return "", errors.New("网页抓取失败：网络连接异常或请求超时（属于网络访问问题，不是模型服务超时）。请稍后重试、检查链接可达性或更换信息来源。")
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			tools.ReportToolEffect(ctx, storage.TaskOperationFailed, tools.EffectEvidence{Summary: "HTTP 请求返回错误状态", HTTPStatus: resp.StatusCode})
			return "", fmt.Errorf("网页返回错误状态：%s（HTTP %d）", resp.Status, resp.StatusCode)
		}

		body, err := io.ReadAll(io.LimitReader(resp.Body, maxWebFetchBytes))
		if err != nil {
			tools.ReportToolEffect(ctx, storage.TaskOperationUnknown, tools.EffectEvidence{Summary: "HTTP 响应已收到，正文读取结果待核验", HTTPStatus: resp.StatusCode, Reason: "http_body_read_failed"})
			if ctxErr := ctx.Err(); ctxErr != nil {
				return "", ctxErr
			}
			return "", errors.New("网页正文读取中断（网络连接提前断开）。请稍后重试。")
		}
		tools.ReportToolEffect(ctx, storage.TaskOperationSucceeded, tools.EffectEvidence{Summary: "已取得 HTTP 响应并读取正文", HTTPStatus: resp.StatusCode})
		text := extractText(string(body))
		if text == "" {
			return "（未能提取到正文，页面可能依赖 JavaScript 渲染）", nil
		}
		return truncate(text), nil
	})
}

var (
	reScript  = regexp.MustCompile(`(?is)<(script|style|noscript)\b[^>]*>.*?</(script|style|noscript)\s*>`)
	reTags    = regexp.MustCompile(`(?s)<[^>]+>`)
	reSpaces  = regexp.MustCompile(`[ \t]+`)
	reBlankLn = regexp.MustCompile(`\n{3,}`)
)

// extractText 去标签提取正文：优先 article/main，否则全文。
// extractText 从 HTML 提取正文：优先 article/main 容器，去 script/style，折叠空行。
func extractText(html string) string {
	if m := regexp.MustCompile(`(?is)<(article|main)\b[^>]*>(.*?)</(article|main)\s*>`).FindStringSubmatch(html); m != nil {
		html = m[2]
	}
	html = reScript.ReplaceAllString(html, "")
	html = reTags.ReplaceAllString(html, "\n")
	html = unescapeEntities(html)
	lines := strings.Split(html, "\n")
	var kept []string
	for _, ln := range lines {
		ln = strings.TrimSpace(reSpaces.ReplaceAllString(ln, " "))
		if ln != "" {
			kept = append(kept, ln)
		}
	}
	return reBlankLn.ReplaceAllString(strings.Join(kept, "\n"), "\n\n")
}

// unescapeEntities 反转义常见 HTML 实体。
func unescapeEntities(s string) string {
	replacer := strings.NewReplacer(
		"&lt;", "<", "&gt;", ">", "&quot;", `"`, "&#39;", "'", "&amp;", "&", "&nbsp;", " ",
	)
	return replacer.Replace(s)
}
