import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { RunReconciler, type RunReconcileRequest } from './runReconciler'

function request(): RunReconcileRequest {
  return { conversationId: 'c', runId: 'r', messageId: 'm', token: {} }
}

describe('Run 对账控制器', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => vi.useRealTimers())

  it('按 2/4/8/15/30 秒退避，耗尽后转 60 秒低频对账', async () => {
    let active = true
    const reconcile = vi.fn().mockResolvedValue(false)
    const onExhausted = vi.fn()
    const controller = new RunReconciler({ isActive: () => active, reconcile, onExhausted })
    controller.start(request())
    await vi.advanceTimersByTimeAsync(1_999)
    expect(reconcile).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(1)
    expect(reconcile).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(147_000)
    expect(reconcile).toHaveBeenCalledTimes(8)
    expect(controller.activeCount).toBe(1)
    expect(onExhausted).toHaveBeenCalledOnce()
    await vi.advanceTimersByTimeAsync(59_999)
    expect(reconcile).toHaveBeenCalledTimes(8)
    await vi.advanceTimersByTimeAsync(1)
    expect(reconcile).toHaveBeenCalledTimes(9)
    expect(onExhausted).toHaveBeenCalledOnce()
    reconcile.mockResolvedValue(true)
    await vi.advanceTimersByTimeAsync(60_000)
    expect(controller.activeCount).toBe(0)
    active = false
  })

  it('确认终态后立即取消后续轮询', async () => {
    const reconcile = vi.fn().mockResolvedValue(true)
    const controller = new RunReconciler({ isActive: () => true, reconcile })
    controller.start(request())
    await vi.advanceTimersByTimeAsync(2_000)
    expect(controller.activeCount).toBe(0)
    await vi.advanceTimersByTimeAsync(60_000)
    expect(reconcile).toHaveBeenCalledOnce()
  })

  it('页面隐藏时不发请求，恢复可见后继续同一任务', async () => {
    const reconcile = vi.fn().mockResolvedValue(false)
    const controller = new RunReconciler({ isActive: () => true, reconcile })
    controller.start(request())
    controller.setVisible(false)
    await vi.advanceTimersByTimeAsync(60_000)
    expect(reconcile).not.toHaveBeenCalled()
    controller.setVisible(true)
    await vi.advanceTimersByTimeAsync(0)
    expect(reconcile).toHaveBeenCalledOnce()
    controller.cancelAll()
  })

  it('同一会话重复启动只保留最新任务', async () => {
    const reconcile = vi.fn().mockResolvedValue(false)
    const controller = new RunReconciler({ isActive: () => true, reconcile })
    controller.start(request())
    controller.start({ ...request(), token: {} })
    expect(controller.activeCount).toBe(1)
    await vi.advanceTimersByTimeAsync(2_000)
    expect(reconcile).toHaveBeenCalledOnce()
    controller.cancelAll()
  })
})
