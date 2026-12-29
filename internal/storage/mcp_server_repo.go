package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// MCPServer MCP Server 配置。
type MCPServer struct {
	ID        string
	Name      string
	Transport string // stdio / sse / streamable-http
	Command   string
	Args      string // JSON 数组
	Env       string // JSON 对象
	URL       string
	Headers   string // JSON 对象
	Enabled   bool
	Status    string // connecting / connected / disconnected / error
	LastError string
	ToolCount int
	CreatedAt time.Time
}

// MCPServerRepo MCP 配置数据访问。
type MCPServerRepo struct{ db *sql.DB }

// NewMCPServerRepo 创建 repo。
func NewMCPServerRepo(db *DB) *MCPServerRepo { return &MCPServerRepo{db: db.SQL} }

// Create 插入 Server 配置。
func (r *MCPServerRepo) Create(ctx context.Context, s *MCPServer) error {
	if s.ID == "" {
		s.ID = uuid.NewString()
	}
	if s.Transport == "" {
		s.Transport = "stdio"
	}
	if s.Status == "" {
		s.Status = "disconnected"
	}
	if s.CreatedAt.IsZero() {
		s.CreatedAt = time.Now().UTC()
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO mcp_servers
		(id, name, transport, command, args, env, url, headers, enabled, status, last_error, tool_count, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		s.ID, s.Name, s.Transport, s.Command, s.Args, s.Env, s.URL, s.Headers,
		s.Enabled, s.Status, s.LastError, s.ToolCount, s.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert mcp server: %w", err)
	}
	return nil
}

// Update 用单条 UPDATE 保存配置，避免删除重建在中途丢失原记录。
func (r *MCPServerRepo) Update(ctx context.Context, s *MCPServer) error {
	if s.Transport == "" {
		s.Transport = "stdio"
	}
	if s.Status == "" {
		s.Status = "disconnected"
	}
	res, err := r.db.ExecContext(ctx, `UPDATE mcp_servers SET name = ?, transport = ?, command = ?, args = ?, env = ?, url = ?, headers = ?,
		enabled = ?, status = ?, last_error = ?, tool_count = ? WHERE id = ?`,
		s.Name, s.Transport, s.Command, s.Args, s.Env, s.URL, s.Headers, s.Enabled, s.Status, s.LastError, s.ToolCount, s.ID)
	if err != nil {
		return fmt.Errorf("update mcp server: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// List 返回全部 Server（按创建时间）。
func (r *MCPServerRepo) List(ctx context.Context) ([]MCPServer, error) {
	rows, err := r.db.QueryContext(ctx, mcpServerColumns+` FROM mcp_servers ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MCPServer
	for rows.Next() {
		s, err := scanMCPServer(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *s)
	}
	return out, rows.Err()
}

// Get 按 ID 查 Server。
func (r *MCPServerRepo) Get(ctx context.Context, id string) (*MCPServer, error) {
	row := r.db.QueryRowContext(ctx, mcpServerColumns+` FROM mcp_servers WHERE id = ?`, id)
	s, err := scanMCPServer(row)
	if errors.Is(err, ErrNotFound) {
		return nil, ErrNotFound
	}
	return s, err
}

// UpdateStatus 更新连接状态与工具数。
func (r *MCPServerRepo) UpdateStatus(ctx context.Context, id, status, lastErr string, toolCount int) error {
	_, err := r.db.ExecContext(ctx, `UPDATE mcp_servers SET status = ?, last_error = ?, tool_count = ? WHERE id = ?`,
		status, lastErr, toolCount, id)
	return err
}

// SetEnabled 启用/停用。
func (r *MCPServerRepo) SetEnabled(ctx context.Context, id string, enabled bool) error {
	_, err := r.db.ExecContext(ctx, `UPDATE mcp_servers SET enabled = ? WHERE id = ?`, enabled, id)
	return err
}

// Delete 删除配置。
func (r *MCPServerRepo) Delete(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM mcp_servers WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

const mcpServerColumns = `SELECT id, name, transport, command, args, env, url, headers, enabled, status, last_error, tool_count, created_at`

func scanMCPServer(row interface{ Scan(...any) error }) (*MCPServer, error) {
	var s MCPServer
	if err := row.Scan(&s.ID, &s.Name, &s.Transport, &s.Command, &s.Args, &s.Env, &s.URL, &s.Headers,
		&s.Enabled, &s.Status, &s.LastError, &s.ToolCount, &s.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &s, nil
}
