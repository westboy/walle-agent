package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"walle-agent/internal/secret"
	"walle-agent/internal/storage"
)

// Embedder 嵌入客户端接口（eino components/embedding.Embedder 的窄接口形式：
// 不依赖 eino Option，便于 rag 层以接口隔离并在测试中替身）。
type Embedder interface {
	EmbedStrings(ctx context.Context, texts []string) ([][]float64, error)
}

// EmbeddingProgress 在每批向量提交后报告已完成条数，供知识库导入任务展示阶段进度。
type EmbeddingProgress func(completed, total int)

// ProgressEmbedder 是可报告进度的嵌入客户端；旧替身只需实现 Embedder。
type ProgressEmbedder interface {
	EmbedStringsWithProgress(ctx context.Context, texts []string, progress EmbeddingProgress) ([][]float64, error)
}

// ErrProviderDisabled 表示嵌入模型所属供应商已停用，禁止继续向该端点发送请求。
var ErrProviderDisabled = errors.New("嵌入模型所属供应商已停用，请重新选择可用模型")

const (
	// embeddingBatchSize 单批嵌入条数（限流友好，设计风险对策：批量请求）。
	embeddingBatchSize = 16
	// embeddingMaxRetries 最大尝试次数（含首次）；仅对 5xx/429/网络错误重试。
	embeddingMaxRetries = 3
	// embeddingRetryBase 指数退避基数：200ms * 2^(attempt-1)。
	embeddingRetryBase = 200 * time.Millisecond
	// embeddingTimeout 单次 HTTP 超时。
	embeddingTimeout = 60 * time.Second
)

// EmbeddingClient OpenAI 兼容 /embeddings 客户端（D2：复用 Keychain Key，零新依赖）。
type EmbeddingClient struct {
	baseURL string
	apiKey  string
	model   string
	http    *http.Client
}

// NewEmbeddingClient 创建嵌入客户端；baseURL 不带 /embeddings 后缀。
func NewEmbeddingClient(baseURL, apiKey, model string) *EmbeddingClient {
	return &EmbeddingClient{
		baseURL: strings.TrimSuffix(baseURL, "/"),
		apiKey:  apiKey,
		model:   model,
		http:    &http.Client{Timeout: embeddingTimeout},
	}
}

// ValidateEmbeddingModelRef 在写入知识库设置前核对供应商、模型存在性和嵌入用途。
// 旧版未分类模型仅在引用与当前配置相同时继续兼容，不能作为新选择写入。
func ValidateEmbeddingModelRef(ctx context.Context, providerRepo *storage.ProviderRepo, ref, currentRef string) error {
	_, _, err := resolveEmbeddingModel(ctx, providerRepo, ref, ref == currentRef)
	return err
}

// NewEmbedderFromRef 按 "providerID::modelID" 引用构造嵌入客户端：
// Provider 配置取自存储，API Key 经 Keychain（与 ChatModel 同路径）。
// 本地端点（localhost/127.0.0.1，如 Ollama）允许无 Key。
// currentRef 用于仅兼容仍然生效的旧版未分类嵌入引用。
func NewEmbedderFromRef(ctx context.Context, providerRepo *storage.ProviderRepo, ref, currentRef string) (Embedder, error) {
	p, modelID, err := resolveEmbeddingModel(ctx, providerRepo, ref, ref == currentRef)
	if err != nil {
		return nil, err
	}
	apiKey, err := secret.GetProviderKey(p.ID)
	if err != nil {
		return nil, fmt.Errorf("读取 API Key: %w", err)
	}
	if apiKey == "" && !isLocalBaseURL(p.BaseURL) {
		return nil, fmt.Errorf("Provider %s 未配置 API Key，无法调用嵌入模型", p.Name)
	}
	return NewEmbeddingClient(p.BaseURL, apiKey, modelID), nil
}

func resolveEmbeddingModel(ctx context.Context, providerRepo *storage.ProviderRepo, ref string, allowLegacy bool) (*storage.Provider, string, error) {
	providerID, modelID, ok := strings.Cut(ref, "::")
	if !ok || providerID == "" || modelID == "" {
		return nil, "", fmt.Errorf("嵌入模型引用格式应为 providerID::modelID，当前为 %q", ref)
	}
	p, err := providerRepo.Get(ctx, providerID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return nil, "", fmt.Errorf("嵌入模型所属 Provider 不存在（%s）", providerID)
		}
		return nil, "", fmt.Errorf("读取 Provider 配置: %w", err)
	}
	if !p.Enabled {
		return nil, "", ErrProviderDisabled
	}
	meta, err := modelMetadata(p, modelID)
	if err != nil {
		return nil, "", fmt.Errorf("嵌入模型配置无效: %w", err)
	}
	if !meta.SupportsEmbedding() && !(allowLegacy && meta.Type == "") {
		return nil, "", ErrModelNotEmbedding
	}
	return p, modelID, nil
}

// isLocalBaseURL 判断是否为本地端点（免 Key，与 Registry.ChatModel 同口径）。
func isLocalBaseURL(baseURL string) bool {
	return strings.Contains(baseURL, "localhost") || strings.Contains(baseURL, "127.0.0.1")
}

// embeddingRequest / embeddingResponse OpenAI 兼容 embeddings 协议子集。
type (
	embeddingRequest struct {
		Model string   `json:"model"`
		Input []string `json:"input"`
	}
	embeddingResponse struct {
		Data []struct {
			Embedding []float64 `json:"embedding"`
			Index     int       `json:"index"`
		} `json:"data"`
		Error *struct {
			Message string `json:"message"`
			Type    string `json:"type"`
		} `json:"error"`
	}
)

// EmbedStrings 批量嵌入：内部按 embeddingBatchSize 分批请求，向量按输入顺序返回。
func (c *EmbeddingClient) EmbedStrings(ctx context.Context, texts []string) ([][]float64, error) {
	return c.EmbedStringsWithProgress(ctx, texts, nil)
}

// EmbedStringsWithProgress 批量嵌入并在每批完成后报告累计进度。
func (c *EmbeddingClient) EmbedStringsWithProgress(ctx context.Context, texts []string, progress EmbeddingProgress) ([][]float64, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	out := make([][]float64, len(texts))
	for start := 0; start < len(texts); start += embeddingBatchSize {
		end := start + embeddingBatchSize
		if end > len(texts) {
			end = len(texts)
		}
		vecs, err := c.embedBatch(ctx, texts[start:end])
		if err != nil {
			return nil, err
		}
		copy(out[start:end], vecs)
		if progress != nil {
			progress(end, len(texts))
		}
	}
	return out, nil
}

// embedBatch 单批请求：指数退避重试；4xx（除 429）不重试直接转分类错误。
func (c *EmbeddingClient) embedBatch(ctx context.Context, batch []string) ([][]float64, error) {
	body, err := json.Marshal(embeddingRequest{Model: c.model, Input: batch})
	if err != nil {
		return nil, fmt.Errorf("序列化嵌入请求: %w", err)
	}
	var lastErr error
	for attempt := 0; attempt < embeddingMaxRetries; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(1<<(attempt-1)) * embeddingRetryBase):
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/embeddings", bytes.NewReader(body))
		if err != nil {
			return nil, fmt.Errorf("构造嵌入请求: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		if c.apiKey != "" {
			req.Header.Set("Authorization", "Bearer "+c.apiKey)
		}
		resp, err := c.http.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("请求 /embeddings 失败: %w", err)
			continue
		}
		var er embeddingResponse
		decodeErr := json.NewDecoder(resp.Body).Decode(&er)
		resp.Body.Close()
		if decodeErr != nil {
			lastErr = fmt.Errorf("解析嵌入响应: %w", decodeErr)
			continue
		}
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("embeddings 接口返回 %d：%s", resp.StatusCode, apiErrorMessage(&er))
			// 4xx（除 429）多为参数/鉴权问题，重试无意义
			if resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests {
				return nil, ClassifyError(lastErr)
			}
			continue
		}
		if er.Error != nil {
			return nil, ClassifyError(fmt.Errorf("embeddings 接口错误：%s", er.Error.Message))
		}
		if len(er.Data) != len(batch) {
			return nil, ClassifyError(fmt.Errorf("embeddings 接口返回 %d 个向量，与输入 %d 条不一致", len(er.Data), len(batch)))
		}
		out := make([][]float64, len(batch))
		for _, d := range er.Data {
			if d.Index < 0 || d.Index >= len(batch) {
				return nil, ClassifyError(fmt.Errorf("embeddings 接口返回越界序号 %d", d.Index))
			}
			out[d.Index] = d.Embedding
		}
		for i, v := range out {
			if len(v) == 0 {
				return nil, ClassifyError(fmt.Errorf("embeddings 接口第 %d 条返回空向量", i+1))
			}
		}
		return out, nil
	}
	if lastErr == nil {
		lastErr = errors.New("embeddings 请求失败")
	}
	return nil, ClassifyError(fmt.Errorf("embeddings 请求失败（重试 %d 次）: %w", embeddingMaxRetries, lastErr))
}

// apiErrorMessage 提取上游错误文案（响应体无 error 字段时为空）。
func apiErrorMessage(er *embeddingResponse) string {
	if er != nil && er.Error != nil && er.Error.Message != "" {
		return er.Error.Message
	}
	return "未知错误"
}
