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
	stopping       bool
}

type chatQueueWorker struct {
	conversationID string
	ctx            context.Context
	cancel         context.CancelFunc
	wake           chan struct{}
}

// NewChatQueueManager 创建并启动前台占用变化转发器；不在构造函数中自动恢复任何队列执行。
func NewChatQueueManager(deps ChatQueueManagerDeps) *ChatQueueManager {
	logger := deps.Logger
	if logger == nil {
		logger = zap.NewNop()
	}
	m := &ChatQueueManager{
		repo: deps.Repo, runRepo: deps.RunRepo, planRepo: deps.PlanRepo, goalRepo: deps.GoalRepo,
		engine: deps.Engine, dispatcher: deps.Dispatcher, lifecycle: deps.Lifecycle, bus: deps.Bus,
		logger: logger.Named("chat_queue"), workers: make(map[string]*chatQueueWorker),
		lastQueueRunID: make(map[string]string),
	}
	if m.engine != nil {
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
	return true
}

func (m *ChatQueueManager) removeWorker(w *chatQueueWorker) {
	m.mu.Lock()
	if m.workers[w.conversationID] == w {
		delete(m.workers, w.conversationID)
	}
	m.mu.Unlock()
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
	m.mu.Unlock()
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
	// 返回值依次为启动结果、worker 是否需保持存活、错误。
	snap, err := m.repo.GetSnapshot(ctx, conversationID)
	if err != nil {
		return nil, true, err
	}
	if m.isStopping() {
		return nil, false, nil
	}
	// 用户暂停时释放尚未物化的交接租约，避免停在 interrupting/starting 状态直到重启。
	if snap.Paused {
		if m.releasePendingClaims(ctx, conversationID, snap.Items) {
			m.publishSnapshotChange(ctx, conversationID, "", "")
		}
		return nil, false, nil
	}

	// 先核对上一条由本队列启动的 Run 终态；失败或非插话取消时暂停剩余队列。
	_, _, err = m.checkLastFinishedQueueRun(ctx, conversationID, snap)
	if err != nil {
		return nil, true, err
	}
	snap, err = m.repo.GetSnapshot(ctx, conversationID)
	if err != nil {
		return nil, true, err
	}
	if snap.Paused {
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

func (m *ChatQueueManager) checkLastFinishedQueueRun(ctx context.Context, conversationID string, snap *storage.ChatQueueSnapshot) (bool, bool, error) {
	m.mu.Lock()
	lastID := m.lastQueueRunID[conversationID]
	m.mu.Unlock()
	if lastID == "" || m.runRepo == nil {
		return false, false, nil
	}
	if fgID, busy := m.engine.ForegroundRunID(conversationID); busy && fgID == lastID {
		return false, false, nil
	}
	run, err := m.runRepo.Get(ctx, lastID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			m.setLastQueueRun(conversationID, "")
			return false, false, nil
		}
		return false, false, err
	}
	// 仅在该 Run 已脱离前台占用时读取终态，避免 Finish 未落库就提前判断。
	if fgID, busy := m.engine.ForegroundRunID(conversationID); busy && fgID == run.ID {
		return false, false, nil
	}
	m.setLastQueueRun(conversationID, "")
	if run.Status == storage.RunDone {
		return true, true, nil
	}
	// 插话让位导致的取消不暂停队列；用户停止已经提前写入 paused。
	for _, item := range snap.Items {
		if item.State == storage.ChatQueueItemInterrupting && item.TargetRunID == lastID {
			return true, true, nil
		}
	}
	reason := "run_failed"
	if run.Status == "cancelled" {
		reason = "user_cancelled"
	}
	paused, err := m.repo.PauseForFailure(ctx, conversationID, reason)
	if err != nil {
		return false, false, err
	}
	if !paused {
		// 队列已无剩余等待项时保留原暂停状态、不新增失败暂停，让后续单条发送照常立即执行。
		return true, true, nil
	}
	m.publishSnapshotChange(ctx, conversationID, "", reason)
	return false, true, nil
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
		m.publishSnapshotChange(ctx, conversationID, head.ID, "")
		return m.dispatchClaim(conversationID, reservation, *promoted)
	}

	// head.State == queued
	if head.Delivery == storage.ChatQueueDeliverySteer {
		activeID, busy := m.engine.ForegroundRunID(conversationID)
		if busy && activeID == head.TargetRunID {
			lease := uuid.NewString()
			claim, err := m.repo.ClaimItem(ctx, conversationID, head.ID, head.Revision, storage.ChatQueueItemInterrupting, lease)
			if err != nil {
				return nil, false, true, nil
			}
			m.publishSnapshotChange(ctx, conversationID, head.ID, "")
			cancelCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			cancelErr := m.dispatcher.CancelTarget(cancelCtx, conversationID, activeID)
			cancel()
			if cancelErr != nil {
				// stopRunLocked 先撤 grant 并发出取消，再保存撤回回执；回执落库失败时取消信号已经生效。
				m.logger.Warn("chat_queue.cancel_target_receipt_failed", zap.String("conversation_id", conversationID),
					zap.String("run_id", activeID), zap.String("error", storage.DiagnosticErrorText(cancelErr)))
			}
			_ = claim
			return nil, false, true, nil
		}
		if busy {
			inBatch, err := m.repo.HasStartedBatchRun(ctx, conversationID, head.SteerBatchID, activeID)
			if err == nil && inBatch {
				// 同批次前序插话已生成 R2：S2 等待 R2 自然结束，绝不取消 R2。
				return nil, false, true, nil
			}
			// 目标 A 已结束且槽位被无关运行占用，保护无关运行并暂停队列等待用户确认。
			if err := m.repo.BlockQueuedItem(ctx, conversationID, head.ID, "steer_target_changed"); err != nil {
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
	claim, err := m.repo.ClaimItem(ctx, conversationID, head.ID, head.Revision, storage.ChatQueueItemStarting, lease)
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
	if !input.Paused {
		// 用户显式恢复即表示已看过上一终态；对不再占用前台的旧 Run 不再重复触发迟到暂停。
		m.mu.Lock()
		if lastID := m.lastQueueRunID[input.ConversationID]; lastID != "" {
			if fgID, busy := m.engine.ForegroundRunID(input.ConversationID); !busy || fgID != lastID {
				delete(m.lastQueueRunID, input.ConversationID)
			}
		}
		m.mu.Unlock()
	}
	snap, err := m.repo.SetPaused(ctx, input)
	if err != nil {
		return nil, err
	}
	reason := ""
	if snap.Paused {
		reason = snap.PauseReason
	}
	m.publishSnapshotChange(ctx, input.ConversationID, "", reason)
	m.Wake(input.ConversationID)
	return snap, nil
}

// PauseAndCancelCurrent 实现“用户停止”：先持久暂停非空队列，再精确取消目标 Run。
func (m *ChatQueueManager) PauseAndCancelCurrent(ctx context.Context, conversationID, expectedRunID string) (*storage.ChatQueueSnapshot, string, error) {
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
	snap, err := m.repo.GetSnapshot(ctx, conversationID)
	if err != nil {
		m.logger.Warn("chat_queue.snapshot_read_failed", zap.String("conversation_id", conversationID), zap.String("error", storage.DiagnosticErrorText(err)))
		return
	}
	state := ""
	if itemID != "" {
		for _, item := range snap.Items {
			if item.ID == itemID {
				state = string(item.State)
				break
			}
		}
	}
	m.publishEvent(conversationID, snap.Revision, itemID, state, reasonCode, "", "")
}

func (m *ChatQueueManager) publishActiveSnapshotChange(ctx context.Context, conversationID, runID, messageID string) {
	snap, err := m.repo.GetSnapshot(ctx, conversationID)
	if err != nil {
		m.logger.Warn("chat_queue.snapshot_read_failed", zap.String("conversation_id", conversationID), zap.String("error", storage.DiagnosticErrorText(err)))
		return
	}
	m.publishEvent(conversationID, snap.Revision, "", "", "", runID, messageID)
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
