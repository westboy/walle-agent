package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Preset 运行模式预设（落库形态）。
type Preset struct {
	ID             string
	Name           string
	Icon           string
	SystemPrompt   string
	ModelID        string
	ToolsJSON      string
	PermissionMode string
	SkillsJSON     string
	MaxIterations  int
	Builtin        bool
	CreatedAt      time.Time
}

// PresetRepo 预设数据访问。
type PresetRepo struct{ db *sql.DB }

func NewPresetRepo(db *DB) *PresetRepo { return &PresetRepo{db: db.SQL} }

// Upsert 插入或更新预设。
// Upsert 插入或更新预设（按 ID 冲突更新）。
func (r *PresetRepo) Upsert(ctx context.Context, p *Preset) error {
	if p.ToolsJSON == "" {
		p.ToolsJSON = "[]"
	}
	if p.SkillsJSON == "" {
		p.SkillsJSON = "[]"
	}
	if p.PermissionMode == "" {
		p.PermissionMode = "balanced"
	}
	if p.MaxIterations <= 0 {
		p.MaxIterations = 25
	}
	if p.CreatedAt.IsZero() {
		p.CreatedAt = time.Now().UTC()
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO presets
		(id, name, icon, system_prompt, model_id, tools_json, permission_mode, skills_json, max_iterations, builtin, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name, icon = excluded.icon,
			system_prompt = excluded.system_prompt, model_id = excluded.model_id,
			tools_json = excluded.tools_json, permission_mode = excluded.permission_mode,
			skills_json = excluded.skills_json, max_iterations = excluded.max_iterations`,
		p.ID, p.Name, p.Icon, p.SystemPrompt, p.ModelID, p.ToolsJSON, p.PermissionMode,
		p.SkillsJSON, p.MaxIterations, p.Builtin, p.CreatedAt)
	if err != nil {
		return fmt.Errorf("upsert preset: %w", err)
	}
	return nil
}

// List 返回全部预设（内置优先，按名称）。
// List 返回全部预设：内置优先，其余按名称。
func (r *PresetRepo) List(ctx context.Context) ([]Preset, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, name, icon, system_prompt, model_id, tools_json,
		permission_mode, skills_json, max_iterations, builtin, created_at FROM presets
		ORDER BY builtin DESC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Preset
	for rows.Next() {
		var p Preset
		if err := rows.Scan(&p.ID, &p.Name, &p.Icon, &p.SystemPrompt, &p.ModelID, &p.ToolsJSON,
			&p.PermissionMode, &p.SkillsJSON, &p.MaxIterations, &p.Builtin, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Get 按 ID 查预设；不存在返回 ErrNotFound。
func (r *PresetRepo) Get(ctx context.Context, id string) (*Preset, error) {
	row := r.db.QueryRowContext(ctx, `SELECT id, name, icon, system_prompt, model_id, tools_json,
		permission_mode, skills_json, max_iterations, builtin, created_at FROM presets WHERE id = ?`, id)
	var p Preset
	if err := row.Scan(&p.ID, &p.Name, &p.Icon, &p.SystemPrompt, &p.ModelID, &p.ToolsJSON,
		&p.PermissionMode, &p.SkillsJSON, &p.MaxIterations, &p.Builtin, &p.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &p, nil
}

// SeedBuiltins 把内置预设写入数据库（已存在则更新定义，保留用户自定义）。
// SeedBuiltins 写入内置预设种子；用户已改为自定义（Builtin=false）的同 ID 预设不被覆盖。
func (r *PresetRepo) SeedBuiltins(ctx context.Context, presets []Preset) error {
	for i := range presets {
		p := presets[i]
		p.Builtin = true
		existing, err := r.Get(ctx, p.ID)
		if err == nil && !existing.Builtin {
			continue // 用户已改为自定义，不覆盖
		}
		if err := r.Upsert(ctx, &p); err != nil {
			return err
		}
	}
	return nil
}

// MarshalTools 辅助：工具列表 → JSON。
func MarshalTools(tools []string) string {
	if len(tools) == 0 {
		return "[]"
	}
	b, _ := json.Marshal(tools)
	return string(b)
}

// UnmarshalTools 辅助：JSON → 工具列表。
func UnmarshalTools(s string) []string {
	var out []string
	json.Unmarshal([]byte(s), &out)
	return out
}
