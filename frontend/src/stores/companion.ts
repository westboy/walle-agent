import { defineStore } from 'pinia'
import { computed, onScopeDispose, ref } from 'vue'
import {
  CompanionService,
  type CompanionDesktopObservationDTO,
  type CompanionSendResultDTO,
  type CompanionSettingsDTO,
  type CompanionSnapshotDTO,
} from '@/api'
import {
  companionInputSootheKind,
  companionSootheCopy,
  companionStatusCopy,
  type CompanionBubbleTone,
  type CompanionSootheKind,
  type CompanionStatus,
} from '@/components/companion/copy'
import { cleanUserFacingError } from '@/composables/taskPresentation'

export const companionScales = [0.75, 1, 1.25, 1.5] as const

const bubbleMinIntervalMs = 30_000
const bubbleMinDisplayMs = 3_000
const sootheCooldownMs = 30 * 60_000
const doneHoldMs = 8_000
const longTaskMs = 5 * 60_000
const waitingMs = 2 * 60_000
const snapshotEventDebounceMs = 150
const companionTickMs = 15_000

export interface CompanionBubbleState {
  kind: string
  key: string
  text: string
  tone: CompanionBubbleTone
  persistent: boolean
  shownAt: number
}

interface BubbleCandidate extends CompanionBubbleState {
  sootheKind?: CompanionSootheKind
  bypassThrottle?: boolean
  mark?: () => void
}

export function defaultCompanionSettings(): CompanionSettingsDTO {
  return {
    enabled: false,
    muted: false,
    position: { screenId: '', x: 0, y: 0 },
    scale: 1,
    shortcut: 'Ctrl+Shift+Space',
    resting: false,
    quietStart: '',
    quietEnd: '',
  }
}

export function defaultCompanionDesktopObservation(): CompanionDesktopObservationDTO {
  return {
    supported: false,
    authorized: false,
    observing: false,
    otherAppActive: false,
    state: 'unauthorized',
    message: '未授权。授权仅本次运行有效。',
    updatedAt: '',
  }
}

export function isCompanionQuietTime(
  settings: Pick<CompanionSettingsDTO, 'quietStart' | 'quietEnd'>,
  date = new Date(),
): boolean {
  const start = parseClockMinutes(settings.quietStart)
  const end = parseClockMinutes(settings.quietEnd)
  if (start === null || end === null || start === end) return false
  const current = date.getHours() * 60 + date.getMinutes()
  if (start < end) return current >= start && current < end
  return current >= start || current < end
}

function parseClockMinutes(value: string): number | null {
  const match = /^(\d{2}):(\d{2})$/.exec(value)
  if (!match) return null
  const hours = Number(match[1])
  const minutes = Number(match[2])
  if (hours > 23 || minutes > 59) return null
  return hours * 60 + minutes
}

function normalizeStatus(value: string | undefined): CompanionStatus {
  switch (value) {
    case 'thinking':
    case 'working':
    case 'waiting':
    case 'done':
    case 'error':
    case 'resting':
      return value
    default:
      return 'idle'
  }
}

function snapshotKey(snapshot: CompanionSnapshotDTO | null): string {
  if (!snapshot) return ''
  return [snapshot.conversationId, snapshot.taskId, snapshot.revision, snapshot.runId].join(':')
}

export const useCompanionStore = defineStore('companion', () => {
  const settings = ref<CompanionSettingsDTO>(defaultCompanionSettings())
  const loaded = ref(false)
  const saving = ref(false)
  const desktopSaving = ref(false)
  const sending = ref(false)
  const generating = ref(false)
  const lastSent = ref('')
  const error = ref('')
  const shortcutError = ref('')
  const desktop = ref<CompanionDesktopObservationDTO>(defaultCompanionDesktopObservation())
  const snapshot = ref<CompanionSnapshotDTO | null>(null)
  const bubble = ref<CompanionBubbleState | null>(null)
  const visible = ref(true)
  const doneExpired = ref(false)
  const now = ref(Date.now())

  const previousSnapshotStatus = ref<CompanionStatus>('idle')
  const lastDoneKey = ref('')
  const snapshotRequest = ref(0)
  const lastBubbleAt = ref(0)
  const bubbleShownAt = ref(0)
  const dismissedBubbleKey = ref('')
  const dismissedSnapshotKey = ref('')
  const lastSootheAt = new Map<CompanionSootheKind, number>()
  const longTaskSoothedRuns = new Set<string>()
  const waitingSoothedKeys = new Set<string>()
  const failureSoothedTask = ref('')

  let snapshotTimer: ReturnType<typeof setTimeout> | null = null
  let bubbleTimer: ReturnType<typeof setTimeout> | null = null
  let doneTimer: ReturnType<typeof setTimeout> | null = null
  let tickTimer: ReturnType<typeof setInterval> | null = null

  const status = computed<CompanionStatus>(() => {
    if (settings.value.resting) return 'resting'
    const current = normalizeStatus(snapshot.value?.status)
    return current === 'done' && doneExpired.value ? 'idle' : current
  })
  const bubbleAllowed = computed(() => visible.value
    && !settings.value.muted
    && !settings.value.resting
    && !isCompanionQuietTime(settings.value, new Date(now.value)))

  async function load(): Promise<void> {
    const [next, shortcutStatus, desktopState] = await Promise.all([
      CompanionService.GetSettings(),
      CompanionService.GetShortcutError().catch(() => ''),
      CompanionService.GetDesktopObservation().catch(() => defaultCompanionDesktopObservation()),
    ])
    applySettings(next)
    applyDesktopObservation(desktopState)
    shortcutError.value = shortcutStatus
    loaded.value = true
    now.value = Date.now()
    await Promise.all([refreshSnapshot(), refreshGenerating()])
    startTick()
  }

  async function save(next: CompanionSettingsDTO): Promise<void> {
    saving.value = true
    try {
      await CompanionService.SaveSettings(next)
      applySettings(next)
      await refreshShortcutError()
    } finally {
      saving.value = false
    }
  }

  function applySettings(next: CompanionSettingsDTO): void {
    settings.value = next
    loaded.value = true
    now.value = Date.now()
    if (!bubbleAllowed.value) {
      hideBubble()
      return
    }
    reconcileBubble()
  }

  async function setEnabled(enabled: boolean): Promise<void> {
    await save({ ...settings.value, enabled })
    if (!enabled) await refreshDesktopObservation()
  }

  async function setScale(scale: number): Promise<void> {
    if (!companionScales.includes(scale as typeof companionScales[number])) return
    await save({ ...settings.value, scale })
  }

  async function setMuted(muted: boolean): Promise<void> {
    await save({ ...settings.value, muted })
  }

  async function setResting(resting: boolean): Promise<void> {
    await save({ ...settings.value, resting })
  }

  async function setQuietHours(quietStart: string, quietEnd: string): Promise<void> {
    await save({ ...settings.value, quietStart: quietStart.trim(), quietEnd: quietEnd.trim() })
  }

  async function setShortcut(shortcut: string): Promise<void> {
    await save({ ...settings.value, shortcut: shortcut.trim() || 'off' })
  }

  function applyDesktopObservation(next: CompanionDesktopObservationDTO): void {
    desktop.value = next
  }

  async function refreshDesktopObservation(): Promise<void> {
    try {
      applyDesktopObservation(await CompanionService.GetDesktopObservation())
    } catch {
      // 后台刷新失败保留上次状态，下次事件或主动操作再重试。
    }
  }

  async function setDesktopObservationAuthorized(authorized: boolean): Promise<CompanionDesktopObservationDTO> {
    desktopSaving.value = true
    try {
      const next = await CompanionService.SetDesktopObservationAuthorized(authorized)
      applyDesktopObservation(next)
      return next
    } finally {
      desktopSaving.value = false
    }
  }

  async function refreshShortcutError(): Promise<string> {
    const message = await CompanionService.GetShortcutError()
    shortcutError.value = message
    return message
  }

  function applyShortcutError(message: string): void {
    shortcutError.value = message
  }

  async function refreshGenerating(): Promise<void> {
    try {
      generating.value = await CompanionService.IsGenerating()
    } catch {
      generating.value = false
    }
  }

  async function refreshSnapshot(): Promise<void> {
    const request = ++snapshotRequest.value
    try {
      const next = await CompanionService.GetSnapshot()
      if (request !== snapshotRequest.value) return
      applySnapshot(next)
    } catch {
      // 后台对账失败保持当前摘要，下次事件、显示或定时对账再重试。
    }
  }

  function applySnapshot(next: CompanionSnapshotDTO): void {
    const nextStatus = normalizeStatus(next.status)
    const previousStatus = previousSnapshotStatus.value
    const nextKey = snapshotKey(next)
    if (nextStatus === 'done' && (previousStatus !== 'done' || lastDoneKey.value !== nextKey)) {
      doneExpired.value = false
      lastDoneKey.value = nextKey
      if (doneTimer) clearTimeout(doneTimer)
      doneTimer = setTimeout(() => {
        doneExpired.value = true
        doneTimer = null
      }, doneHoldMs)
    } else if (nextStatus !== 'done') {
      doneExpired.value = false
      lastDoneKey.value = ''
      if (doneTimer) clearTimeout(doneTimer)
      doneTimer = null
    }
    previousSnapshotStatus.value = nextStatus

    if (dismissedSnapshotKey.value && dismissedSnapshotKey.value !== nextKey) {
      dismissedSnapshotKey.value = ''
      dismissedBubbleKey.value = ''
    }
    snapshot.value = next
    now.value = Date.now()
    if (!bubbleAllowed.value) {
      hideBubble()
      return
    }
    reconcileBubble()
  }

  function reconcileBubble(): void {
    if (!bubbleAllowed.value) {
      hideBubble()
      return
    }
    if (!bubble.value && dismissedSnapshotKey.value && dismissedSnapshotKey.value === snapshotKey(snapshot.value)) return

    const soothe = nextSootheCandidate()
    if (soothe) {
      if (presentBubble(soothe)) soothe.mark?.()
      return
    }
    const statusCandidate = nextStatusCandidate()
    if (statusCandidate) presentBubble(statusCandidate)
  }

  function nextSootheCandidate(): BubbleCandidate | null {
    const current = snapshot.value
    if (!current) return null
    const taskKey = current.taskId || current.conversationId
    const failureActive = current.needsReview || current.consecutiveFailures >= 2
    if (!failureActive) failureSoothedTask.value = ''
    if (failureActive && failureSoothedTask.value !== taskKey && canSoothe('failure')) {
      return {
        kind: 'soothe:failure',
        key: `soothe:failure:${taskKey}:${current.revision}:${current.runId}`,
        text: companionSootheCopy.failure,
        tone: 'danger',
        persistent: false,
        shownAt: now.value,
        sootheKind: 'failure',
        mark: () => { failureSoothedTask.value = taskKey },
      }
    }

    if (current.waiting && elapsedSince(current.waitingSince) >= waitingMs) {
      const waitingKey = `${taskKey}:${current.revision}`
      if (!waitingSoothedKeys.has(waitingKey) && canSoothe('waiting')) {
        return {
          kind: 'soothe:waiting',
          key: `soothe:waiting:${waitingKey}`,
          text: companionSootheCopy.waiting,
          tone: 'warning',
          persistent: false,
          shownAt: now.value,
          sootheKind: 'waiting',
          mark: () => { waitingSoothedKeys.add(waitingKey) },
        }
      }
    }

    if ((status.value === 'working' || status.value === 'thinking') && elapsedSince(current.startedAt) >= longTaskMs) {
      const runKey = current.runId || `${taskKey}:${current.revision}`
      if (!longTaskSoothedRuns.has(runKey) && canSoothe('long_task')) {
        return {
          kind: 'soothe:long_task',
          key: `soothe:long_task:${runKey}`,
          text: companionSootheCopy.long_task,
          tone: 'neutral',
          persistent: false,
          shownAt: now.value,
          sootheKind: 'long_task',
          mark: () => { longTaskSoothedRuns.add(runKey) },
        }
      }
    }
    return null
  }

  function nextStatusCandidate(): BubbleCandidate | null {
    const currentStatus = status.value
    if (currentStatus === 'idle' || currentStatus === 'resting') return null
    const current = snapshot.value
    const key = `status:${currentStatus}:${snapshotKey(current)}`
    const tone: CompanionBubbleTone = currentStatus === 'error'
      ? 'danger'
      : currentStatus === 'waiting'
        ? 'warning'
        : currentStatus === 'done'
          ? 'success'
          : 'neutral'
    const step = current?.step?.trim()
    return {
      kind: `status:${currentStatus}`,
      key,
      text: step || companionStatusCopy[currentStatus],
      tone,
      persistent: currentStatus === 'waiting',
      shownAt: now.value,
      bypassThrottle: currentStatus === 'waiting' || currentStatus === 'done' || currentStatus === 'error',
    }
  }

  function canSoothe(kind: CompanionSootheKind): boolean {
    const last = lastSootheAt.get(kind) ?? 0
    return now.value - last >= sootheCooldownMs
  }

  function presentBubble(candidate: BubbleCandidate): boolean {
    if (dismissedBubbleKey.value === candidate.key) return false
    if (bubble.value?.key === candidate.key) return true
    if (!bubbleAllowed.value) return false
    if (!candidate.bypassThrottle && now.value - lastBubbleAt.value < bubbleMinIntervalMs) return false
    if (bubble.value && candidate.kind !== 'soothe:crisis' && now.value - bubbleShownAt.value < bubbleMinDisplayMs) return false
    if (bubble.value?.kind.startsWith('soothe:') && candidate.kind.startsWith('status:')) return false

    bubble.value = {
      kind: candidate.kind,
      key: candidate.key,
      text: candidate.text,
      tone: candidate.tone,
      persistent: candidate.persistent,
      shownAt: candidate.shownAt,
    }
    bubbleShownAt.value = now.value
    lastBubbleAt.value = now.value
    if (candidate.sootheKind) lastSootheAt.set(candidate.sootheKind, now.value)
    if (bubbleTimer) clearTimeout(bubbleTimer)
    bubbleTimer = null
    if (!candidate.persistent) {
      const duration = candidate.kind.startsWith('soothe:')
        ? 6_000
        : candidate.kind === 'status:done' || candidate.kind === 'status:error'
          ? 5_000
          : 4_000
      bubbleTimer = setTimeout(hideBubble, duration)
    }
    return true
  }

  function noticeUserInput(text: string): void {
    const kind = companionInputSootheKind(text)
    if (!kind || !bubbleAllowed.value) return
    now.value = Date.now()
    if (kind !== 'crisis' && !canSoothe(kind)) return
    presentBubble({
      kind: `soothe:${kind}`,
      key: `soothe:${kind}:${Date.now()}`,
      text: companionSootheCopy[kind],
      tone: kind === 'crisis' || kind === 'failure' ? 'danger' : kind === 'waiting' ? 'warning' : 'neutral',
      persistent: kind === 'crisis',
      shownAt: now.value,
      sootheKind: kind,
      bypassThrottle: kind === 'crisis',
    })
  }

  function dismissBubble(): void {
    if (bubble.value) dismissedBubbleKey.value = bubble.value.key
    dismissedSnapshotKey.value = snapshotKey(snapshot.value)
    hideBubble()
  }

  function hideBubble(): void {
    if (bubbleTimer) clearTimeout(bubbleTimer)
    bubbleTimer = null
    bubble.value = null
  }

  function scheduleSnapshotRefresh(delay = snapshotEventDebounceMs): void {
    if (snapshotTimer) clearTimeout(snapshotTimer)
    snapshotTimer = setTimeout(() => {
      snapshotTimer = null
      void refreshSnapshot()
    }, delay)
  }

  function applyStreamEvent(event: any): void {
    const data = event?.data ?? event
    const type = String(data?.type ?? '')
    const conversationId = String(data?.conversationId ?? '')
    if (snapshot.value?.conversationId && conversationId && conversationId !== snapshot.value.conversationId) return
    if (![
      'conversation_task_changed', 'plan_changed', 'work_items_changed', 'interrupt',
      'tool_call', 'tool_result', 'thinking', 'delta', 'model_retry', 'error', 'done', 'cancelled',
    ].includes(type)) return
    if (type === 'done' || type === 'error' || type === 'cancelled' || type === 'conversation_task_changed') {
      void refreshGenerating()
      scheduleSnapshotRefresh(0)
      return
    }
    scheduleSnapshotRefresh()
  }

  function setVisible(next: boolean): void {
    if (visible.value === next) return
    visible.value = next
    if (!next) {
      stopTick()
      if (snapshotTimer) clearTimeout(snapshotTimer)
      snapshotTimer = null
      hideBubble()
      return
    }
    now.value = Date.now()
    lastBubbleAt.value = 0
    startTick()
    void refreshSnapshot()
    void refreshGenerating()
  }

  function startTick(): void {
    if (tickTimer || !visible.value) return
    tickTimer = setInterval(() => {
      now.value = Date.now()
      if (bubbleAllowed.value) reconcileBubble()
      else hideBubble()
    }, companionTickMs)
  }

  function stopTick(): void {
    if (tickTimer) clearInterval(tickTimer)
    tickTimer = null
  }

  function elapsedSince(value: string): number {
    if (!value) return 0
    const timestamp = Date.parse(value)
    return Number.isFinite(timestamp) ? Math.max(0, now.value - timestamp) : 0
  }

  async function send(content: string): Promise<CompanionSendResultDTO | null> {
    const text = content.trim()
    if (!text || sending.value || generating.value) return null
    sending.value = true
    error.value = ''
    try {
      const result = await CompanionService.SendMessage(text)
      lastSent.value = text
      noticeUserInput(text)
      await Promise.all([refreshGenerating(), refreshSnapshot()])
      return result
    } catch (cause: unknown) {
      error.value = cleanUserFacingError(cause, '消息发送失败，请检查网络或模型配置后重试。')
      return null
    } finally {
      sending.value = false
    }
  }

  async function openMain(): Promise<void> {
    await CompanionService.ShowMainWindow('')
  }

  async function hide(): Promise<void> {
    await CompanionService.HideCompanion()
  }

  async function openSettings(): Promise<void> {
    await CompanionService.OpenSettings()
  }

  onScopeDispose(() => {
    stopTick()
    if (snapshotTimer) clearTimeout(snapshotTimer)
    if (bubbleTimer) clearTimeout(bubbleTimer)
    if (doneTimer) clearTimeout(doneTimer)
  })

  return {
    settings, loaded, saving, desktopSaving, sending, generating, lastSent, error, shortcutError,
    snapshot, bubble, status, desktop, visible,
    load, save, applySettings, setEnabled, setScale, setMuted, setResting, setQuietHours, setShortcut,
    refreshShortcutError, applyShortcutError, refreshGenerating, refreshSnapshot, applyStreamEvent,
    applyDesktopObservation, refreshDesktopObservation, setDesktopObservationAuthorized,
    setVisible, dismissBubble, noticeUserInput, send,
    openMain, hide, openSettings,
  }
})
