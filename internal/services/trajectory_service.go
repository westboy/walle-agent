package services

import (
	"context"
	"encoding/json"

	"walle-agent/internal/lifecycle"
	"walle-agent/internal/storage"
	"walle-agent/internal/trajectory"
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
	trajRepo  *storage.TrajectoryRepo
	recorder  *trajectory.Recorder
	lifecycle *lifecycle.Manager
}

// NewTrajectoryService 创建 TrajectoryService。
func NewTrajectoryService(trajRepo *storage.TrajectoryRepo, recorder *trajectory.Recorder, managers ...*lifecycle.Manager) *TrajectoryService {
	var manager *lifecycle.Manager
	if len(managers) > 0 {
		manager = managers[0]
	}
	return &TrajectoryService{trajRepo: trajRepo, recorder: recorder, lifecycle: manager}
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
