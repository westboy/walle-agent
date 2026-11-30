//go:build !windows

package task

import "time"

// IdleDuration 非 Windows 平台不实现闲时检测（视为永不空闲，
// idle_only 任务退化为按轮询周期检查，实际不会触发）。
// M3 设计决策 D6：闲时检测仅 Windows 落地。
func IdleDuration() time.Duration { return 0 }
