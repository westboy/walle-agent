package storage

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// ProjectContextRunMetrics 是 Run 级项目上下文实验指标，不包含路径、参数或内容。
type ProjectContextRunMetrics struct {
	RunID           string
	Variant         string
	WorkspaceKey    string
	MapCalls        int
	MapCacheHits    int
	MapOutputTokens int
	DirListCalls    int
	GrepCalls       int
	FileReadCalls   int
	ToolCalls       int
	ModelRounds     int
}

// ProjectContextVariantSummary 是单个实验组的聚合效果。
type ProjectContextVariantSummary struct {
	Variant                string
	Runs                   int
	SuccessfulRuns         int
	SuccessRate            float64
	AvgInputTokens         float64
	AvgToolCalls           float64
	AvgExplorationCalls    float64
	AvgProjectMapCalls     float64
	AvgProjectMapCacheHits float64
	AvgProjectMapTokens    float64
	AvgModelRounds         float64
	AvgElapsedMS           float64
}

// ProjectContextRepo 提供项目上下文实验指标的数据访问。
type ProjectContextRepo struct {
	db *sql.DB
}

// NewProjectContextRepo 创建项目上下文指标仓储。
func NewProjectContextRepo(db *DB) *ProjectContextRepo {
	return &ProjectContextRepo{db: db.SQL}
}

// Summary 汇总普通聊天 Run 的实验组指标；对比、子 Run 和非聊天来源不进入统计。
func (r *ProjectContextRepo) Summary(ctx context.Context) ([]ProjectContextVariantSummary, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT p.variant,COUNT(*),
		COALESCE(SUM(CASE WHEN r.status = 'done' THEN 1 ELSE 0 END),0),
		AVG(COALESCE(u.input_tokens,0)),AVG(p.tool_calls),
		AVG(p.dir_list_calls + p.grep_calls + p.file_read_calls),
		AVG(p.map_calls),AVG(p.map_cache_hits),AVG(p.map_output_tokens),AVG(p.model_rounds),
		AVG(COALESCE(m.elapsed_ms,0))
		FROM project_context_runs p
		JOIN runs r ON r.id = p.run_id
		LEFT JOIN run_usage_metrics m ON m.run_id = p.run_id
		LEFT JOIN (
			SELECT run_id,SUM(input_tokens) AS input_tokens
			FROM metered_usage_ledger
			WHERE purpose IN ('work','legacy')
			GROUP BY run_id
		) u ON u.run_id = p.run_id
		WHERE r.source = 'chat' AND COALESCE(r.parent_run_id,'') = ''
		GROUP BY p.variant ORDER BY p.variant`)
	if err != nil {
		return nil, fmt.Errorf("summarize project context metrics: %w", err)
	}
	defer rows.Close()
	var result []ProjectContextVariantSummary
	for rows.Next() {
		var item ProjectContextVariantSummary
		if err := rows.Scan(&item.Variant, &item.Runs, &item.SuccessfulRuns, &item.AvgInputTokens,
			&item.AvgToolCalls, &item.AvgExplorationCalls, &item.AvgProjectMapCalls,
			&item.AvgProjectMapCacheHits, &item.AvgProjectMapTokens, &item.AvgModelRounds, &item.AvgElapsedMS); err != nil {
			return nil, err
		}
		if item.Runs > 0 {
			item.SuccessRate = float64(item.SuccessfulRuns) / float64(item.Runs)
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

// writeProjectContextRunMetricsBestEffort 用保存点隔离指标写入；失败只放弃指标，不改变 Run 终态。
func writeProjectContextRunMetricsBestEffort(ctx context.Context, tx *sql.Tx, metrics *ProjectContextRunMetrics, now time.Time) {
	if metrics == nil {
		return
	}
	if _, err := tx.ExecContext(ctx, `SAVEPOINT project_context_metrics`); err != nil {
		return
	}
	if err := writeProjectContextRunMetrics(ctx, tx, metrics, now); err != nil {
		_, _ = tx.ExecContext(ctx, `ROLLBACK TO project_context_metrics`)
		_, _ = tx.ExecContext(ctx, `RELEASE project_context_metrics`)
		return
	}
	if _, err := tx.ExecContext(ctx, `RELEASE project_context_metrics`); err != nil {
		_, _ = tx.ExecContext(ctx, `ROLLBACK TO project_context_metrics`)
		_, _ = tx.ExecContext(ctx, `RELEASE project_context_metrics`)
	}
}

func writeProjectContextRunMetrics(ctx context.Context, tx *sql.Tx, metrics *ProjectContextRunMetrics, now time.Time) error {
	if metrics == nil {
		return nil
	}
	if metrics.Variant == "" || metrics.WorkspaceKey == "" {
		return fmt.Errorf("project context metrics require variant and workspace key")
	}
	if metrics.MapCalls < 0 || metrics.MapCacheHits < 0 || metrics.MapOutputTokens < 0 ||
		metrics.DirListCalls < 0 || metrics.GrepCalls < 0 || metrics.FileReadCalls < 0 ||
		metrics.ToolCalls < 0 || metrics.ModelRounds < 0 {
		return fmt.Errorf("project context metrics must be non-negative")
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO project_context_runs
		(run_id,variant,workspace_key,map_calls,map_cache_hits,map_output_tokens,dir_list_calls,grep_calls,file_read_calls,tool_calls,model_rounds,created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(run_id) DO UPDATE SET
			variant=excluded.variant,workspace_key=excluded.workspace_key,map_calls=excluded.map_calls,
			map_cache_hits=excluded.map_cache_hits,map_output_tokens=excluded.map_output_tokens,
			dir_list_calls=excluded.dir_list_calls,grep_calls=excluded.grep_calls,file_read_calls=excluded.file_read_calls,
			tool_calls=excluded.tool_calls,model_rounds=excluded.model_rounds`,
		metrics.RunID, metrics.Variant, metrics.WorkspaceKey, metrics.MapCalls, metrics.MapCacheHits,
		metrics.MapOutputTokens, metrics.DirListCalls, metrics.GrepCalls, metrics.FileReadCalls,
		metrics.ToolCalls, metrics.ModelRounds, now)
	if err != nil {
		return fmt.Errorf("write project context metrics: %w", err)
	}
	return nil
}
