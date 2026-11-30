// Package task 中的调度器：cron 定时 / 系统闲时 / 一次性任务。
// 触发后统一经 Manager 以后台任务方式执行。
package task

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	"walle-agent/internal/storage"

	cron "github.com/robfig/cron/v3"
)

// 调度常量。
const (
	idleThreshold         = 5 * time.Minute  // 空闲判定阈值
	idlePollInterval      = 30 * time.Second // 闲时巡检周期
	defaultCoalesceWindow = time.Hour        // 启动补跑窗口：只补跑错过 1 小时内的
)

// Scheduler 任务调度器。
type Scheduler struct {
	manager  *Manager
	taskRepo *storage.TaskRepo
	convRepo *storage.ConversationRepo

	cron       *cron.Cron
	entries    map[string]cron.EntryID // taskID → cron entry
	onceTimers map[string]*time.Timer
	stopCh     chan struct{}
	stopOnce   sync.Once
}

// NewScheduler 创建调度器。
func NewScheduler(manager *Manager, taskRepo *storage.TaskRepo, convRepo *storage.ConversationRepo) *Scheduler {
	return &Scheduler{
		manager:    manager,
		taskRepo:   taskRepo,
		convRepo:   convRepo,
		cron:       cron.New(),
		entries:    make(map[string]cron.EntryID),
		onceTimers: make(map[string]*time.Timer),
		stopCh:     make(chan struct{}),
	}
}

// Start 启动调度器：恢复未完成任务（含启动合并补跑）+ cron + 闲时巡检。
func (s *Scheduler) Start(ctx context.Context) error {
	pending, err := s.taskRepo.ListPending(ctx)
	if err != nil {
		return fmt.Errorf("load pending tasks: %w", err)
	}

	now := time.Now()
	for i := range pending {
		t := pending[i]
		switch t.Type {
		case storage.TaskCron:
			if err := s.registerCron(ctx, &t); err != nil {
				log.Printf("[scheduler] restore cron task %s failed: %v", t.ID, err)
			}
		case storage.TaskOnce:
			if t.NextRunAt != nil {
				if t.NextRunAt.Before(now.Add(-defaultCoalesceWindow)) {
					continue // 错过太久，不补跑
				}
				delay := time.Until(*t.NextRunAt)
				if delay < 0 {
					delay = 0 // 错过不久：立即补跑（coalesce）
				}
				s.registerOnce(&t, delay)
			}
		case storage.TaskIdle:
			// 闲时任务由巡检循环处理，无需注册
		}
	}
	log.Printf("[scheduler] restored %d pending tasks", len(pending))

	s.cron.Start()
	go s.idleLoop(ctx)
	return nil
}

// Stop 停止调度器（幂等）。
func (s *Scheduler) Stop() {
	s.stopOnce.Do(func() {
		close(s.stopCh)
		s.cron.Stop()
		for _, timer := range s.onceTimers {
			timer.Stop()
		}
	})
}

// AddCronTask 创建 cron 定时任务。
func (s *Scheduler) AddCronTask(ctx context.Context, conversationID, prompt, cronExpr, presetID string) (*storage.Task, error) {
	if _, err := cron.ParseStandard(cronExpr); err != nil {
		return nil, fmt.Errorf("cron 表达式无效: %w", err)
	}
	t := &storage.Task{
		Type:           storage.TaskCron,
		Status:         storage.TaskPending,
		ConversationID: conversationID,
		PresetID:       presetID,
		Prompt:         prompt,
		ScheduleCron:   cronExpr,
	}
	if err := s.taskRepo.Create(ctx, t); err != nil {
		return nil, err
	}
	if err := s.registerCron(ctx, t); err != nil {
		return nil, err
	}
	return t, nil
}

// AddOnceTask 创建一次性任务（runAt 触发，过期立即触发）。
func (s *Scheduler) AddOnceTask(ctx context.Context, conversationID, prompt string, runAt time.Time, presetID string) (*storage.Task, error) {
	t := &storage.Task{
		Type:           storage.TaskOnce,
		Status:         storage.TaskPending,
		ConversationID: conversationID,
		PresetID:       presetID,
		Prompt:         prompt,
		NextRunAt:      &runAt,
	}
	if err := s.taskRepo.Create(ctx, t); err != nil {
		return nil, err
	}
	delay := time.Until(runAt)
	if delay < 0 {
		delay = 0
	}
	s.registerOnce(t, delay)
	return t, nil
}

// AddIdleTask 创建闲时任务（系统空闲 ≥5 分钟时执行一次）。
func (s *Scheduler) AddIdleTask(ctx context.Context, conversationID, prompt, presetID string) (*storage.Task, error) {
	t := &storage.Task{
		Type:           storage.TaskIdle,
		Status:         storage.TaskPending,
		ConversationID: conversationID,
		PresetID:       presetID,
		Prompt:         prompt,
		IdleOnly:       true,
	}
	if err := s.taskRepo.Create(ctx, t); err != nil {
		return nil, err
	}
	return t, nil
}

// registerCron 注册 cron 条目。
func (s *Scheduler) registerCron(ctx context.Context, t *storage.Task) error {
	entryID, err := s.cron.AddFunc(t.ScheduleCron, func() {
		s.fire(t)
	})
	if err != nil {
		return err
	}
	s.entries[t.ID] = entryID
	return nil
}

// registerOnce 注册一次性定时器。
func (s *Scheduler) registerOnce(t *storage.Task, delay time.Duration) {
	timer := time.AfterFunc(delay, func() {
		s.fire(t)
		s.taskRepo.UpdateStatus(context.Background(), t.ID, storage.TaskDone, "")
		delete(s.onceTimers, t.ID)
	})
	s.onceTimers[t.ID] = timer
}

// idleLoop 闲时巡检：空闲超阈值时触发一个待执行的 idle 任务。
func (s *Scheduler) idleLoop(ctx context.Context) {
	ticker := time.NewTicker(idlePollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.stopCh:
			return
		case <-ticker.C:
			if IdleDuration() < idleThreshold {
				continue
			}
			tasks, err := s.taskRepo.List(ctx, storage.TaskIdle)
			if err != nil {
				continue
			}
			for i := range tasks {
				t := tasks[i]
				if t.Status != storage.TaskPending {
					continue
				}
				s.fire(&t)
				break // 每次巡检只触发一个，避免堆积
			}
		}
	}
}

// fire 触发任务执行（经 Manager 以后台任务方式运行，复用同一任务记录）。
func (s *Scheduler) fire(task *storage.Task) {
	log.Printf("[scheduler] firing task %s (%s)", task.ID, task.Type)
	s.manager.RunTask(task)
}
