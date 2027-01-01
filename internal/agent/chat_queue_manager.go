package agent

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/lifecycle"
	"walle-agent/internal/storage"
)

// ChatQueueDispatcher 由 services 注入，实现普通 Run、完全访问会话授权与内部让位取消；agent 不反向依赖 services。
type ChatQueueDispatcher interface {
	// Dispatch 在持有前台预留且队项处于 starting 租约下准备并启动 Run；成功后由 Engine 负责释放预留。
	Dispatch(ctx context.Context, reservation *ForegroundReservation, claim storage.ChatQueueClaim) (*storage.ChatQueueDispatchResult, error)
	// ValidateSteer 在取消目标 Run 前做只读准入预检，不创建消息、Run、授权或附件交付。
	ValidateSteer(ctx context.Context, conversationID string, item storage.ChatQueueItem) error
	// CancelTarget 只精确结束指定 Run，不修改队列暂停状态；目标已结束或不存在时幂等返回。
	CancelTarget(ctx context.Context, conversationID, runID string) error
}

// ChatQueueManagerDeps 是输入队列调度器的依赖集合。
type ChatQueueManagerDeps struct {
	Repo       *storage.ChatInputQueueRepo
	RunRepo    *storage.RunRepo
	PlanRepo   *storage.PlanRepo
	GoalRepo   *storage.GoalRepo
	Engine     *Engine
	Dispatcher ChatQueueDispatcher
	Lifecycle  *lifecycle.Manager
	Bus        *eventbus.Bus
	Logger     *zap.Logger
}

// ChatQueueManager 按会话串行调度持久化用户输入；模型执行在 Run goroutine 中进行，worker 只负责准入与交接。
type ChatQueueManager struct {
	repo       *storage.ChatInputQueueRepo
	runRepo    *storage.RunRepo
	planRepo   *storage.PlanRepo
	goalRepo   *storage.GoalRepo
	engine     *Engine
	dispatcher ChatQueueDispatcher
	lifecycle  *lifecycle.Manager
	bus        *eventbus.Bus
	logger     *zap.Logger

	mu             sync.Mutex
	workers        map[string]*chatQueueWorker
	lastQueueRunID map[string]string
	advanceGen     map[string]uint64
	advancing      map[string]uint64
	advancePending map[string]bool
	reconcileBlock map[string]chatQueueReconcileTarget
	pauseEpoch     map[string]uint64
	interruptTimer map[chatQueueInterruptKey]chatQueueTimer
	interruptLimit time.Duration
	newTimer       func(time.Duration, func()) chatQueueTimer
	stopping       bool
}

type chatQueueWorker struct {
	conversationID string
	ctx            context.Context
	cancel         context.CancelFunc
	wake           chan struct{}
}

type chatQueueTimer interface {
	Stop() bool
}

type chatQueueInterruptKey struct {
	conversationID string
	itemID         string
	leaseToken     string
}

type chatQueueReconcileTarget struct {
	itemID string
	runID  string
}

// NewChatQueueManager 创建并启动前台占用变化转发器；不在构造函数中自动恢复任何队列执行。
func NewChatQueueManager(deps ChatQueueManagerDeps) *ChatQueueManager {
	return newChatQueueManager(deps, true)
}

func newChatQueueManager(deps ChatQueueManagerDeps, startPump bool) *ChatQueueManager {
	logger := deps.Logger
	if logger == nil {
		logger = zap.NewNop()
	}
	m := &ChatQueueManager{
		repo: deps.Repo, runRepo: deps.RunRepo, planRepo: deps.PlanRepo, goalRepo: deps.GoalRepo,
		engine: deps.Engine, dispatcher: deps.Dispatcher, lifecycle: deps.Lifecycle, bus: deps.Bus,
		logger: logger.Named("chat_queue"), workers: make(map[string]*chatQueueWorker),
		lastQueueRunID: make(map[string]string), advanceGen: make(map[string]uint64),
		advancing: make(map[string]uint64), advancePending: make(map[string]bool), reconcileBlock: make(map[string]chatQueueReconcileTarget),
		pauseEpoch:     make(map[string]uint64),
		interruptTimer: make(map[chatQueueInterruptKey]chatQueueTimer), interruptLimit: 15 * time.Second,
		newTimer: func(d time.Duration, f func()) chatQueueTimer { return time.AfterFunc(d, f) },
	}
	if startPump && m.engine != nil {
		m.startForegroundPump()
	}
	return m
}

func (m *ChatQueueManager) startForegroundPump() {
	ch, unsubscribe := m.engine.SubscribeForeground(64)
	ctx := context.Background()
	var op *lifecycle.Operation
	if m.lifecycle != nil {
		created, err := m.lifecycle.Begin(ctx)
		if err != nil {
			unsubscribe()
			return
		}
		op = created
		ctx = op.Context
	}
	go func() {
		if op != nil {
			defer op.Done()
		}
		defer unsubscribe()
		for {
			select {
			case <-ctx.Done():
				return
			case change, ok := <-ch:
				if !ok {
					return
				}
				m.Wake(change.ConversationID)
			}
		}
	}()
}

// Wake 唤醒或惰性启动某会话的调度 worker。
func (m *ChatQueueManager) Wake(conversationID string) {
	if conversationID == "" || m.repo == nil {
		return
	}
	m.mu.Lock()
	if m.stopping {
		m.mu.Unlock()
		return
	}
	if w := m.workers[conversationID]; w != nil {
		select {
		case w.wake <- struct{}{}:
		default:
		}
		m.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	w := &chatQueueWorker{conversationID: conversationID, ctx: ctx, cancel: cancel, wake: make(chan struct{}, 1)}
	m.workers[conversationID] = w
	m.mu.Unlock()

	go m.workerLoop(w)
}

func (m *ChatQueueManager) workerLoop(w *chatQueueWorker) {
	defer w.cancel()
	var op *lifecycle.Operation
	ctx := w.ctx
	if m.lifecycle != nil {
		created, err := m.lifecycle.Begin(ctx)
		if err != nil {
			m.removeWorker(w)
			return
		}
		op = created
		ctx = op.Context
	}
	defer func() {
		if op != nil {
			op.Done()
		}
		m.removeWorker(w)
	}()

	for {
		if ctx.Err() != nil {
			return
		}
		_, keepAlive, err := m.runStep(ctx, w.conversationID)
		if err != nil {
			m.logger.Warn("chat_queue.step_failed", zap.String("conversation_id", w.conversationID), zap.String("error", storage.DiagnosticErrorText(err)))
		}
		if !keepAlive && m.tryExitWorker(w) {
			return
		}
		timer := time.NewTimer(2 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-w.wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// tryExitWorker 与 Wake 在同一互斥锁下交接，避免退出窗口丢失最后一次唤醒。
func (m *ChatQueueManager) tryExitWorker(w *chatQueueWorker) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.workers[w.conversationID] != w {
		return true
	}
	if len(w.wake) > 0 || m.stopping {
		return false
	}
	delete(m.workers, w.conversationID)
	m.pruneConversationStateLocked(w.conversationID)
	return true
}

func (m *ChatQueueManager) removeWorker(w *chatQueueWorker) {
	m.mu.Lock()
	if m.workers[w.conversationID] == w {
		delete(m.workers, w.conversationID)
		m.pruneConversationStateLocked(w.conversationID)
	}
	m.mu.Unlock()
}

func (m *ChatQueueManager) pruneConversationStateLocked(conversationID string) {
	if _, active := m.advancing[conversationID]; active {
		return
	}
	delete(m.advanceGen, conversationID)
	delete(m.pauseEpoch, conversationID)
}

func (m *ChatQueueManager) isStopping() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stopping || m.repo == nil || m.dispatcher == nil || m.engine == nil
}

// BeginStop 拒绝新的队列认领并取消全部 worker；在途 Run 由 Engine 与 lifecycle 继续收尾。
func (m *ChatQueueManager) BeginStop(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	m.stopping = true
	workers := make([]*chatQueueWorker, 0, len(m.workers))
	for _, w := range m.workers {
		workers = append(workers, w)
	}
	var timers []chatQueueTimer
	for key, timer := range m.interruptTimer {
		timers = append(timers, timer)
		delete(m.interruptTimer, key)
	}
	m.mu.Unlock()
	for _, timer := range timers {
		timer.Stop()
	}
	for _, w := range workers {
		w.cancel()
	}
}

// Wait 等待当前已启动 worker 退出；停机场景配合 lifecycle.Wait 使用。
func (m *ChatQueueManager) Wait(ctx context.Context) error {
	if m.lifecycle != nil {
		return m.lifecycle.Wait(ctx)
	}
	return nil
}

// TryStart 立即尝试推进一次当前队头；忙、暂停或特殊模式占用时返回 started=false。
func (m *ChatQueueManager) TryStart(ctx context.Context, conversationID string) (*storage.ChatQueueDispatchResult, bool, error) {
	if m.isStopping() {
		return nil, false, lifecycle.ErrStopping
	}
	// 不持有会话互斥锁跨慢速 Dispatch/取消 RPC；并发互斥由 ClaimItem 数据库 CAS 租约与 Engine 前台预留保证，
	// 避免暂停、继续或删除操作被在途准备阻塞。
	result, _, err := m.advance(context.WithoutCancel(ctx), conversationID)
	if result != nil && result.RunID != "" {
		return result, true, nil
	}
	return nil, false, err
}

func (m *ChatQueueManager) runStep(ctx context.Context, conversationID string) (*storage.ChatQueueDispatchResult, bool, error) {
	if m.isStopping() || ctx.Err() != nil {
		return nil, false, nil
	}
	return m.advance(ctx, conversationID)
}

func (m *ChatQueueManager) advance(ctx context.Context, conversationID string) (*storage.ChatQueueDispatchResult, bool, error) {
	generation, ok := m.beginAdvance(conversationID)
	if !ok {
		return nil, true, nil
	}
	defer m.endAdvance(conversationID, generation)
	return m.advanceOnce(ctx, conversationID)
}

func (m *ChatQueueManager) beginAdvance(conversationID string) (uint64, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopping {
		return 0, false
	}
	if _, active := m.advancing[conversationID]; active {
		m.advancePending[conversationID] = true
		return 0, false
	}
	generation := m.advanceGen[conversationID] + 1
	m.advanceGen[conversationID] = generation
	m.advancing[conversationID] = generation
	return generation, true
}

func (m *ChatQueueManager) endAdvance(conversationID string, generation uint64) {
	m.mu.Lock()
	if m.advancing[conversationID] == generation {
		delete(m.advancing, conversationID)
	}
	pending := m.advancePending[conversationID]
	delete(m.advancePending, conversationID)
	if _, active := m.advancing[conversationID]; !active {
		delete(m.advanceGen, conversationID)
	}
	m.mu.Unlock()
	if pending {
		m.Wake(conversationID)
	}
}

func (m *ChatQueueManager) armInterruptTimeout(conversationID string, claim storage.ChatQueueClaim) {
	key := chatQueueInterruptKey{conversationID: conversationID, itemID: claim.ItemID, leaseToken: claim.LeaseToken}
	m.stopInterruptTimeout(key)
	limit := m.interruptLimit
	if limit <= 0 {
		limit = 15 * time.Second
	}
	timer := m.newTimer(limit, func() {
		m.expireInterruptTimeout(conversationID, claim.ItemID, claim.LeaseToken, claim.Item.TargetRunID)
	})
	m.mu.Lock()
	if m.stopping {
		m.mu.Unlock()
		timer.Stop()
		return
	}
	m.interruptTimer[key] = timer
	m.mu.Unlock()
}

func (m *ChatQueueManager) stopInterruptTimeout(key chatQueueInterruptKey) {
	m.mu.Lock()
	timer := m.interruptTimer[key]
	delete(m.interruptTimer, key)
	m.mu.Unlock()
	if timer != nil {
		timer.Stop()
	}
}

func (m *ChatQueueManager) stopConversationInterruptTimers(conversationID string) {
	m.mu.Lock()
	var timers []chatQueueTimer
	for key, timer := range m.interruptTimer {
		if key.conversationID == conversationID {
			timers = append(timers, timer)
			delete(m.interruptTimer, key)
		}
	}
	m.mu.Unlock()
	for _, timer := range timers {
		timer.Stop()
	}
}

func (m *ChatQueueManager) expireInterruptTimeout(conversationID, itemID, leaseToken, targetRunID string) {
	key := chatQueueInterruptKey{conversationID: conversationID, itemID: itemID, leaseToken: leaseToken}
	m.mu.Lock()
	_, current := m.interruptTimer[key]
	stopping := m.stopping
	m.mu.Unlock()
	if !current || stopping {
		return
	}
	retry := func() { m.expireInterruptTimeout(conversationID, itemID, leaseToken, targetRunID) }
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	item, err := m.repo.GetItem(ctx, conversationID, itemID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			m.stopInterruptTimeout(key)
			return
		}
		m.retryInterruptTimeout(key, retry)
		return
	}
	if item.LeaseToken != leaseToken || item.State != storage.ChatQueueItemInterrupting || item.TargetRunID != targetRunID {
		m.stopInterruptTimeout(key)
		return
	}
	activeID, busy := m.engine.ForegroundRunID(conversationID)
	if !busy || activeID != targetRunID {
		m.stopInterruptTimeout(key)
		m.Wake(conversationID)
		return
	}
	blocked, err := m.repo.BlockInterruptingClaim(ctx, conversationID, itemID, leaseToken, targetRunID, "steer_target_timeout")
	if err != nil {
		m.logger.Warn("chat_queue.interrupt_timeout_failed", zap.String("conversation_id", conversationID),
			zap.String("item_id", itemID), zap.String("error", storage.DiagnosticErrorText(err)))
		m.retryInterruptTimeout(key, retry)
		return
	}
	m.stopInterruptTimeout(key)
	if blocked {
		m.publishSnapshotChange(ctx, conversationID, itemID, "steer_target_timeout")
	} else {
		m.Wake(conversationID)
	}
}

func (m *ChatQueueManager) retryInterruptTimeout(key chatQueueInterruptKey, callback func()) {
	m.mu.Lock()
	if m.stopping {
		delete(m.interruptTimer, key)
		m.mu.Unlock()
		return
	}
	if _, current := m.interruptTimer[key]; !current {
		m.mu.Unlock()
		return
	}
	m.interruptTimer[key] = m.newTimer(time.Second, callback)
	m.mu.Unlock()
}

func (m *ChatQueueManager) pauseEpochFor(conversationID string) uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pauseEpoch[conversationID]
}

func (m *ChatQueueManager) bumpPauseEpoch(conversationID string) {
	m.mu.Lock()
	m.pauseEpoch[conversationID]++
	m.mu.Unlock()
}

func (m *ChatQueueManager) commitSteerCancel(conversationID string, expectedEpoch uint64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pauseEpoch[conversationID] == expectedEpoch && !m.stopping
}

func (m *ChatQueueManager) setReconcileBlock(conversationID string, target chatQueueReconcileTarget) {
	m.mu.Lock()
	if target.itemID != "" || target.runID != "" {
		m.reconcileBlock[conversationID] = target
	} else {
		delete(m.reconcileBlock, conversationID)
	}
	m.mu.Unlock()
}

func (m *ChatQueueManager) reconcileTarget(conversationID string) (chatQueueReconcileTarget, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	target, ok := m.reconcileBlock[conversationID]
	return target, ok
}

func (m *ChatQueueManager) isReconcileBlocked(conversationID string) bool {
	_, blocked := m.reconcileTarget(conversationID)
	return blocked
}

func (m *ChatQueueManager) reconcileLatestStarted(ctx context.Context, conversationID string) (bool, error) {
	if m.repo == nil || m.runRepo == nil {
		return true, errors.New("chat queue reconciliation is not configured")
	}
	target, hasTarget := m.reconcileTarget(conversationID)
	var item *storage.ChatQueueItem
	var err error
	if hasTarget && target.itemID != "" {
		item, err = m.repo.GetItem(ctx, conversationID, target.itemID)
	} else {
		item, err = m.repo.LatestStartedItem(ctx, conversationID)
	}
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			m.setReconcileBlock(conversationID, chatQueueReconcileTarget{})
			return false, nil
		}
		return true, err
	}
	if hasTarget && target.runID != "" && item.RunID != target.runID {
		return true, storage.ErrQueueState
	}
	if item.RunID == "" {
		return true, nil
	}
	run, err := m.runRepo.Get(ctx, item.RunID)
	if err != nil {
		return true, err
	}
	if run.ConversationID != conversationID {
		return true, storage.ErrQueueState
	}
	if run.Status == storage.RunRunning {
		if foregroundID, busy := m.engine.ForegroundRunID(conversationID); busy && foregroundID == run.ID {
			m.setReconcileBlock(conversationID, chatQueueReconcileTarget{})
			return false, nil
		}
		return true, nil
	}
	reason := "run_failed"
	if run.Status == storage.RunCancelled {
		reason = "user_cancelled"
	}
	paused, err := m.repo.PauseAfterStartedFailure(ctx, conversationID, item.ID, run.ID, reason)
	if err != nil {
		return true, err
	}
	m.setReconcileBlock(conversationID, chatQueueReconcileTarget{})
	if paused {
		m.publishSnapshotChange(ctx, conversationID, "", reason)
	}
	return false, nil
}

func (m *ChatQueueManager) advanceOnce(ctx context.Context, conversationID string) (*storage.ChatQueueDispatchResult, bool, error) {
	// 返回值依次为启动结果、worker 是否需保持存活、错误。
	snap, err := m.repo.GetSnapshot(ctx, conversationID)
	if err != nil {
		return nil, true, err
	}
	if m.isStopping() {
		return nil, false, nil
	}
	if m.isReconcileBlocked(conversationID) || snap.Paused && snap.PauseReason == "restart" {
		blocked, reconcileErr := m.reconcileLatestStarted(ctx, conversationID)
		if reconcileErr != nil {
			return nil, true, reconcileErr
		}
		if blocked {
			return nil, true, nil
		}
		snap, err = m.repo.GetSnapshot(ctx, conversationID)
		if err != nil {
			return nil, true, err
		}
	}
	// 用户暂停时释放尚未物化的交接租约，避免停在 interrupting/starting 状态直到重启。
	if snap.Paused {
		m.stopConversationInterruptTimers(conversationID)
		if m.releasePendingClaims(ctx, conversationID, snap.Items) {
			m.publishSnapshotChange(ctx, conversationID, "", "")
		}
		return nil, false, nil
	}

	// 先核对上一条由本队列启动的 Run 终态；失败或非插话取消时暂停剩余队列。
	paused, err := m.checkLastFinishedQueueRun(ctx, conversationID, snap)
	if err != nil {
		return nil, true, err
	}
	if paused {
		return nil, false, nil
	}
	if len(snap.Items) == 0 {
		return nil, false, nil
	}
	activeSpecial, err := m.specialModeActive(ctx, conversationID)
	if err != nil {
		return nil, true, err
	}
	if activeSpecial {
		return nil, true, nil
	}
	result, _, keepAlive, err := m.advanceSteps(ctx, conversationID, snap)
	return result, keepAlive, err
}

func (m *ChatQueueManager) releasePendingClaims(ctx context.Context, conversationID string, items []storage.ChatQueueItem) bool {
	released := false
	cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, item := range items {
		if item.LeaseToken == "" || item.State != storage.ChatQueueItemInterrupting && item.State != storage.ChatQueueItemStarting {
			continue
		}
		if err := m.repo.ReleaseClaim(cleanupCtx, conversationID, item.ID, item.LeaseToken, false, ""); err == nil {
			released = true
		}
	}
	return released
}

func (m *ChatQueueManager) checkLastFinishedQueueRun(ctx context.Context, conversationID string, snap *storage.ChatQueueSnapshot) (bool, error) {
	m.mu.Lock()
	lastID := m.lastQueueRunID[conversationID]
	m.mu.Unlock()
	if lastID == "" || m.runRepo == nil {
		return false, nil
	}
	if fgID, busy := m.engine.ForegroundRunID(conversationID); busy && fgID == lastID {
		return false, nil
	}
	run, err := m.runRepo.Get(ctx, lastID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			m.setLastQueueRun(conversationID, "")
			return false, nil
		}
		return false, err
	}
	// 仅在该 Run 已脱离前台占用时读取终态，避免 Finish 未落库就提前判断。
	if fgID, busy := m.engine.ForegroundRunID(conversationID); busy && fgID == run.ID {
		return false, nil
	}
	m.setLastQueueRun(conversationID, "")
	if run.Status == storage.RunDone {
		return false, nil
	}
	// 插话让位导致的取消不暂停队列；用户停止已经提前写入 paused。
	for _, item := range snap.Items {
		if item.State == storage.ChatQueueItemInterrupting && item.TargetRunID == lastID {
			return false, nil
		}
	}
	reason := "run_failed"
	if run.Status == storage.RunCancelled {
		reason = "user_cancelled"
	}
	paused, err := m.repo.PauseForFailure(ctx, conversationID, reason)
	if err != nil {
		return false, err
	}
	if paused {
		m.publishSnapshotChange(ctx, conversationID, "", reason)
	}
	return paused, nil
}

func (m *ChatQueueManager) setLastQueueRun(conversationID, runID string) {
	m.mu.Lock()
	if runID == "" {
		delete(m.lastQueueRunID, conversationID)
	} else {
		m.lastQueueRunID[conversationID] = runID
	}
	m.mu.Unlock()
}

func (m *ChatQueueManager) specialModeActive(ctx context.Context, conversationID string) (bool, error) {
	if m.planRepo != nil {
		plan, err := m.planRepo.GetActiveByConversation(ctx, conversationID)
		if err == nil && plan != nil {
			return true, nil
		}
		if err != nil && !errors.Is(err, storage.ErrNotFound) {
			return false, err
		}
	}
	if m.goalRepo != nil {
		goals, err := m.goalRepo.ListByConversation(ctx, conversationID)
		if err != nil {
			return false, err
		}
		for _, goal := range goals {
			if goal.Status == storage.GoalActive {
				return true, nil
			}
		}
	}
	return false, nil
}

func (m *ChatQueueManager) advanceSteps(ctx context.Context, conversationID string, snap *storage.ChatQueueSnapshot) (*storage.ChatQueueDispatchResult, bool, bool, error) {
	head := snap.Items[0]

	if head.State == storage.ChatQueueItemBlocked {
		return nil, false, true, nil
	}
	if head.State == storage.ChatQueueItemStarting {
		// 单次 advance 内同步处理 starting；遗留状态仅在确认未占用前台时释放回 queued。
		if _, busy := m.engine.ForegroundRunID(conversationID); !busy && head.LeaseToken != "" {
			_ = m.repo.ReleaseClaim(ctx, conversationID, head.ID, head.LeaseToken, false, "")
			m.publishSnapshotChange(ctx, conversationID, head.ID, "")
			return nil, false, true, nil
		}
		return nil, false, true, nil
	}

	if head.State == storage.ChatQueueItemInterrupting {
		activeID, busy := m.engine.ForegroundRunID(conversationID)
		if busy {
			if activeID == head.TargetRunID {
				return nil, false, true, nil
			}
			inBatch, err := m.repo.HasStartedBatchRun(ctx, conversationID, head.SteerBatchID, activeID)
			if err == nil && inBatch {
				return nil, false, true, nil
			}
			_ = m.repo.ReleaseClaim(ctx, conversationID, head.ID, head.LeaseToken, true, "steer_target_changed")
			m.publishSnapshotChange(ctx, conversationID, head.ID, "steer_target_changed")
			return nil, false, true, nil
		}
		reservation, err := m.engine.ReserveForeground(context.Background(), conversationID)
		if err != nil {
			return nil, false, true, nil
		}
		promoted, err := m.repo.PromoteClaim(ctx, conversationID, head.ID, head.LeaseToken)
		if err != nil {
			m.engine.ReleaseForeground(reservation)
			return nil, false, true, nil
		}
		m.stopInterruptTimeout(chatQueueInterruptKey{conversationID: conversationID, itemID: head.ID, leaseToken: head.LeaseToken})
		m.publishSnapshotChange(ctx, conversationID, head.ID, "")
		return m.dispatchClaim(conversationID, reservation, *promoted)
	}

	// head.State == queued
	if head.Delivery == storage.ChatQueueDeliverySteer {
		activeID, busy := m.engine.ForegroundRunID(conversationID)
		if busy && activeID == head.TargetRunID {
			pauseEpoch := m.pauseEpochFor(conversationID)
			if validateErr := m.dispatcher.ValidateSteer(ctx, conversationID, head); validateErr != nil {
				var rejectErr *ChatQueueRejectError
				if errors.As(validateErr, &rejectErr) && rejectErr.ReasonCode != "" {
					if blockErr := m.repo.BlockQueuedItem(ctx, conversationID, head.ID, rejectErr.ReasonCode, snap.Revision); blockErr == nil {
						m.publishSnapshotChange(ctx, conversationID, head.ID, rejectErr.ReasonCode)
					}
				}
				return nil, false, true, nil
			}
			lease := uuid.NewString()
			claim, err := m.repo.ClaimItem(ctx, conversationID, head.ID, head.Revision, storage.ChatQueueItemInterrupting, lease, snap.Revision)
			if err != nil {
				return nil, false, true, nil
			}
			m.armInterruptTimeout(conversationID, *claim)
			m.publishSnapshotChange(ctx, conversationID, head.ID, "")
			status, statusErr := m.repo.GetQueueStatus(ctx, conversationID, head.ID)
			if statusErr != nil {
				return nil, false, true, statusErr
			}
			if status.Paused || status.LeaseToken != claim.LeaseToken || status.ItemState != storage.ChatQueueItemInterrupting {
				m.stopInterruptTimeout(chatQueueInterruptKey{conversationID: conversationID, itemID: head.ID, leaseToken: claim.LeaseToken})
				if status.LeaseToken == claim.LeaseToken {
					_ = m.repo.ReleaseClaim(ctx, conversationID, head.ID, claim.LeaseToken, false, "")
				}
				m.publishSnapshotChange(ctx, conversationID, head.ID, "")
				return nil, false, true, nil
			}
			currentActive, currentBusy := m.engine.ForegroundRunID(conversationID)
			if !currentBusy {
				return nil, false, true, nil
			}
			if currentActive != activeID {
				m.stopInterruptTimeout(chatQueueInterruptKey{conversationID: conversationID, itemID: head.ID, leaseToken: claim.LeaseToken})
				inBatch, batchErr := m.repo.HasStartedBatchRun(ctx, conversationID, head.SteerBatchID, currentActive)
				if batchErr == nil && inBatch {
					return nil, false, true, nil
				}
				_ = m.repo.ReleaseClaim(ctx, conversationID, head.ID, claim.LeaseToken, true, "steer_target_changed")
				m.publishSnapshotChange(ctx, conversationID, head.ID, "steer_target_changed")
				return nil, false, true, nil
			}
			if !m.commitSteerCancel(conversationID, pauseEpoch) {
				m.stopInterruptTimeout(chatQueueInterruptKey{conversationID: conversationID, itemID: head.ID, leaseToken: claim.LeaseToken})
				_ = m.repo.ReleaseClaim(ctx, conversationID, head.ID, claim.LeaseToken, false, "")
				m.publishSnapshotChange(ctx, conversationID, head.ID, "")
				return nil, false, true, nil
			}
			cancelCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			cancelErr := m.dispatcher.CancelTarget(cancelCtx, conversationID, activeID)
			cancel()
			if cancelErr != nil {
				// stopRunLocked 先撤 grant 并发出取消，再保存撤回回执；回执落库失败时取消信号已经生效。
				m.logger.Warn("chat_queue.cancel_target_receipt_failed", zap.String("conversation_id", conversationID),
					zap.String("run_id", activeID), zap.String("error", storage.DiagnosticErrorText(cancelErr)))
			}
			return nil, false, true, nil
		}
		if busy {
			inBatch, err := m.repo.HasStartedBatchRun(ctx, conversationID, head.SteerBatchID, activeID)
			if err == nil && inBatch {
				// 同批次前序插话已生成 R2：S2 等待 R2 自然结束，绝不取消 R2。
				return nil, false, true, nil
			}
			// 目标 A 已结束且槽位被无关运行占用，保护无关运行并暂停队列等待用户确认。
			if err := m.repo.BlockQueuedItem(ctx, conversationID, head.ID, "steer_target_changed", snap.Revision); err != nil {
				return nil, false, true, err
			}
			m.publishSnapshotChange(ctx, conversationID, head.ID, "steer_target_changed")
			return nil, false, true, nil
		}
		// 目标 A 已自然结束：无需取消，直接按顺序启动 S。
	}

	reservation, err := m.engine.ReserveForeground(context.Background(), conversationID)
	if err != nil {
		if !errors.Is(err, ErrConversationBusy) {
			m.logger.Warn("chat_queue.reserve_foreground_failed", zap.String("conversation_id", conversationID), zap.String("error", storage.DiagnosticErrorText(err)))
		}
		return nil, false, true, nil
	}
	lease := uuid.NewString()
	claim, err := m.repo.ClaimItem(ctx, conversationID, head.ID, head.Revision, storage.ChatQueueItemStarting, lease, snap.Revision)
	if err != nil {
		m.engine.ReleaseForeground(reservation)
		if !errors.Is(err, storage.ErrQueueState) {
			m.logger.Warn("chat_queue.claim_failed", zap.String("conversation_id", conversationID), zap.String("item_id", head.ID), zap.String("error", storage.DiagnosticErrorText(err)))
		}
		return nil, false, true, nil
	}
	m.publishSnapshotChange(ctx, conversationID, head.ID, "")
	return m.dispatchClaim(conversationID, reservation, *claim)
}

func (m *ChatQueueManager) dispatchClaim(conversationID string, reservation *ForegroundReservation, claim storage.ChatQueueClaim) (*storage.ChatQueueDispatchResult, bool, bool, error) {
	result, err := m.dispatcher.Dispatch(reservation.Context(), reservation, claim)
	if err == nil && result != nil {
		fresh, freshErr := m.repo.GetItem(reservation.Context(), conversationID, claim.ItemID)
		if freshErr != nil {
			m.setReconcileBlock(conversationID, chatQueueReconcileTarget{itemID: claim.ItemID, runID: result.RunID})
			m.engine.ReleaseForeground(reservation)
			return nil, false, true, freshErr
		}
		if fresh.State != storage.ChatQueueItemStarted || fresh.RunID != result.RunID {
			m.engine.ReleaseForeground(reservation)
			if fresh.LeaseToken == claim.LeaseToken && fresh.State == storage.ChatQueueItemStarting {
				cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				_ = m.repo.ReleaseClaim(cleanupCtx, conversationID, claim.ItemID, claim.LeaseToken, true, "run_prepare_failed")
				cancel()
				m.publishSnapshotChange(context.Background(), conversationID, claim.ItemID, "run_prepare_failed")
				return nil, false, true, nil
			}
			m.setReconcileBlock(conversationID, chatQueueReconcileTarget{itemID: claim.ItemID, runID: fresh.RunID})
			return nil, false, true, storage.ErrQueueState
		}
		if result.Existing {
			run, runErr := m.runRepo.Get(reservation.Context(), result.RunID)
			if runErr != nil {
				m.setReconcileBlock(conversationID, chatQueueReconcileTarget{itemID: claim.ItemID, runID: result.RunID})
				m.engine.ReleaseForeground(reservation)
				return nil, false, true, runErr
			}
			if run.Status != storage.RunRunning {
				m.engine.ReleaseForeground(reservation)
				m.publishSnapshotChange(context.Background(), conversationID, claim.ItemID, "")
				return result, true, true, nil
			}
			if foregroundID, busy := m.engine.ForegroundRunID(conversationID); !busy || foregroundID != run.ID {
				m.engine.ReleaseForeground(reservation)
				m.publishSnapshotChange(context.Background(), conversationID, claim.ItemID, "")
				return result, true, true, nil
			}
		}
		m.setLastQueueRun(conversationID, result.RunID)
		m.logger.Info("chat_queue.dispatched", zap.String("conversation_id", conversationID), zap.String("item_id", claim.ItemID), zap.String("run_id", result.RunID))
		m.publishActiveSnapshotChange(context.Background(), conversationID, result.RunID, result.AssistantMessageID)
		return result, true, true, nil
	}
	// engine.run 在未启动失败时已释放预留；再次 Release 幂等保护自定义 Dispatcher。
	m.engine.ReleaseForeground(reservation)
	cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err == nil {
		err = errors.New("chat queue dispatcher returned empty result")
	}
	fresh, freshErr := m.repo.GetItem(cleanupCtx, conversationID, claim.ItemID)
	if freshErr != nil {
		m.setReconcileBlock(conversationID, chatQueueReconcileTarget{itemID: claim.ItemID})
		m.logger.Warn("chat_queue.dispatch_result_unknown", zap.String("conversation_id", conversationID),
			zap.String("item_id", claim.ItemID), zap.String("error", storage.DiagnosticErrorText(freshErr)))
		return nil, false, true, freshErr
	}
	if fresh.State == storage.ChatQueueItemStarted && fresh.RunID != "" {
		// Prepare 已提交后失败不能退回队列重放；先核实真实终态，再仅暂停剩余等待项。
		m.setReconcileBlock(conversationID, chatQueueReconcileTarget{itemID: claim.ItemID, runID: fresh.RunID})
		blocked, reconcileErr := m.reconcileLatestStarted(cleanupCtx, conversationID)
		if reconcileErr != nil {
			m.logger.Warn("chat_queue.terminal_reconcile_failed", zap.String("conversation_id", conversationID),
				zap.String("item_id", claim.ItemID), zap.String("run_id", fresh.RunID), zap.String("error", storage.DiagnosticErrorText(reconcileErr)))
			return nil, false, true, reconcileErr
		}
		if blocked {
			return nil, false, true, nil
		}
		m.publishSnapshotChange(cleanupCtx, conversationID, claim.ItemID, "")
		return nil, false, true, nil
	}
	if fresh.LeaseToken != claim.LeaseToken || fresh.State != storage.ChatQueueItemStarting && fresh.State != storage.ChatQueueItemInterrupting {
		// 租约已变化时不得写回他人的认领；下一轮按新快照重新判断。
		return nil, false, true, nil
	}
	var retryErr *ChatQueueRetryError
	if errors.As(err, &retryErr) || errors.Is(err, ErrConversationBusy) {
		if releaseErr := m.repo.ReleaseClaim(cleanupCtx, conversationID, claim.ItemID, claim.LeaseToken, false, ""); releaseErr != nil {
			m.logger.Warn("chat_queue.release_claim_failed", zap.String("conversation_id", conversationID), zap.String("error", storage.DiagnosticErrorText(releaseErr)))
		}
		m.publishSnapshotChange(cleanupCtx, conversationID, claim.ItemID, retryErrReason(retryErr))
		return nil, false, true, nil
	}
	if errors.Is(err, context.Canceled) {
		_ = m.repo.ReleaseClaim(cleanupCtx, conversationID, claim.ItemID, claim.LeaseToken, false, "")
		// 非用户停止触发的上下文取消同样不能自动重放刚启动过的队头。
		_, _ = m.repo.PauseForFailure(cleanupCtx, conversationID, "user_cancelled")
		m.publishSnapshotChange(cleanupCtx, conversationID, claim.ItemID, "user_cancelled")
		return nil, false, true, nil
	}
	reasonCode := "run_prepare_failed"
	var rejectErr *ChatQueueRejectError
	if errors.As(err, &rejectErr) && rejectErr.ReasonCode != "" {
		reasonCode = rejectErr.ReasonCode
	}
	m.logger.Warn("chat_queue.dispatch_blocked", zap.String("conversation_id", conversationID),
		zap.String("item_id", claim.ItemID), zap.String("reason_code", reasonCode), zap.String("error", storage.DiagnosticErrorText(err)))
	if releaseErr := m.repo.ReleaseClaim(cleanupCtx, conversationID, claim.ItemID, claim.LeaseToken, true, reasonCode); releaseErr != nil {
		m.logger.Warn("chat_queue.block_claim_failed", zap.String("conversation_id", conversationID), zap.String("error", storage.DiagnosticErrorText(releaseErr)))
	}
	m.publishSnapshotChange(cleanupCtx, conversationID, claim.ItemID, reasonCode)
	return nil, false, true, nil
}

func retryErrReason(err *ChatQueueRetryError) string {
	if err != nil && err.ReasonCode != "" {
		return err.ReasonCode
	}
	return "busy"
}

// SetPaused 串行化队列入队后的暂停/恢复变更并发布通知。
func (m *ChatQueueManager) SetPaused(ctx context.Context, input storage.SetChatQueuePausedInput) (*storage.ChatQueueSnapshot, error) {
	if input.Paused {
		m.bumpPauseEpoch(input.ConversationID)
	}
	if !input.Paused {
		// 用户显式恢复即表示已看过上一终态；对不再占用前台的旧 Run 不再重复触发迟到暂停。
		m.mu.Lock()
		lastID := m.lastQueueRunID[input.ConversationID]
		m.mu.Unlock()
		if lastID != "" {
			if fgID, busy := m.engine.ForegroundRunID(input.ConversationID); !busy || fgID != lastID {
				m.mu.Lock()
				if m.lastQueueRunID[input.ConversationID] == lastID {
					delete(m.lastQueueRunID, input.ConversationID)
				}
				m.mu.Unlock()
			}
		}
	}
	snap, err := m.repo.SetPaused(ctx, input)
	if err != nil {
		return nil, err
	}
	if snap.Changed {
		reason := ""
		if snap.Paused {
			reason = snap.PauseReason
		}
		m.publishSnapshotChange(ctx, input.ConversationID, "", reason)
	}
	m.Wake(input.ConversationID)
	return snap, nil
}

// PauseAndCancelCurrent 实现“用户停止”：先持久暂停非空队列，再精确取消目标 Run。
func (m *ChatQueueManager) PauseAndCancelCurrent(ctx context.Context, conversationID, expectedRunID string) (*storage.ChatQueueSnapshot, string, error) {
	m.bumpPauseEpoch(conversationID)
	snap, err := m.repo.PauseIfWaiting(ctx, conversationID, "user_cancelled")
	if err != nil {
		return nil, "", err
	}
	m.setLastQueueRun(conversationID, "")
	activeID, busy := m.engine.ForegroundRunID(conversationID)
	if expectedRunID != "" && busy && activeID != expectedRunID {
		m.publishSnapshotChange(ctx, conversationID, "", "user_cancelled")
		return snap, "steer_target_changed", nil
	}
	target := expectedRunID
	if target == "" {
		target = activeID
	}
	if target != "" {
		cancelCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		cancelErr := m.dispatcher.CancelTarget(cancelCtx, conversationID, target)
		cancel()
		if cancelErr != nil {
			m.logger.Warn("chat_queue.user_stop_receipt_failed", zap.String("conversation_id", conversationID), zap.String("error", storage.DiagnosticErrorText(cancelErr)))
		}
	}
	m.publishSnapshotChange(ctx, conversationID, "", snap.PauseReason)
	return snap, "", nil
}

// PublishSnapshotChange 供 Service 在队列 CRUD 提交后发布纯通知并唤醒 worker。
func (m *ChatQueueManager) PublishSnapshotChange(ctx context.Context, conversationID, itemID, reasonCode string) {
	m.publishSnapshotChange(ctx, conversationID, itemID, reasonCode)
	m.Wake(conversationID)
}

func (m *ChatQueueManager) publishSnapshotChange(ctx context.Context, conversationID, itemID, reasonCode string) {
	status, err := m.repo.GetQueueStatus(ctx, conversationID, itemID)
	if err != nil {
		m.logger.Warn("chat_queue.snapshot_read_failed", zap.String("conversation_id", conversationID), zap.String("error", storage.DiagnosticErrorText(err)))
		return
	}
	m.publishEvent(conversationID, status.Revision, itemID, string(status.ItemState), reasonCode, "", "")
}

func (m *ChatQueueManager) publishActiveSnapshotChange(ctx context.Context, conversationID, runID, messageID string) {
	status, err := m.repo.GetQueueStatus(ctx, conversationID, "")
	if err != nil {
		m.logger.Warn("chat_queue.snapshot_read_failed", zap.String("conversation_id", conversationID), zap.String("error", storage.DiagnosticErrorText(err)))
		return
	}
	m.publishEvent(conversationID, status.Revision, "", "", "", runID, messageID)
}

func (m *ChatQueueManager) publishEvent(conversationID string, revision int64, itemID, state, reasonCode, activeRunID, activeMsgID string) {
	if m.bus == nil {
		return
	}
	m.bus.Publish("chat:event", events.StreamEvent{
		ConversationID: conversationID, RunID: activeRunID, MessageID: activeMsgID,
		Type: events.EventChatQueueChanged, Timestamp: time.Now().UnixMilli(), OmitDiagnostics: true,
		Payload: events.ChatQueueChangedPayload{
			Revision: revision, ItemID: itemID, State: state, ReasonCode: reasonCode,
			ActiveRunID: activeRunID, ActiveMessageID: activeMsgID,
		},
	})
}
