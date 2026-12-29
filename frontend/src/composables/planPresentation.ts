import type { MessageDTO, PlanDTO, PlanRunDTO } from '@/api'

export interface PlanConfirmationState {
  conversationId: string
  planId: string
  version: number
  requestId: number
  startedAt: number
}

export type PlanStatusPhase = 'generating' | 'confirming' | 'waiting' | 'running' | 'failed' | 'interrupted'

export interface PlanStatusPresentation {
  phase: PlanStatusPhase
  label: string
  detail: string
  tone: 'info' | 'warning' | 'error'
  active: boolean
  canView: boolean
  startedAt?: number
}

function implementationRun(plan: PlanDTO): PlanRunDTO | undefined {
  return plan.runs.findLast((run) =>
    run.source === 'plan_implementation' && run.planVersion === plan.currentVersion,
  )
}

/** 只把本次生成/细化 Run 的失败识别为生成失败，基线过期仍保持需要更新。 */
export function planGenerationFailure(plan: PlanDTO): PlanRunDTO | null {
  if (plan.status !== 'needs_update') return null
  const run = plan.runs.find((entry) => entry.id === plan.generationRunId)
  if (!run || run.source !== 'plan_generation' || run.planVersion !== plan.currentVersion) return null
  return ['failed', 'done', 'interrupted', 'cancelled'].includes(run.status) ? run : null
}

/** 首次生成在建立 Run 前失败时也没有版本可确认，同样不能展示为需要更新。 */
export function planGenerationFailed(plan: PlanDTO): boolean {
  return plan.status === 'needs_update' && (plan.currentVersion === 0 || planGenerationFailure(plan) !== null)
}

/** 只有保存过原请求身份时才提供一键重试，否则只能取消后重新发起。 */
export function planGenerationRetryable(plan: PlanDTO): boolean {
  return !!planGenerationFailure(plan)?.userMessageId
}

/** 生成失败与实施启动失败使用不同兜底，不能把技术失败说成基线或配置变化。 */
export function planGenerationFailureLabel(plan: PlanDTO, run = planGenerationFailure(plan)): string {
  const fallback = plan.currentVersion === 0
    ? '计划生成失败，请重试，无需补充信息。'
    : '计划细化失败，请重试，无需重新确认当前版本。'
  const text = (run?.failureReason ?? '').trim()
  if (text && /[\u3400-\u9fff]/.test(text) && !/sql:|SQLITE_|error:/i.test(text)) return text
  return fallback
}

/** 通过 Run 保存的用户消息身份取回原请求，避免让用户重新描述已经提交过的目标。 */
export function planGenerationRequest(messages: readonly MessageDTO[], run?: PlanRunDTO | null): string {
  if (!run?.userMessageId) return ''
  const message = messages.find((entry) => entry.id === run.userMessageId && entry.role === 'user')
  return message?.parts.filter((part) => part.type === 'text').map((part) => part.content).join('\n').trim() ?? ''
}

function timestamp(value?: string | null): number | undefined {
  if (!value) return undefined
  const parsed = Date.parse(value)
  return Number.isFinite(parsed) ? parsed : undefined
}

function confirmsPlan(plan: PlanDTO, confirmation?: PlanConfirmationState | null): boolean {
  return !!confirmation &&
    confirmation.conversationId === plan.conversationId &&
    confirmation.planId === plan.id &&
    confirmation.version === plan.currentVersion &&
    plan.status === 'awaiting'
}

/** 把历史落库的英文启动复核失败原因转为中文短语（不带「实施未启动」前缀）。 */
export function planFailureReasonLabel(
  failureReason?: string,
  fallback = '启动复核失败，请更新计划后重新确认。',
): string {
  const text = (failureReason ?? '').trim()
  if (!text) return fallback
  if (text === 'plan workspace changed') return '计划基线工作区已变化，请更新计划并重新确认。'
  if (text.startsWith('plan configuration changed')) return '模型或执行配置已变化，请更新计划并重新确认。'
  if (text.startsWith('plan baseline changed')) return '对话或计划基线已变化，请更新计划并重新确认。'
  if (text === 'tool authorization changed before implementation') return '工具授权已变化，请核对权限后重试。'
  if (text === 'conversation workspace changed before implementation') return '会话工作区已变化，请核对工作区后重试。'
  if (text === 'application stopped during implementation' || text === 'application stopped before implementation start') {
    return '应用停止，执行未能完成。'
  }
  if (/[\u3400-\u9fff]/.test(text) && !/sql:|SQLITE_|error:/i.test(text)) return text
  return fallback
}

/** 把持久计划状态与本地确认反馈投影为输入区上方的紧凑状态卡。 */
export function planStatusPresentation(
  plan: PlanDTO | null | undefined,
  confirmation?: PlanConfirmationState | null,
  activity = '',
): PlanStatusPresentation | null {
  if (!plan) return null
  const version = plan.currentVersion
  const run = implementationRun(plan)

  if (confirmsPlan(plan, confirmation)) {
    return {
      phase: 'confirming',
      label: `计划 v${version} · 确认中`,
      detail: '正在核对工作区与实施配置…',
      tone: 'info',
      active: true,
      canView: true,
      startedAt: confirmation?.startedAt,
    }
  }

  switch (plan.status) {
    case 'draft':
    case 'refining':
      return {
        phase: 'generating',
        label: `计划 v${version + 1} · ${plan.status === 'draft' ? '生成中' : '细化中'}`,
        detail: '',
        tone: 'info',
        active: true,
        canView: false,
      }
    case 'confirmed': {
      if (run?.status === 'pending') {
        return {
          phase: 'waiting',
          label: `计划 v${version} · 待启动`,
          detail: '版本已确认，正在完成启动复核…',
          tone: 'info',
          active: true,
          canView: true,
          startedAt: timestamp(run.createdAt),
        }
      }
      if (run?.status === 'running') {
        return {
          phase: 'running',
          label: `计划 v${version} · 实施中`,
          detail: activity ? `当前：${activity}` : '正在按已确认的计划实施',
          tone: 'info',
          active: true,
          canView: true,
          startedAt: timestamp(run.claimedAt) ?? timestamp(run.createdAt),
        }
      }
      return {
        phase: 'waiting',
        label: `计划 v${version} · 待启动`,
        detail: '正在读取已确认的实施状态…',
        tone: 'info',
        active: true,
        canView: true,
        startedAt: timestamp(run?.createdAt),
      }
    }
    case 'needs_update':
      if (!run || run.failurePhase !== 'implementation_not_started') return null
      return {
        phase: 'failed',
        label: `计划 v${version} · 实施未启动`,
        detail: planFailureReasonLabel(run.failureReason),
        tone: 'error',
        active: false,
        canView: true,
      }
    case 'interrupted':
      if (!run || !['interrupted', 'failed', 'cancelled'].includes(run.status)) return null
      return {
        phase: 'interrupted',
        label: `计划 v${version} · 实施已中断`,
        detail: planFailureReasonLabel(run.failureReason, '已有结果保留，请重新规划后确认新版本。'),
        tone: 'warning',
        active: false,
        canView: true,
      }
    default:
      return null
  }
}

export function formatPlanElapsed(startedAt: number | undefined, now: number): string {
  if (startedAt === undefined || !Number.isFinite(startedAt)) return ''
  const totalSeconds = Math.max(0, Math.floor((now - startedAt) / 1000))
  const minutes = Math.floor(totalSeconds / 60)
  const seconds = totalSeconds % 60
  return `${String(minutes).padStart(2, '0')}:${String(seconds).padStart(2, '0')}`
}
