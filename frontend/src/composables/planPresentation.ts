import type { PlanDTO, PlanRunDTO } from '@/api'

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
        detail: plan.status === 'draft' ? '正在只读分析工作区并生成计划…' : '正在根据你的补充重新审阅计划…',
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
        detail: run.failureReason || '启动复核失败，请更新计划后重新确认。',
        tone: 'error',
        active: false,
        canView: true,
      }
    case 'interrupted':
      if (!run || !['interrupted', 'failed', 'cancelled'].includes(run.status)) return null
      return {
        phase: 'interrupted',
        label: `计划 v${version} · 实施已中断`,
        detail: run.failureReason || '已有结果保留，请重新规划后确认新版本。',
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
