import { createPinia, type Pinia } from 'pinia'
import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it, vi } from 'vitest'
import type { ConversationTaskDTO, FullAccessSessionDTO } from '@/api'
import { useConversationTasksStore } from '@/stores/conversationTasks'
import { useFullAccessStore } from '@/stores/fullAccess'
import Composer from './Composer.vue'
import type { DraftAttachment } from '@/composables/attachments'
import * as actionModes from '@/composables/useComposerActionMode'

vi.mock('@/api', () => ({ ConfigService: { ListPresets: async () => [] } }))
vi.mock('./AttachmentCard.vue', async () => {
  const { defineComponent, h } = await import('vue')
  return {
    default: defineComponent({
      props: ['file', 'conversationId', 'draft', 'disabled'],
      emits: ['remove'],
      setup(props) {
        return () => h('button', { 'aria-label': `移除 ${props.file.name}` }, props.file.name)
      },
    }),
  }
})
vi.mock('@/stores/conversation', () => ({ useConversationStore: () => ({}) }))
const workspace = vi.hoisted(() => ({ state: { composerDraft: '', attachments: [] as DraftAttachment[], pastedTexts: [] as { id: number; text: string }[] } }))
vi.mock('@/stores/workspace', () => ({ useWorkspaceStore: () => workspace }))

async function renderComposer(status?: string, showStatus = false, pastedTexts: { id: number; text: string }[] = [], planConfirmation?: any, task?: ConversationTaskDTO, resumeAction: 'continue' | 'supplement' = 'continue', setupPinia?: (pinia: Pinia) => void, attachments: DraftAttachment[] = [], goalStarting = false, activePresetId = 'standard') {
  const activePlan = status ? {
    id: 'p', status, currentVersion: 1, versions: [], runs: [], generationRunId: '',
    revision: 1, createdAt: '', updatedAt: '', conversationId: 'c', projectId: '',
  } : null
  workspace.state.pastedTexts = pastedTexts
  workspace.state.attachments = attachments
  const app = createSSRApp({
    render: () => h(Composer, {
      activePlan, planConfirmation, showStatus, sending: false, stopping: false, conversationId: 'c', canSend: true, workspaceBound: true, goalStarting, activePresetId,
    }, { status: () => h('span', '任务进度') }),
  })
  const pinia = createPinia()
  setupPinia?.(pinia)
  if (task) {
    const tasks = useConversationTasksStore(pinia)
    tasks.lists.c = [task]
    tasks.requestResume(task, resumeAction)
  }
  app.use(pinia)
  app.component('NPopover', (_, { slots }) => h('div', [slots.trigger?.(), slots.default?.()]))
  app.component('NInput', (_, { attrs }) => h('textarea', { placeholder: attrs.placeholder, disabled: attrs.disabled }))
  app.component('NButton', (_, { attrs, slots }) => h('button', attrs, slots.default?.()))
  app.component('NSelect', () => h('select'))
  app.component('NModal', () => h('div'))
  return renderToString(app)
}

describe('多模型对比标签', () => {
  it.each([0, 1, 2, 4])('选择 %i 个模型时，计数只在可关闭的模式标签内显示', async count => {
    const mode = actionModes.useComposerActionMode()
    mode.select('compare')
    mode.compareModels.value = Array.from({ length: count }, (_, i) => 'p::' + i)
    const mock = vi.spyOn(actionModes, 'useComposerActionMode').mockReturnValueOnce(mode)
    try {
      const html = await renderComposer()
      const chip = html.split('class="composer-action-chip"')[1]?.split('</div>')[0]
      expect(chip).toContain('多模型对比')
      expect(chip).toContain(count + '/4')
      expect(chip).toContain('同时比较多个模型的回答，不调用工具')
      expect(chip).toContain('aria-label="退出多模型对比"')
      expect(html).toContain('输入问题，对比所选模型的回答')
      expect(html).not.toContain('仅比较回答')
      expect(html).not.toContain('class="composer-hint"')
      expect(html).toContain('title="添加与更多操作"')
    } finally {
      mock.mockRestore()
    }
  })
})

describe('普通输入提示', () => {
  it('使用任务导向文案，附件入口保留可访问名称', async () => {
    const html = await renderComposer()
    expect(html).toContain('描述你的任务，或输入 / 使用技能')
    expect(html).toContain('aria-label="添加附件"')
    expect(html).toContain('title="添加与更多操作"')
  })

  it('标准预设也显示常显能力预设入口', async () => {
    const html = await renderComposer()
    expect(html).toContain('title="能力预设 · 标准"')
    expect(html).toContain('>标准</span>')
  })

  it('纯对话隐藏审批入口并使用纯对话占位符', async () => {
    const html = await renderComposer(undefined, false, [], undefined, undefined, 'continue', undefined, [], false, 'chat')
    expect(html).toContain('title="能力预设 · 纯对话"')
    expect(html).toContain('placeholder="直接描述你的问题"')
    expect(html).not.toContain('title="需批准。')
  })

  it('目标启动推导时显示明确状态并禁用重复发送', async () => {
    const html = await renderComposer(undefined, false, [], undefined, undefined, 'continue', undefined, [], true)
    expect(html).toContain('正在推导完成标准…')
    expect(html).toContain('role="status"')
    expect(html).toMatch(/<textarea[^>]* disabled/)
    expect(html).not.toContain('停止生成')
  })

  it('审批入口只显示简短标签，详细说明放在悬停提示中', async () => {
    const html = await renderComposer()
    expect(html).toMatch(/class="trigger-label"[^>]*>需批准<\/span>/)
    expect(html).toContain('title="需批准。低风险操作可直接执行，中高风险操作需批准。"')
    expect(html).not.toContain('中高风险需批准')
  })
})

describe('任务续作输入', () => {
  it('清单完成时目标在输入卡上方且发送按钮使用整理并完成', async () => {
    const task = {
      id: 'task-1', conversationId: 'c', title: '整理项目', objective: '整理项目',
      completionCriteria: '', source: 'chat', status: 'ready', stopReason: '', revision: 1,
      activeRunId: '', lastRunId: 'run-1', planId: '', goalId: '', checkpointSummary: '',
      progress: { total: 3, completed: 3, inProgress: 0, pending: 0, needsReview: 0 },
      recovery: { kind: 'finish_result', reasonCode: '', primaryAction: 'continue',
        secondaryActions: [], allowedActions: ['continue', 'view_run', 'end'] },
      workItems: [], operations: [],
    } as ConversationTaskDTO
    const html = await renderComposer(undefined, false, [], undefined, task)
    const [above, card] = html.split('class="composer-card"')
    expect(above).toContain('class="composer-task"')
    expect(above).toMatch(/class="task-target-label"[^>]*>当前任务<\/span>/)
    expect(above).toContain('整理项目')
    expect(above).not.toContain('完成：整理项目')
    expect(above).toContain('aria-label="取消任务关联"')
    expect(card).not.toContain('class="composer-task"')
    expect(html).toContain('整理并完成')
    expect(html).not.toContain('继续执行')
  })
})

describe('长文本粘贴卡片', () => {
  it('显示首行、行数和字符数，并提供查看入口', async () => {
    const html = await renderComposer(undefined, false, [{ id: 1, text: 'a\nbb' }])

    expect(html).toContain('pasted-text-card')
    expect(html).toContain('2 行 · 4 个字符')
    expect(html).toContain('aria-label="查看粘贴文本，2 行，4 个字符"')
    expect(html).toContain('aria-label="移除粘贴文本"')
    expect(html).toContain('aria-label="显示更多粘贴文本"')
    expect(html).toContain('显示更多')
  })
})

describe('计划输入提示', () => {
  it.each(['draft', 'refining', 'confirmed'])('在 %s 时只在输入卡上方显示紧凑计划状态卡', async status => {
    const html = await renderComposer(status)
    const [above, card] = html.split('class="composer-card"')
    expect(above).toContain('plan-status-card')
    expect(above).toContain('role="status"')
    expect(above).not.toContain('普通发送已暂停')
    expect(above).not.toContain('确认并实施')
    expect(card).not.toContain('plan-status-card')
  })
  it('确认请求开始时立即显示确认中并禁用重复输入', async () => {
    const html = await renderComposer('awaiting', false, [], {
      conversationId: 'c', planId: 'p', version: 1, requestId: 1, startedAt: Date.now(),
    })
    expect(html).toContain('计划 v1 · 确认中')
    expect(html).toContain('正在核对工作区与实施配置')
    expect(html).toContain('placeholder="计划正在处理，请等待计划卡更新"')
  })
  it('左侧任务入口与计划状态卡共用输入卡上方的状态区域', async () => {
    const [above] = (await renderComposer('refining', true)).split('class="composer-card"')
    expect(above).toContain('任务进度')
    expect(above).toContain('plan-status-card')
  })
  it('补充计划时保留原提示位置，普通对话不留空行', async () => {
    const html = await renderComposer('awaiting')
    expect(html.split('class="composer-card"')[0]).toContain('实施请从计划卡确认')
    expect(await renderComposer()).not.toContain('class="composer-status"')
  })
})

describe('任务补充动作', () => {
  it('补充信息保留显式动作并允许输入', async () => {
    const task = {
      id: 'task-1', conversationId: 'c', title: '修复失败', objective: '修复',
      completionCriteria: '', source: 'chat', status: 'ready', stopReason: '', revision: 1,
      activeRunId: '', lastRunId: 'run-1', planId: '', goalId: '', checkpointSummary: '',
      progress: { total: 1, completed: 0, inProgress: 0, pending: 1, needsReview: 0 },
      recovery: { kind: 'inspect_failure', reasonCode: 'operation_failed_repeated', primaryAction: 'view_run',
        secondaryActions: ['supplement'], allowedActions: ['view_run', 'supplement', 'end'] },
      workItems: [], operations: [],
    } as ConversationTaskDTO
    const html = await renderComposer(undefined, false, [], undefined, task, 'supplement')
    expect(html).toMatch(/class="task-target-label"[^>]*>当前任务<\/span>/)
    expect(html).toContain('修复失败')
    expect(html).not.toContain('补充：修复失败')
    expect(html).toContain('补充信息')
  })
})

describe('会话完全访问', () => {
  it('有空闲授权时显示会话已授权而非单轮限时', async () => {
    const session: FullAccessSessionDTO = {
      id: 'session-1', conversationId: 'c', projectId: '', firstRunId: 'run-1', state: 'active',
      confirmedAt: '2026-12-19T10:00:00Z', revision: 1,
    }
    const html = await renderComposer(undefined, false, [], undefined, undefined, 'continue', (pinia) => {
      const access = useFullAccessStore(pinia)
      access.available = true
      access.sessions = [session]
    })
    expect(html).toMatch(/class="trigger-label"[^>]*>完全访问<\/span>/)
    expect(html).toContain('title="完全访问 · 会话已授权。首次确认后，当前会话的普通消息和手动继续可持续使用，无固定时限；可随时撤回。"')
    expect(html).not.toContain('完全访问权限 · 会话已授权')
    expect(html).not.toContain('最长 30 分钟')
  })

  it('会话完全授权下附件草稿保持可用，不显示模式限制警告', async () => {
    const session: FullAccessSessionDTO = {
      id: 'session-1', conversationId: 'c', projectId: '', firstRunId: 'run-1', state: 'active',
      confirmedAt: '2026-12-19T10:00:00Z', revision: 1,
    }
    const attachment: DraftAttachment = {
      key: 1, name: 'notes.txt', size: 5,
      info: { id: 'attachment-1', name: 'notes.txt', mediaType: 'text/plain', size: 5, width: 0, height: 0, delivery: 'inline' },
    }
    const html = await renderComposer(undefined, false, [], undefined, undefined, 'continue', (pinia) => {
      const access = useFullAccessStore(pinia)
      access.available = true
      access.sessions = [session]
    }, [attachment])
    expect(html).toContain('aria-label="移除 notes.txt"')
    expect(html).not.toContain('附件仅用于普通对话')
    expect(html).not.toContain('完全访问暂不支持附件')
  })
})
