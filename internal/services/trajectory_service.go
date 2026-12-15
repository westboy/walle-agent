package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"walle-agent/internal/lifecycle"
	"walle-agent/internal/storage"
	"walle-agent/internal/trajectory"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// RunEventDTO 返回给前端的轨迹事件。
type RunEventDTO struct {
	Seq       int64  `json:"seq"`
	Type      string `json:"type"`
	Payload   any    `json:"payload"`
	CreatedAt string `json:"createdAt"`
}

// TrajectoryService 轨迹查询与管理 API。
type TrajectoryService struct {
	level      zap.AtomicLevel
	logDir     string
	openTarget func(string, string) error
	trajRepo   *storage.TrajectoryRepo
	recorder   *trajectory.Recorder
	lifecycle  *lifecycle.Manager
}

// NewTrajectoryService 创建 TrajectoryService。
func NewTrajectoryService(trajRepo *storage.TrajectoryRepo, recorder *trajectory.Recorder, level zap.AtomicLevel, logDir string, manager *lifecycle.Manager) *TrajectoryService {
	return &TrajectoryService{
		trajRepo: trajRepo, recorder: recorder, level: level, lifecycle: manager,
		logDir: logDir, openTarget: openWorkspaceTarget,
	}
}

// OpenLogDirectory 仅打开本实例已有的日志目录，不接受前端路径或打开方式。
func (s *TrajectoryService) OpenLogDirectory() error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	info, err := os.Lstat(s.logDir)
	if err != nil {
		return fmt.Errorf("无法访问日志目录: %w", err)
	}
	if !info.IsDir() {
		return errors.New("日志目录不可用")
	}
	if err := s.openTarget(s.logDir, "explorer"); err != nil {
		return fmt.Errorf("打开日志目录失败: %w", err)
	}
	return nil
}

// ParseLogLevel 统一启动配置和界面可选范围，不允许把 Panic、Fatal 作为输出阈值。
func ParseLogLevel(value string) (zapcore.Level, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "debug":
		return zap.DebugLevel, nil
	case "info":
		return zap.InfoLevel, nil
	case "warn":
		return zap.WarnLevel, nil
	case "error":
		return zap.ErrorLevel, nil
	default:
		return zap.InfoLevel, errors.New("日志级别仅支持 DEBUG、INFO、WARN、ERROR")
	}
}

// GetLogLevel 返回本次启动中所有应用日志共用的级别。
func (s *TrajectoryService) GetLogLevel() string { return s.level.String() }

// SetLogLevel 即时切换当前实例的级别，独立于轨迹开关，不保存到数据库。
func (s *TrajectoryService) SetLogLevel(value string) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	level, err := ParseLogLevel(value)
	if err != nil {
		return err
	}
	s.level.SetLevel(level)
	return nil
}

// ListRunIDs 返回近期有轨迹的 RunID（最新在前）。
func (s *TrajectoryService) ListRunIDs(limit int) ([]string, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	return s.trajRepo.RunIDs(op.Context, limit)
}

// GetRunEvents 回放指定 Run 的全部事件。
func (s *TrajectoryService) GetRunEvents(runID string) ([]RunEventDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	list, err := s.trajRepo.ListByRun(op.Context, runID)
	if err != nil {
		return nil, err
	}
	out := make([]RunEventDTO, 0, len(list))
	for _, e := range list {
		out = append(out, RunEventDTO{
			Seq:       e.Seq,
			Type:      e.Type,
			Payload:   json.RawMessage(e.Payload),
			CreatedAt: e.CreatedAt.Format("2006-01-02 15:04:05"),
		})
	}
	return out, nil
}

// SetEnabled 开关轨迹落盘（下一次事件生效）。
func (s *TrajectoryService) SetEnabled(enabled bool) error {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return err
	}
	defer op.Done()
	s.recorder.SetEnabled(enabled)
	return nil
}

// Enabled 返回当前开关状态。
func (s *TrajectoryService) Enabled() bool { return s.recorder.Enabled() }
