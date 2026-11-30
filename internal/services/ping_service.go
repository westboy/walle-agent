package services

import (
	"runtime"
	"time"
)

// PingResult 是 PingService.Ping 的返回结构。
type PingResult struct {
	Message   string `json:"message"`
	GoVersion string `json:"goVersion"`
	Timestamp int64  `json:"timestamp"`
}

// PingService 用于验证 Wails v3 前后端绑定链路（T1 验收用，后续可保留作健康检查）。
type PingService struct{}

func (s *PingService) Ping() PingResult {
	return PingResult{
		Message:   "pong from walle backend",
		GoVersion: runtime.Version(),
		Timestamp: time.Now().UnixMilli(),
	}
}
