// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, h, nextTick, type App } from 'vue'
import type { RunDetailDTO } from '@/api'
import RunResultPanel from './RunResultPanel.vue'

const state = vi.hoisted(() => ({
  detail: null as unknown,
  lists: {} as Record<string, Array<{ id: string; title: string; activeRunId?: string; lastRunId?: string }>>,
  getRunDetail: vi.fn(),
  getRunWorkItems: vi.fn(),
}))

vi.mock('@/api', () => ({
  RunResultService: {
    GetRunDetail: (...args: unknown[]) => state.getRunDetail(...args),
    GetRunWorkItems: (...args: unknown[]) => state.getRunWorkItems(...args),
  },
}))
vi.mock('@/stores/workspace', () => ({
  useWorkspaceStore: () => ({ openRun: vi.fn(), openPrimaryFile: vi.fn(), openArtifact: vi.fn() }),
}))
vi.mock('@/stores/fullAccess', () => ({ useFullAccessStore: () => ({ lastChanged: null }) }))
vi.mock('@/stores/conversationTasks', () => ({
  useConversationTasksStore: () => ({ lists: state.lists, lastChanged: null }),
}))
vi.mock('@/stores/config', () => ({ useConfigStore: () => ({ providers: [] }) }))
vi.mock('./TrajectoryDrawer.vue', () => ({ default: () => null }))
vi.mock('./WorkItemsList.vue', () => ({ default: () => null }))

function makeDetail(overrides: Partial<RunDetailDTO> = {}): RunDetailDTO {
  return {
    runId: 'run-1', conversationId: 'c1', source: 'chat', status: 'done',
    planId: '', planVersion: 0, failurePhase: '', failureReason: '', failureCode: '',
    createdAt: '', claimedAt: null, finishedAt: null,
    validations: [], files: [], artifacts: [], fullAccess: null,
    taskId: '', continuationOfRunId: '', legacyContinuable: false, stopReason: '',
    ...overrides,
  } as unknown as RunDetailDTO
}

let app: App | undefined
let host: HTMLDivElement

async function mountPanel(detail: RunDetailDTO, workItems: unknown[] = []): Promise<HTMLElement> {
  state.getRunDetail.mockResolvedValue(detail)
  state.getRunWorkItems.mockResolvedValue(workItems)
  app = createApp({
    render: () => h(RunResultPanel, { conversationId: 'c1', runId: detail.runId }),
  })
  app.component('NTag', (_, { slots }) => h('span', slots.default?.()))
  app.component('NButton', (_, { slots }) => h('button', slots.default?.()))
  app.mount(host)
  for (let i = 0; i < 5; i++) {
    await Promise.resolve()
    await nextTick()
  }
  return host
}

describe('RunResultPanel 噪音与内部标识治理', () => {
  beforeEach(() => {
    state.lists = {}
    host = document.createElement('div')
    document.body.append(host)
  })

  afterEach(() => {
    app?.unmount()
    app = undefined
    host.remove()
    vi.clearAllMocks()
  })

  it('用户取消或良性停止用中性说明样式，不刷危险红 run-failure', async () => {
    await mountPanel(makeDetail({ status: 'cancelled', stopReason: 'user_cancelled', failureReason: 'context canceled' }))
    expect(host.querySelector('.run-failure')).toBeNull()
    const note = host.querySelector('.run-stop-note')
    expect(note?.textContent).toContain('用户停止了上次执行')
  })

  it('真实失败用 run-failure 红字，已完成的 run 不裸显示 failureReason 兜底', async () => {
    await mountPanel(makeDetail({ status: 'failed', failureCode: 'provider_timeout', failureReason: 'timeout dialing' }))
    expect(host.querySelector('.run-failure')?.textContent).toContain('等待模型回复超时，请重试。')

    app?.unmount()
    host.remove()
    host = document.createElement('div')
    document.body.append(host)
    await mountPanel(makeDetail({ status: 'done', failureReason: 'internal stale note', stopReason: '' }))
    expect(host.querySelector('.run-failure, .run-stop-note')).toBeNull()
    expect(host.textContent).not.toContain('internal stale note')
  })

  it('计划只显示版本，UUID 放 title；来源任务缺标题时不平铺 taskId', async () => {
    const planId = '11111111-2222-3333-4444-555555555555'
    const taskId = 'aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee'
    await mountPanel(makeDetail({ planId, planVersion: 3, taskId }), [{ id: 'wi-1', subject: '子任务项', status: 'completed' }])
    expect(host.textContent).toContain('计划 v3')
    expect(host.textContent).not.toContain(planId)
    expect(host.querySelector(`[title="${planId}"]`)).not.toBeNull()
    expect(host.textContent).toContain('来源任务：未找到任务摘要')
    expect(host.textContent).not.toContain(taskId)

    app?.unmount()
    host.remove()
    host = document.createElement('div')
    document.body.append(host)
    state.lists = { c1: [{ id: taskId, title: '整理发布说明' }] }
    await mountPanel(makeDetail({ planId, planVersion: 3, taskId }), [{ id: 'wi-1', subject: '子任务项', status: 'completed' }])
    expect(host.textContent).toContain('来源任务 整理发布说明')
  })

  it('系统确认范围变化时显示为系统停止，不误导成用户收回', async () => {
    await mountPanel(makeDetail({
      status: 'cancelled', stopReason: 'authorization_revoked', failureCode: 'authorization_revoked',
      fullAccess: {
        state: 'revoked', reason: 'scope_changed', outcome: 'needs_review',
        confirmedAt: '', tools: ['file_read'], modelRef: 'm', endpoint: 'ep',
      } as never,
    }))
    expect(host.querySelector('.run-stop-note')?.textContent).toContain('授权范围变化，本轮已由系统停止。')
    expect(host.textContent).toContain('已失效 · 授权范围变化，系统自动停止')
    expect(host.textContent).not.toContain('用户撤回')
  })

  it('获准工具显示中文名，未知枚举给中文兜底，验证项不以内部 itemId 作标题', async () => {
    await mountPanel(makeDetail({
      fullAccess: {
        state: 'unknown_state', outcome: 'weird_outcome', reason: 'weird_reason',
        confirmedAt: '', tools: ['file_write', 'shell_exec'], modelRef: 'm', endpoint: 'ep',
      } as never,
      validations: [{
        id: 'val-1', itemId: 'validation-internal-id-123', action: 'npm test', callId: 'c',
        status: 'passed', summary: '全部通过',
      } as never],
    }))
    expect(host.textContent).toContain('修改文件、执行命令')
    expect(host.textContent).toContain('状态未知 · 未知原因')
    expect(host.textContent).toContain('结果未知')
    expect(host.textContent).not.toContain('weird_')
    expect(host.textContent).toContain('验证项 1')
    expect(host.querySelector('strong[title="validation-internal-id-123"]')?.textContent).toBe('验证项 1')
    expect(host.textContent).toContain('npm test')
  })
})
