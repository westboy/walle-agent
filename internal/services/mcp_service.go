package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"walle-agent/internal/lifecycle"
	"walle-agent/internal/mcp"
	"walle-agent/internal/storage"
)

// MCPServerDTO 返回给前端的 Server 信息。
type MCPServerDTO struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Transport string   `json:"transport"`
	Command   string   `json:"command"`
	Args      []string `json:"args"`
	URL       string   `json:"url"`
	Enabled   bool     `json:"enabled"`
	Status    string   `json:"status"`
	LastError string   `json:"lastError"`
	ToolCount int      `json:"toolCount"`
	Tools     []string `json:"tools"` // 已注册的限定工具名
}

// MCPServerInput 保存 Server 的入参。
type MCPServerInput struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Transport string            `json:"transport"`
	Command   string            `json:"command"`
	Args      []string          `json:"args"`
	Env       map[string]string `json:"env"`
	URL       string            `json:"url"`
	Headers   map[string]string `json:"headers"`
	Enabled   bool              `json:"enabled"`
}

// MCPTemplate 发现目录条目（curated 社区 Server）。
type MCPTemplate struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Transport   string   `json:"transport"`
	Command     string   `json:"command"`
	Args        []string `json:"args"`
	URL         string   `json:"url"`
	Official    bool     `json:"official"`
}

// MCPService MCP 管理 API。
type MCPService struct {
	manager   *mcp.Manager
	repo      *storage.MCPServerRepo
	lifecycle *lifecycle.Manager
}

// NewMCPService 创建 MCPService。
func NewMCPService(manager *mcp.Manager, repo *storage.MCPServerRepo, managers ...*lifecycle.Manager) *MCPService {
	var lifecycleManager *lifecycle.Manager
	if len(managers) > 0 {
		lifecycleManager = managers[0]
	}
	return &MCPService{manager: manager, repo: repo, lifecycle: lifecycleManager}
}

// ListServers 返回全部 Server（含连接状态与已注册工具）。
func (s *MCPService) ListServers() ([]MCPServerDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	servers, err := s.repo.List(op.Context)
	if err != nil {
		return nil, err
	}
	status := s.manager.Status()
	out := make([]MCPServerDTO, 0, len(servers))
	for i := range servers {
		sv := servers[i]
		var args []string
		if sv.Args != "" {
			json.Unmarshal([]byte(sv.Args), &args)
		}
		dto := MCPServerDTO{
			ID: sv.ID, Name: sv.Name, Transport: sv.Transport,
			Command: sv.Command, Args: args, URL: sv.URL,
			Enabled: sv.Enabled, Status: sv.Status, LastError: sv.LastError,
			ToolCount: status[sv.ID],
		}
		out = append(out, dto)
	}
	return out, nil
}

// SaveServer 新建或更新 Server（保存后按需连接/断开）。
func (s *MCPService) SaveServer(in MCPServerInput) (*MCPServerDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	ctx := op.Context
	if in.Name == "" {
		return nil, fmt.Errorf("Server 名称不能为空")
	}
	argsJSON, _ := json.Marshal(in.Args)
	envJSON, _ := json.Marshal(in.Env)
	headersJSON, _ := json.Marshal(in.Headers)
	if in.Transport == "" {
		in.Transport = "stdio"
	}

	sv := &storage.MCPServer{
		ID: in.ID, Name: in.Name, Transport: in.Transport,
		Command: in.Command, Args: string(argsJSON), Env: string(envJSON),
		URL: in.URL, Headers: string(headersJSON), Enabled: in.Enabled,
	}
	if sv.ID == "" {
		if err := s.repo.Create(ctx, sv); err != nil {
			return nil, err
		}
	} else {
		existing, err := s.repo.Get(ctx, sv.ID)
		if err != nil {
			return nil, err
		}
		if err := s.manager.Disconnect(ctx, sv.ID); err != nil {
			return nil, err
		}
		if err := s.repo.Update(ctx, sv); err != nil {
			if reconnectErr := s.manager.Connect(ctx, existing); reconnectErr != nil {
				return nil, errors.Join(err, reconnectErr)
			}
			return nil, err
		}
	}

	// 启用则立即连接
	var connectErr error
	if sv.Enabled {
		if err := s.manager.Connect(ctx, sv); err != nil {
			if statusErr := s.repo.UpdateStatus(ctx, sv.ID, "error", err.Error(), 0); statusErr != nil {
				return nil, errors.Join(err, statusErr)
			}
			connectErr = err
		}
	}
	list, err := s.ListServers()
	if err != nil {
		return nil, errors.Join(connectErr, err)
	}
	for i := range list {
		if list[i].ID == sv.ID {
			return &list[i], connectErr
		}
	}
	return nil, errors.Join(connectErr, fmt.Errorf("保存后未找到 Server"))
}

// DeleteServer 删除并断开。
func (s *MCPService) DeleteServer(id string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	ctx := op.Context
	if err := s.manager.Disconnect(ctx, id); err != nil {
		return err
	}
	return s.repo.Delete(ctx, id)
}

// SetServerEnabled 启用/停用（停用即断开）。
func (s *MCPService) SetServerEnabled(id string, enabled bool) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	ctx := op.Context
	if err := s.repo.SetEnabled(ctx, id, enabled); err != nil {
		return err
	}
	if enabled {
		sv, err := s.repo.Get(ctx, id)
		if err != nil {
			return err
		}
		if err := s.manager.Connect(ctx, sv); err != nil {
			s.repo.UpdateStatus(ctx, id, "error", err.Error(), 0)
			return err
		}
		return nil
	}
	return s.manager.Disconnect(ctx, id)
}

// ImportClaudeConfig 导入 Claude Desktop 的 mcpServers 配置。
// 格式：{"mcpServers": {"name": {"command": "npx", "args": [...], "env": {...}} 或 {"url": "...", "headers": {...}}}}
func (s *MCPService) ImportClaudeConfig(configJSON string) (int, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return 0, err
	}
	defer op.Done()
	var cfg struct {
		MCPServers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(configJSON), &cfg); err != nil {
		return 0, fmt.Errorf("JSON 解析失败: %w", err)
	}
	if len(cfg.MCPServers) == 0 {
		return 0, fmt.Errorf("未找到 mcpServers 配置")
	}

	imported := 0
	var importErr error
	for name, sc := range cfg.MCPServers {
		transport := "stdio"
		if sc.URL != "" {
			transport = "sse"
		}
		in := MCPServerInput{
			Name: name, Transport: transport,
			Command: sc.Command, Args: sc.Args, Env: sc.Env,
			URL: sc.URL, Headers: sc.Headers, Enabled: true,
		}
		saved, err := s.SaveServer(in)
		if err != nil {
			importErr = errors.Join(importErr, fmt.Errorf("%s: %w", name, err))
		}
		if saved != nil {
			imported++
		}
	}
	if importErr != nil {
		return imported, fmt.Errorf("导入 %d/%d 个 Server 成功，其余失败: %w", imported, len(cfg.MCPServers), importErr)
	}
	return imported, nil
}

// ListTemplates 返回发现目录（curated 社区 Server 列表）。
func (s *MCPService) ListTemplates() ([]MCPTemplate, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	return []MCPTemplate{
		{Name: "fetch", Description: "网页内容抓取（转 markdown）", Transport: "stdio", Command: "uvx", Args: []string{"mcp-server-fetch"}, Official: true},
		{Name: "filesystem", Description: "文件系统访问（限定目录）", Transport: "stdio", Command: "npx", Args: []string{"-y", "@modelcontextprotocol/server-filesystem", "/path/to/dir"}, Official: true},
		{Name: "github", Description: "GitHub 仓库/Issue/PR 操作", Transport: "stdio", Command: "npx", Args: []string{"-y", "@modelcontextprotocol/server-github"}, Official: true},
		{Name: "memory", Description: "知识图谱记忆（官方示例）", Transport: "stdio", Command: "npx", Args: []string{"-y", "@modelcontextprotocol/server-memory"}, Official: true},
		{Name: "amap-maps", Description: "高德地图（国内常用）", Transport: "stdio", Command: "npx", Args: []string{"-y", "@amap/amap-maps-mcp-server"}, Official: false},
	}, nil
}
