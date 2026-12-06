package builtin

import (
	"context"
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
		tools.ReportToolEffect(ctx, storage.TaskOperationFailed, tools.EffectEvidence{Summary: "HTTP 请求未发起"})
		if !strings.HasPrefix(in.URL, "http://") && !strings.HasPrefix(in.URL, "https://") {
			return "", fmt.Errorf("only http/https urls are supported")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, in.URL, nil)
		if err != nil {
			return "", err
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; walle/0.1)")
		req.Header.Set("Accept", "text/html,application/xhtml+xml,text/plain")

		tools.ReportToolEffect(ctx, storage.TaskOperationUnknown, tools.EffectEvidence{Summary: "HTTP 请求已提交，结果待核验"})
		resp, err := client.Do(req)
		if err != nil {
			return "", fmt.Errorf("fetch: %w", err)
		}
		defer resp.Body.Close()
		status := storage.TaskOperationSucceeded
		summary := "已收到 HTTP 响应"
		if resp.StatusCode >= 400 {
			status = storage.TaskOperationUnknown
			summary = "HTTP 请求返回错误状态，外部效果待核验"
		}
		tools.ReportToolEffect(ctx, status, tools.EffectEvidence{Summary: summary, HTTPStatus: resp.StatusCode})
		if resp.StatusCode >= 400 {
			return "", fmt.Errorf("http %d %s", resp.StatusCode, resp.Status)
		}

		body, err := io.ReadAll(io.LimitReader(resp.Body, maxWebFetchBytes))
		if err != nil {
			return "", err
		}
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
