package task

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"walle-agent/internal/storage"

	cron "github.com/robfig/cron/v3"

	"go.uber.org/zap"
)

const (
	idleThreshold         = 5 * time.Minute
	idlePollInterval      = 30 * time.Second
	defaultCoalesceWindow = time.Hour
)

// Scheduler 将周期、一次性与闲时计划投递给任务管理器。
type Scheduler struct {
	manager  *Manager
	taskRepo *storage.TaskRepo
	convRepo *storage.ConversationRepo

	cron       *cron.Cron
	entries    map[string]cron.EntryID
	onceTimers map[string]*time.Timer
	mu         sync.Mutex
	ctx        context.Context
	cancel     context.CancelFunc
	stopped    bool
	workers    sync.WaitGroup
	stopOnce   sync.Once
}

// NewScheduler 创建计划登记表，启动时从数据库恢复回调。
func NewScheduler(manager *Manager, taskRepo *storage.TaskRepo, convRepo *storage.ConversationRepo) *Scheduler {
	return &Scheduler{
		manager:    manager,
		taskRepo:   taskRepo,
		convRepo:   convRepo,
		cron:       cron.New(),
		entries:    make(map[string]cron.EntryID),
		onceTimers: make(map[string]*time.Timer),
	}
}

// Start 恢复生效的周期计划、尚未触发的一次性计划及闲时巡检。
func (s *Scheduler) Start(ctx context.Context) error {
	var invalid []string
	defer func() {
		for _, id := range invalid {
			s.manager.logger.Warn("scheduler.invalid_cron", zap.String("task_id", id))
		}
	}()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped || s.ctx != nil {
		return fmt.Errorf("任务调度器已启动")
	}
	if err := s.taskRepo.RecoverInterrupted(ctx); err != nil {
		return err
	}
	plans, err := s.taskRepo.ListScheduled(ctx)
	if err != nil {
		return fmt.Errorf("load schedules: %w", err)
	}

	s.ctx, s.cancel = context.WithCancel(ctx)
	now := time.Now()
	for _, plan := range plans {
		switch plan.Type {
		case storage.TaskCron:
			schedule, err := cron.ParseStandard(plan.ScheduleCron)
			if err != nil {
				invalid = append(invalid, plan.ID)
				continue
			}
			s.registerCron(plan.ID, schedule)
		case storage.TaskOnce:
			if plan.NextRunAt != nil && !plan.NextRunAt.Before(now.Add(-defaultCoalesceWindow)) {
				s.registerOnce(plan.ID, time.Until(*plan.NextRunAt))
			}
		}
	}

	s.cron.Start()
	s.workers.Add(1)
	go func() {
		defer s.workers.Done()
		s.idleLoop(s.ctx)
	}()
	return nil
}

// Stop 停止接收新回调并取消已启动的调度任务，保留仍生效的周期计划。
func (s *Scheduler) Stop() {
	s.stopOnce.Do(func() {
		s.mu.Lock()
		s.stopped = true
		if s.cancel != nil {
			s.cancel()
		}
		for _, timer := range s.onceTimers {
			timer.Stop()
		}
		clear(s.onceTimers)
		s.mu.Unlock()
		<-s.cron.Stop().Done()
		s.workers.Wait()
	})
}

// AddCronTask 创建与最近一次执行状态独立的周期计划。
func (s *Scheduler) AddCronTask(ctx context.Context, conversationID, prompt, cronExpr, presetID string) (*storage.Task, error) {
	schedule, err := cron.ParseStandard(cronExpr)
	if err != nil {
		return nil, fmt.Errorf("cron 表达式无效: %w", err)
	}
	next := schedule.Next(time.Now()).UTC()
	plan := &storage.Task{
		Type:           storage.TaskCron,
		ConversationID: conversationID,
		PresetID:       presetID,
		Prompt:         prompt,
		ScheduleCron:   cronExpr,
		NextRunAt:      &next,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.createPlan(ctx, plan); err != nil {
		return nil, err
	}
	s.registerCron(plan.ID, schedule)
	return plan, nil
}

// AddOnceTask 根据指定时间登记一次运行，过期立即触发。
func (s *Scheduler) AddOnceTask(ctx context.Context, conversationID, prompt string, runAt time.Time, presetID string) (*storage.Task, error) {
	runAt = runAt.UTC()
	plan := &storage.Task{
		Type:           storage.TaskOnce,
		ConversationID: conversationID,
		PresetID:       presetID,
		Prompt:         prompt,
		NextRunAt:      &runAt,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.createPlan(ctx, plan); err != nil {
		return nil, err
	}
	s.registerOnce(plan.ID, time.Until(runAt))
	return plan, nil
}

// AddIdleTask 只在系统空闲达到阈值时投递一次任务。
func (s *Scheduler) AddIdleTask(ctx context.Context, conversationID, prompt, presetID string) (*storage.Task, error) {
	plan := &storage.Task{
		Type:           storage.TaskIdle,
		ConversationID: conversationID,
		PresetID:       presetID,
		Prompt:         prompt,
		IdleOnly:       true,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.createPlan(ctx, plan); err != nil {
		return nil, err
	}
	return plan, nil
}

func (s *Scheduler) createPlan(ctx context.Context, plan *storage.Task) error {
	if s.ctx == nil || s.ctx.Err() != nil {
		return fmt.Errorf("任务调度器未运行")
	}
	if strings.TrimSpace(plan.Prompt) == "" {
		return fmt.Errorf("任务提示词不能为空")
	}
	if _, err := s.convRepo.Get(ctx, plan.ConversationID); err != nil {
		return fmt.Errorf("读取任务目标对话: %w", err)
	}
	return s.taskRepo.Create(ctx, plan)
}

func (s *Scheduler) registerCron(id string, schedule cron.Schedule) {
	s.entries[id] = s.cron.Schedule(schedule, cron.FuncJob(func() {
		s.fire(id, schedule)
	}))
}

func (s *Scheduler) registerOnce(id string, delay time.Duration) {
	s.onceTimers[id] = time.AfterFunc(delay, func() {
		s.mu.Lock()
		delete(s.onceTimers, id)
		s.mu.Unlock()
		s.fire(id, nil)
	})
}

// Remove 注销已取消或删除的计划；数据库认领仍会校验已派发的回调。
func (s *Scheduler) Remove(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry, ok := s.entries[id]; ok {
		s.cron.Remove(entry)
		delete(s.entries, id)
	}
	if timer, ok := s.onceTimers[id]; ok {
		timer.Stop()
		delete(s.onceTimers, id)
	}
}

func (s *Scheduler) idleLoop(ctx context.Context) {
	ticker := time.NewTicker(idlePollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if IdleDuration() < idleThreshold {
				continue
			}
			tasks, err := s.taskRepo.List(ctx, storage.TaskIdle)
			if err != nil {
				s.manager.logger.Warn("scheduler.idle_list_failed", zap.String("error_type", fmt.Sprintf("%T", err)))
				continue
			}
			for _, plan := range tasks {
				if plan.Status == storage.TaskPending {
					s.fire(plan.ID, nil)
					break // 每次巡检只触发一个，避免堆积。
				}
			}
		}
	}
}

func (s *Scheduler) fire(id string, schedule cron.Schedule) {
	s.mu.Lock()
	ctx := s.ctx
	if ctx == nil || ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	s.workers.Add(1)
	s.mu.Unlock()
	defer s.workers.Done()

	trigger := &scheduleTrigger{at: time.Now()}
	if schedule != nil {
		upcoming := schedule.Next(trigger.at).UTC()
		trigger.next = &upcoming
	}
	s.manager.runTask(ctx, id, "", trigger)
}
