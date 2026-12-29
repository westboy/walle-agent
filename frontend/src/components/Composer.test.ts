import { createPinia, type Pinia } from 'pinia'
import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it, vi } from 'vitest'
import type { ConversationTaskDTO, FullAccessSessionDTO, GitContextDTO, PlanDTO } from '@/api'
import { useConversationTasksStore } from '@/stores/conversationTasks'
import { useFullAccessStore } from '@/stores/fullAccess'
import { useGitContextStore } from '@/stores/gitContext'
import Composer from './Composer.vue'
import composerSource from './Composer.vue?raw'
import type { DraftAttachment } from '@/composables/attachments'
import * as actionModes from '@/composables/useComposerActionMode'

vi.mock('@/api', () => ({ ConfigService: { ListPresets: async () => [] } }))
vi.mock('naive-ui', async (importOriginal) => ({
  ...await importOriginal<typeof import('naive-ui')>(),
  useMessage: () => ({ warning: vi.fn() }),
}))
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

async function renderComposer(status?: string, showStatus = false, pastedTexts: { id: number; text: string }[] = [], planConfirmation?: any, task?: ConversationTaskDTO, resumeAction: 'continue' | 'supplement' = 'continue', setupPinia?: (pinia: Pinia) => void, attachments: DraftAttachment[] = [], goalStarting = false, activePresetId = 'standard', planOverride?: Partial<PlanDTO>) {
  const activePlan = status ? {
    id: 'p', status, currentVersion: 1, versions: [], runs: [], generationRunId: '',
    revision: 1, createdAt: '', updatedAt: '', conversationId: 'c', projectId: '',
    ...planOverride,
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
  const context: { teleports?: Record<string, string> } = {}
  const html = await renderToString(app, context)
  // 传送门（阻塞弹窗）内容不在主 HTML 中，拼接后便于断言。
  return html + (context.teleports?.body ?? '')
}

function seedGitContext(pinia: Pinia, notice = false): void {
  const git = useGitContextStore(pinia)
  git.setScope('c', '', '')
  git.snapshot = { available: true, branch: 'fix/ui-noise', head: 'aaaaaaaabbbbbbbb', detached: false, root: '/repo' } as GitContextDTO
  if (notice) git.notice = { from: 'main', to: 'fix/ui-noise', message: '分支已切换：main → fix/ui-noise', whileRunning: true }
}

describe('输入框分隔线', () => {
  it('保留输入卡外边框，移除文字区与底栏之间的分隔线', () => {
    const card = composerSource.match(/\.composer-card \{([\s\S]*?)\n\}/)?.[1] ?? ''
    const foot = composerSource.match(/\.composer-foot \{([\s\S]*?)\n\}/)?.[1] ?? ''
    expect(card).toContain('border: 1px solid var(--w-color-border);')
    expect(card).not.toContain('border-top: 0;')
    expect(foot).not.toContain('border-top:')
  })
})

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

  it('附件校验提示位于输入卡内附件列表下方，不再悬浮在卡片外侧', async () => {
    const attachment: DraftAttachment = {
      key: 1, name: 'photo.png', size: 128,
      info: { id: 'photo', name: 'photo.png', mediaType: 'image/png', size: 128, width: 640, height: 480, delivery: 'inline' },
    }
    const html = await renderComposer(undefined, false, [], undefined, undefined, 'continue', undefined, [attachment])
    const [above, card] = html.split('class="composer-card"')

    expect(above).not.toContain('composer-status')
    expect(above).not.toContain('file-hint')
    expect(card).toContain('file-hint')
    expect(card.indexOf('draft-files')).toBeLessThan(card.indexOf('file-hint'))
    expect(card.indexOf('file-hint')).toBeLessThan(card.indexOf('<textarea'))
  })

  it('附件读取失败只在文件卡上显示原因，不重复渲染整轮校验提示', async () => {
    const broken: DraftAttachment = { key: 1, name: '血战_正文.md', size: 200000, error: '文本附件不能超过 128 KiB' }
    const html = await renderComposer(undefined, false, [], undefined, undefined, 'continue', undefined, [broken])

    expect(html).toContain('血战_正文.md')
    expect(html).toContain('文本附件不能超过 128 KiB')
    expect(html).not.toContain('请移除无法读取的附件')
    expect(html).not.toContain('file-hint')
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

  it('目标启动推导时显示居中弹窗说明状态并禁用重复发送', async () => {
    const html = await renderComposer(undefined, false, [], undefined, undefined, 'continue', undefined, [], true)
    expect(html).toContain('正在推导完成标准…')
    expect(html).toContain('role="dialog"')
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

describe('Git 分支上下文', () => {
  it('在输入卡上方右侧显示只读分支标签与完整悬停信息', async () => {
    const html = await renderComposer(undefined, false, [], undefined, undefined, 'continue', seedGitContext)
    const [above, card] = html.split('class="composer-card"')
    expect(above).toContain('class="composer-context-row"')
    expect(above).toContain('class="composer-git-branch"')
    expect(above).toContain('fix/ui-noise')
    expect(above).toContain('title="分支：fix/ui-noise · HEAD aaaaaaa"')
    expect(above).toContain('aria-label="当前 Git 分支：fix/ui-noise"')
    expect(above).not.toContain('切换分支')
    expect(card).not.toContain('composer-git-branch')
  })

  it('分支与任务上下文共用第一行，输入区提示进入输入卡内提示条', async () => {
    const task = {
      id: 'task-1', conversationId: 'c', title: '整理项目', objective: '整理项目',
      completionCriteria: '', source: 'chat', status: 'ready', stopReason: '', revision: 1,
      activeRunId: '', lastRunId: 'run-1', planId: '', goalId: '', checkpointSummary: '',
      progress: { total: 3, completed: 1, inProgress: 1, pending: 1, needsReview: 0 },
      recovery: { kind: 'continue_work', reasonCode: '', primaryAction: 'continue',
        secondaryActions: [], allowedActions: ['continue', 'view_run', 'end'] },
      workItems: [], operations: [],
    } as ConversationTaskDTO
    const html = await renderComposer(undefined, true, [], undefined, task, 'continue', (pinia) => seedGitContext(pinia, true), [], true)
    const [above, card] = html.split('class="composer-card"')
    expect(above).toContain('class="composer-context-row"')
    expect(above).toContain('class="composer-task"')
    expect(above).toContain('任务进度')
    expect(above).toContain('class="composer-git-branch"')
    expect(above).not.toContain('composer-feedback-stack')
    expect(above).not.toContain('composer-notice')
    expect(card).toContain('class="composer-notices"')
    expect(card).toContain('composer-notice')
    expect(card).toContain('分支已切换：main → fix/ui-noise')
    expect(card).toContain('is-warning')
    expect(card).not.toContain('composer-git-branch')
    expect(card).not.toContain('composer-task')
    expect(html).toContain('正在推导完成标准…')
  })

  it('分支与计划状态卡共存时保持输入卡上方统一对齐', async () => {
    const html = await renderComposer('refining', true, [], undefined, undefined, 'continue', (pinia) => seedGitContext(pinia, true))
    const [above, card] = html.split('class="composer-card"')
    expect(above).toContain('plan-status-card')
    expect(above).toContain('class="composer-context-row"')
    expect(above).toContain('任务进度')
    expect(above).toContain('class="composer-git-branch"')
    expect(card).toContain('class="composer-notices"')
    expect(card).toContain('分支已切换：main → fix/ui-noise')
    expect(card).not.toContain('composer-git-branch')
  })

  it('非 Git 工作区不显示分支标签，也不留下空状态行', async () => {
    const html = await renderComposer(undefined, false, [], undefined, undefined, 'continue', (pinia) => {
      const git = useGitContextStore(pinia)
      git.setScope('c', '', '')
      git.snapshot = { available: false, detached: false, message: '当前目录不是 Git 仓库' } as GitContextDTO
    })
    expect(html).not.toContain('composer-git-branch')
    expect(html).not.toContain('class="composer-status"')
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
  it('细化中只显示阶段，不重复第二行说明', async () => {
    const html = await renderComposer('refining')
    expect(html).toContain('计划 v2 · 细化中')
    expect(html).not.toContain('正在根据你的补充重新审阅计划')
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
  it('补充计划提示进入输入卡内提示条，普通对话不留空行', async () => {
    const html = await renderComposer('awaiting')
    expect(html.split('class="composer-card"')[1]).toContain('实施请从计划卡确认')
    expect(await renderComposer()).not.toContain('class="composer-status"')
  })
  it('首次生成失败时锁定输入并引导到计划卡重试，不自动要求补充空计划', async () => {
    const html = await renderComposer('needs_update', false, [], undefined, undefined, 'continue', undefined, [], false, 'standard', {
      currentVersion: 0,
      generationRunId: 'generation-1',
      runs: [{
        id: 'generation-1', source: 'plan_generation', status: 'done', planVersion: 0,
        userMessageId: 'user-1', failurePhase: 'plan.capture', failureReason: '', createdAt: '',
      }],
    })
    expect(html).toContain('placeholder="计划生成失败，请在计划卡重试或取消"')
    expect(html).not.toContain('想调整计划的哪些内容')
    expect(html).not.toContain('补充计划 · 实施请从计划卡确认')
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
    expect(html).toContain('title="完全访问 · 会话已授权。首次发送时确认，当前会话持续有效，可随时撤回。"')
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

describe('工作区入口归属', () => {
  it('右侧工作区由页面图标开关控制，不再藏在新对话加号菜单中', () => {
    expect(composerSource).not.toContain('showWorkspaceAction')
    expect(composerSource).not.toContain("key: 'workspace'")
    expect(composerSource).not.toContain('打开右侧工作区')
    expect(composerSource).not.toContain('收起右侧工作区')
    expect(composerSource).toContain('title="添加与更多操作"')
  })
})
