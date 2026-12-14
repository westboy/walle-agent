import { computed, ref, watch, type ComputedRef } from 'vue'
import type { PlanRunDTO, RunValidationDTO } from '@/api'

interface Review {
  goal?: string
  dependencies?: string[]
  writePaths?: string[]
  renames?: { from: string; to: string }[]
  steps?: { title: string; description?: string }[]
  validations?: { id: string; name: string; action: string; expected: string }[]
  questions: string[]
  suggestions: string[]
}

export function planReview(raw: unknown): Review {
  const data = typeof raw === 'string' ? JSON.parse(raw) : raw
  const lines = (items?: string[]) => (items ?? []).map(text => text.trim()).filter(Boolean)
  return { ...data, questions: lines(data?.questions), suggestions: lines(data?.suggestions) }
}

export function planNeedsAnswers(plan?: {currentVersion: number; versions: {version: number; structured: unknown}[]} | null) {
  const current = plan?.versions.find(item => item.version === plan.currentVersion)
  return planReview(current?.structured).questions.length > 0
}

function reviewEntries(plan: Review) {
  const entries = new Map<string, string>()
  if (plan.goal) entries.set('目标', plan.goal)
  for (const path of plan.dependencies ?? []) entries.set('依赖 ' + path, '')
  for (const path of plan.writePaths ?? []) entries.set('文件 ' + path, '')
  for (const pair of plan.renames ?? []) entries.set('重命名 ' + pair.from, pair.to)
  plan.steps?.forEach((step, i) => entries.set('步骤 ' + (i + 1), [step.title, step.description].filter(Boolean).join(' · ')))
  for (const v of plan.validations ?? []) entries.set('验证 ' + v.id, [v.name, v.action, v.expected].join(' · '))
  for (const text of plan.questions) entries.set('问题 ' + text, '')
  for (const text of plan.suggestions) entries.set('建议 ' + text, '')
  return entries
}

export function planChanges(previous: Review, current: Review) {
  const before = reviewEntries(previous)
  const after = reviewEntries(current)
  const changes: string[] = []
  for (const key of new Set([...before.keys(), ...after.keys()])) {
    const old = before.get(key)
    const next = after.get(key)
    if (old === next) continue
    if (old === undefined) changes.push(`新增 ${key} ${next}`.trim())
    else if (next === undefined) changes.push(`移除 ${key} ${old}`.trim())
    else changes.push(`调整 ${key} · ${old} → ${next}`)
  }
  return changes
}

export function planSummary(states: readonly string[]) {
  if (states.includes('failed')) return { label: '已实施 · 验证失败', tone: 'error' } as const
  if (states.includes('unknown')) return { label: '已实施 · 待核验', tone: 'warning' } as const
  if (states.includes('cancelled')) return { label: '已实施 · 验证已取消', tone: 'warning' } as const
  if (states.length && states.every(s => s === 'passed')) return { label: '已完成并验证', tone: 'success' } as const
  return { label: '已实施 · 待验证', tone: 'warning' } as const
}

type Validation = Pick<RunValidationDTO, 'itemId' | 'status'>
export function usePlanChecks(run: ComputedRef<PlanRunDTO | null>, conversation: () => string, planId: () => string,
  load: (conversationId: string, runId: string) => Promise<{planId:string;planVersion:number;runId:string;conversationId:string;validations: Validation[]} | null>) {
  const checks = ref<Validation[]>([])
  const error = ref(false)
  const refresh = ref(0)
  watch([run, conversation, planId, refresh], async ([entry, owner, id], _, invalidate) => {
    let valid = true
    invalidate(() => { valid = false })
    checks.value = []
    error.value = false
    if (!entry || entry.status !== 'done') return
    try {
      const result = await load(owner, entry.id)
      if (!valid) return
      if (!result || result.conversationId !== owner || result.runId !== entry.id ||
          result.planId !== id || result.planVersion !== entry.planVersion) {
        error.value = true
        return
      }
      checks.value = result.validations
    } catch {
      if (valid) error.value = true
    }
  }, { immediate: true, flush: 'sync' })
  const statuses = computed(() => new Map(checks.value.map(item => [item.itemId, item.status])))
  return { statuses, error, retry: () => refresh.value++ }
}
