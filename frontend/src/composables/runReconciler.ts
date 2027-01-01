export interface RunReconcileRequest {
  conversationId: string
  runId: string
  messageId: string
  token: object
}

export interface RunReconcilerHooks {
  isActive: (request: RunReconcileRequest) => boolean
  /** 返回 true 表示已确认终态；false 表示证据不足，按退避策略继续。 */
  reconcile: (request: RunReconcileRequest) => Promise<boolean>
  onExhausted?: (request: RunReconcileRequest) => void
}

interface ReconcileTask {
  request: RunReconcileRequest
  attempt: number
  exhausted: boolean
  timer?: ReturnType<typeof setTimeout>
}

export const RUN_RECONCILE_DELAYS_MS = [2_000, 4_000, 8_000, 15_000, 30_000] as const
export const RUN_RECONCILE_MAX_ATTEMPTS = 8
export const RUN_RECONCILE_LOW_FREQUENCY_MS = 60_000

/** 每个会话仅保留一个可取消、可退避、可见性感知的 Run 对账任务。 */
export class RunReconciler {
  private readonly tasks = new Map<string, ReconcileTask>()
  private readonly hooks: RunReconcilerHooks
  private readonly delays: readonly number[]
  private readonly maxAttempts: number
  private readonly lowFrequencyDelayMs: number
  private visible = true

  constructor(
    hooks: RunReconcilerHooks,
    delays: readonly number[] = RUN_RECONCILE_DELAYS_MS,
    maxAttempts = RUN_RECONCILE_MAX_ATTEMPTS,
    lowFrequencyDelayMs = RUN_RECONCILE_LOW_FREQUENCY_MS,
  ) {
    this.hooks = hooks
    this.delays = delays
    this.maxAttempts = maxAttempts
    this.lowFrequencyDelayMs = lowFrequencyDelayMs
  }

  get activeCount(): number {
    return this.tasks.size
  }

  start(request: RunReconcileRequest): void {
    this.cancel(request.conversationId)
    const task: ReconcileTask = { request, attempt: 0, exhausted: false }
    this.tasks.set(request.conversationId, task)
    this.schedule(task, this.visible ? this.delays[0] ?? 0 : undefined)
  }

  cancel(conversationId: string): void {
    const task = this.tasks.get(conversationId)
    if (!task) return
    if (task.timer !== undefined) this.clearTimer(task.timer)
    this.tasks.delete(conversationId)
  }

  cancelAll(): void {
    for (const task of this.tasks.values()) {
      if (task.timer !== undefined) this.clearTimer(task.timer)
    }
    this.tasks.clear()
  }

  setVisible(visible: boolean): void {
    if (this.visible === visible) return
    this.visible = visible
    for (const task of this.tasks.values()) {
      if (task.timer !== undefined) {
        this.clearTimer(task.timer)
        task.timer = undefined
      }
      if (visible) this.schedule(task, 0)
    }
  }

  private schedule(task: ReconcileTask, delay: number | undefined): void {
    if (delay === undefined || !this.visible || !this.isCurrent(task)) return
    task.timer = this.setTimer(() => {
      task.timer = undefined
      void this.attempt(task)
    }, delay)
  }

  private setTimer(callback: () => void, delay: number): ReturnType<typeof setTimeout> {
    if (typeof window !== 'undefined' && typeof window.setTimeout === 'function') {
      return window.setTimeout(callback, delay)
    }
    return globalThis.setTimeout(callback, delay)
  }

  private clearTimer(timer: ReturnType<typeof setTimeout>): void {
    if (typeof window !== 'undefined' && typeof window.clearTimeout === 'function') {
      window.clearTimeout(timer as number)
      return
    }
    globalThis.clearTimeout(timer)
  }

  private async attempt(task: ReconcileTask): Promise<void> {
    if (!this.visible || !this.isCurrent(task)) {
      this.dropIfCurrent(task)
      return
    }
    task.attempt++
    let terminal = false
    try {
      terminal = await this.hooks.reconcile(task.request)
    } catch {
      // 后台对账失败不写全局错误横幅，按有限退避继续。
    }
    if (!this.isCurrent(task)) {
      this.dropIfCurrent(task)
      return
    }
    if (terminal) {
      this.cancel(task.request.conversationId)
      return
    }
    if (task.attempt >= this.maxAttempts && !task.exhausted) {
      task.exhausted = true
      this.hooks.onExhausted?.(task.request)
      this.schedule(task, this.lowFrequencyDelayMs)
      return
    }
    this.schedule(task, task.exhausted
      ? this.lowFrequencyDelayMs
      : this.delays[Math.min(task.attempt, this.delays.length - 1)] ?? 0)
  }

  private isCurrent(task: ReconcileTask): boolean {
    return this.tasks.get(task.request.conversationId) === task && this.hooks.isActive(task.request)
  }

  private dropIfCurrent(task: ReconcileTask): void {
    if (this.tasks.get(task.request.conversationId) !== task) return
    if (task.timer !== undefined) this.clearTimer(task.timer)
    this.tasks.delete(task.request.conversationId)
  }
}
