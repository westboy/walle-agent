package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"time"

	"walle-agent/internal/storage"
)

const maxCodexCatalogBytes = 8 << 20

type codexModelCatalog struct {
	Models []codexModelInfo `json:"models"`
}

type codexModelInfo struct {
	Slug                     string `json:"slug"`
	DisplayName              string `json:"display_name"`
	Visibility               string `json:"visibility"`
	SupportedInAPI           bool   `json:"supported_in_api"`
	ContextWindow            *int64 `json:"context_window"`
	MaxContextWindow         *int64 `json:"max_context_window"`
	DefaultReasoningLevel    string `json:"default_reasoning_level"`
	SupportedReasoningLevels []struct {
		Effort string `json:"effort"`
	} `json:"supported_reasoning_levels"`
	SupportsReasoningSummaryParameter *bool    `json:"supports_reasoning_summary_parameter"`
	InputModalities                   []string `json:"input_modalities"`
}

// FetchCodexModels 使用当前账号凭据拉取官方账号级模型目录，不发送推理请求。
func (m *CredentialManager) FetchCodexModels(ctx context.Context, credential *OAuthCredential) ([]ModelMeta, string, error) {
	if credential == nil {
		return nil, "", ErrCredentialNotFound
	}
	endpoint := strings.TrimRight(m.endpoints.BackendBaseURL, "/") + "/models?client_version=" + url.QueryEscape(m.endpoints.ClientVersion)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, "", fmt.Errorf("构造账号模型目录请求: %w", err)
	}
	setCodexHeaders(req, credential, m.endpoints)
	req.Header.Set("Accept", "application/json")
	resp, err := m.http.Do(req)
	if err != nil {
		return nil, "", oauthError("oauth_catalog_failed", "账号模型列表同步失败，请稍后重试", true, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxCodexCatalogBytes+1))
	if err != nil {
		return nil, "", oauthError("oauth_catalog_failed", "账号模型列表同步失败，请稍后重试", true, err)
	}
	if len(raw) > maxCodexCatalogBytes {
		return nil, "", oauthError("oauth_catalog_failed", "账号模型列表异常，请稍后重试", false, errors.New("model catalog too large"))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", oauthError("oauth_catalog_failed", "账号模型列表同步失败，请检查登录状态后重试", resp.StatusCode >= 500, fmt.Errorf("model catalog status %d", resp.StatusCode))
	}
	var catalog codexModelCatalog
	if err := json.Unmarshal(raw, &catalog); err != nil {
		return nil, "", oauthError("oauth_catalog_failed", "账号模型列表解析失败，请稍后重试", false, err)
	}
	models := mapCodexModels(catalog.Models)
	if len(models) == 0 {
		return nil, "", oauthError("oauth_catalog_failed", "当前账号没有可用的 Codex 模型", false, errors.New("empty model catalog"))
	}
	return models, resp.Header.Get("ETag"), nil
}

// SyncCodexModels 拉取目录并更新 Provider 的非秘密元数据；失败时由调用方决定是否进入 catalog_required。
func (m *CredentialManager) SyncCodexModels(ctx context.Context, providerID string) ([]ModelMeta, error) {
	if m.repo == nil {
		return nil, errors.New("provider repository is required")
	}
	p, err := m.repo.Get(ctx, providerID)
	if err != nil {
		return nil, err
	}
	if p.Type != ProtocolOpenAICodex || p.AuthKind != AuthKindCodexOAuth {
		return nil, errors.New("provider is not a Codex OAuth account")
	}
	credential, err := m.EnsureFresh(ctx, providerID, false)
	if err != nil {
		return nil, err
	}
	models, etag, err := m.FetchCodexModels(ctx, credential)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(models)
	if err != nil {
		return nil, fmt.Errorf("序列化账号模型目录: %w", err)
	}
	metadata := readCodexMetadata(p.AuthMetadataJSON)
	metadata.PlanType = credential.PlanType
	metadata.UserID = credential.UserID
	metadata.CatalogETag = etag
	metadata.CatalogSyncedAt = time.Now().UTC().Format(time.RFC3339)
	metadata.ProtocolClientVersion = m.endpoints.ClientVersion
	metadata.LastErrorCode = ""
	metadataJSON, _ := json.Marshal(metadata)
	unlock := m.lockAuth(providerID)
	defer unlock()
	if credential.AuthRevision != p.AuthRevision {
		return nil, ErrOAuthAccountMismatch
	}
	if err := m.validateAuth(ctx, providerID, credential.AuthRevision); err != nil {
		return nil, err
	}
	current, err := m.repo.Get(ctx, providerID)
	if err != nil {
		return nil, err
	}
	if err := m.repo.UpdateAuth(ctx, providerID, storage.ProviderAuthUpdate{
		ExpectedAuthRevision: p.AuthRevision,
		AuthStatus:           "ready",
		AccountID:            credential.AccountID,
		AccountLabel:         credential.AccountLabel,
		AuthRevision:         credential.AuthRevision,
		CredentialExpiresAt:  &credential.ExpiresAt,
		AuthMetadataJSON:     string(metadataJSON),
		ModelsJSON:           string(encoded),
		Enabled:              current.Enabled || current.AuthStatus == "catalog_required",
	}); err != nil {
		return nil, fmt.Errorf("保存账号模型目录: %w", err)
	}
	return models, nil
}

func mapCodexModels(items []codexModelInfo) []ModelMeta {
	models := make([]ModelMeta, 0, len(items))
	for _, item := range items {
		if strings.TrimSpace(item.Slug) == "" || item.Visibility != "list" {
			continue
		}
		meta := ModelMeta{ID: item.Slug, Name: item.DisplayName, Type: ModelTypeChat, Capabilities: []string{"tools"}, InputModalities: append([]string(nil), item.InputModalities...)}
		if meta.Name == "" {
			meta.Name = item.Slug
		}
		if item.ContextWindow != nil {
			meta.ContextWindow = int(*item.ContextWindow)
		} else if item.MaxContextWindow != nil {
			meta.ContextWindow = int(*item.MaxContextWindow)
		}
		if meta.ContextWindow > 0 {
			meta.InputTokenLimit = meta.ContextWindow
		}
		for _, level := range item.SupportedReasoningLevels {
			if effort := strings.TrimSpace(level.Effort); effort != "" && !containsString(meta.ReasoningEfforts, effort) {
				meta.ReasoningEfforts = append(meta.ReasoningEfforts, effort)
			}
		}
		if len(meta.ReasoningEfforts) > 0 || strings.TrimSpace(item.DefaultReasoningLevel) != "" {
			if !containsString(meta.Capabilities, "reasoning") {
				meta.Capabilities = append(meta.Capabilities, "reasoning")
			}
		}
		if effort := strings.TrimSpace(item.DefaultReasoningLevel); containsString(meta.ReasoningEfforts, effort) {
			meta.ReasoningEffort = effort
		}
		if item.SupportsReasoningSummaryParameter != nil && *item.SupportsReasoningSummaryParameter {
			meta.ReasoningSummary = true
		}
		if containsString(item.InputModalities, "image") && !containsString(meta.Capabilities, "vision") {
			meta.Capabilities = append(meta.Capabilities, "vision")
		}
		models = append(models, meta)
	}
	return models
}

func readCodexMetadata(raw string) CodexAccountMetadata {
	var metadata CodexAccountMetadata
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &metadata)
	}
	return metadata
}

func setCodexHeaders(req *http.Request, credential *OAuthCredential, endpoints CodexEndpoints) {
	req.Header.Set("Authorization", "Bearer "+credential.AccessToken)
	req.Header.Set("ChatGPT-Account-Id", credential.AccountID)
	req.Header.Set("originator", "codex_cli_rs")
	req.Header.Set("User-Agent", fmt.Sprintf("codex_cli_rs/%s (%s; %s) walle", endpoints.ClientVersion, runtime.GOOS, runtime.GOARCH))
	req.Header.Set("Accept", "text/event-stream")
}
