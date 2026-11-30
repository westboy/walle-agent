package services

import (
	"context"
	"encoding/json"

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
	trajRepo *storage.TrajectoryRepo
	recorder *trajectory.Recorder
}

// NewTrajectoryService 创建 TrajectoryService。
func NewTrajectoryService(trajRepo *storage.TrajectoryRepo, recorder *trajectory.Recorder) *TrajectoryService {
	return &TrajectoryService{trajRepo: trajRepo, recorder: recorder}
}

// ListRunIDs 返回近期有轨迹的 RunID（最新在前）。
func (s *TrajectoryService) ListRunIDs(limit int) ([]string, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	return s.trajRepo.RunIDs(context.Background(), limit)
}

// GetRunEvents 回放指定 Run 的全部事件。
func (s *TrajectoryService) GetRunEvents(runID string) ([]RunEventDTO, error) {
	list, err := s.trajRepo.ListByRun(context.Background(), runID)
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
	s.recorder.SetEnabled(enabled)
	return nil
}

// Enabled 返回当前开关状态。
func (s *TrajectoryService) Enabled() bool { return s.recorder.Enabled() }
