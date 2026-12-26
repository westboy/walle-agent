import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import ApprovalModal from './ApprovalModal.vue'

const state = vi.hoisted(() => ({
  current: null as null | Record<string, unknown>,
  conversations: [{ id: 'c1', title: '来源对话', projectId: '' }],
  resolveApproval: vi.fn(),
  deferApproval: vi.fn(),
  openTaskSource: vi.fn(),
  sourceClicks: [] as Array<() => Promise<void> | void>,
}))

vi.mock('naive-ui', () => ({ useMessage: () => ({ error: vi.fn() }) }))
vi.mock('@/stores/conversation', () => ({
  useConversationStore: () => ({
    get currentApproval() { return state.current },
    conversations: state.conversations,
    deferredApprovalId: '',
    resolveApproval: state.resolveApproval,
    deferApproval: state.deferApproval,
  }),
}))
vi.mock('@/stores/project', () => ({ useProjectStore: () => ({ projects: [] }) }))
vi.mock('@/composables/useTaskSource', () => ({ useTaskSource: () => ({ openTaskSource: state.openTaskSource }) }))

function request(overrides: Record<string, unknown> = {}) {
  return {
    toolCallId: 'call-1', conversationId: 'c1', runId: 'run-1', toolName: 'file_write',
    toolIdentity: 'builtin:file_write', workspace: '/workspace', input: {}, risk: 'high',
    ...overrides,
  }
}

async function render() {
  const app = createSSRApp({ render: () => h(ApprovalModal) })
  app.component('NModal', (_, { slots }) => h('div', [slots.header?.(), slots.default?.(), slots.footer?.()]))
  app.component('NTag', (_, { slots }) => h('span', slots.default?.()))
  app.component('NButton', (_, { attrs, slots }) => {
    const content = slots.default?.()
    if (content?.some(node => String(node.children).trim() === '查看来源') && typeof attrs.onClick === 'function') {
      state.sourceClicks.push(attrs.onClick as () => void | Promise<void>)
    }
    return h('button', { disabled: attrs.disabled || undefined }, content)
  })
  return renderToString(app)
}

function buttonAttrs(html: string, label: string): string {
  const marker = '>' + label + '</button>'
  const index = html.indexOf(marker)
  if (index < 0) throw new Error('missing button ' + label)
  const start = html.lastIndexOf('<button', index)
  return html.slice(start, index)
}

describe('工具审批来源与操作', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    state.current = request()
    state.sourceClicks.length = 0
    state.conversations = [{ id: 'c1', title: '来源对话', projectId: '' }]
  })

  it('完整来源显示未分组、范围说明和可用授权操作', async () => {
    const html = await render()
    expect(html).toContain('未分组')
    expect(html).toContain('查看来源')
    expect(html).toContain('仅适用于当前请求所属对话中的这个工具')
    expect(buttonAttrs(html, '允许一次')).not.toContain('disabled')
    expect(buttonAttrs(html, '本对话总是允许')).not.toContain('disabled')
    expect(buttonAttrs(html, '拒绝')).not.toContain('disabled')
  })



  it('没有来源对话时不展示查看入口，也不承诺可定位', async () => {
    state.current = request({ conversationId: '' })
    const html = await render()
    expect(html).toContain('来源对话 ID 缺失')
    expect(html).toContain('已暂停允许操作，仍可拒绝。')
    expect(html).not.toContain('查看来源')
    expect(html).not.toContain('仍可查看来源')
  })

  it('查看来源只定位对话和 Run，不提交或延迟审批', async () => {
    state.openTaskSource.mockResolvedValue(true)
    await render()
    expect(state.sourceClicks).toHaveLength(1)
    await state.sourceClicks[0]()
    expect(state.openTaskSource).toHaveBeenCalledWith('c1', 'run-1')
    expect(state.resolveApproval).not.toHaveBeenCalled()
    expect(state.deferApproval).not.toHaveBeenCalled()
  })

  it('来源缺字段时分别说明原因，只禁用允许操作', async () => {
    state.current = request({ runId: '', toolIdentity: '' })
    const html = await render()
    expect(html).toContain('来源 Run ID 缺失')
    expect(html).toContain('工具身份缺失')
    expect(html).toContain('查看来源')
    expect(buttonAttrs(html, '允许一次')).toContain('disabled')
    expect(buttonAttrs(html, '本对话总是允许')).toContain('disabled')
    expect(buttonAttrs(html, '拒绝')).not.toContain('disabled')
  })
})


describe('审批授权范围与内部标识', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    state.current = request()
    state.sourceClicks.length = 0
    state.conversations = [{ id: 'c1', title: '来源对话', projectId: '' }]
  })

  it('Run 级记忆使用真实文案且不展示 Run ID', async () => {
    state.current = request({ rememberScope: 'run' })
    const html = await render()
    expect(html).toContain('本轮内总是允许')
    expect(html).not.toContain('>Run<')
    expect(html).not.toContain('run-1')
  })
})

describe('审批工具名称与参数正文展示', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    state.conversations = [{ id: 'c1', title: '来源对话', projectId: '' }]
  })

  it('头部显示中文工具名，file_write 多行正文按真实换行渲染并保留工具身份与完整 JSON', async () => {
    state.current = request({
      toolName: 'file_write',
      input: { path: 'docs/说明.md', content: '第一行\n第二行\n第三行 <tag> "引用"' },
    })
    const html = await render()
    expect(html).toMatch(/<span class="tool-name"[^>]*>修改文件<\/span>/)
    expect(html).toContain('工具身份')
    expect(html).toContain('builtin:file_write')
    expect(html).toContain('路径：')
    expect(html).toContain('docs/说明.md')
    const blocks = [...html.matchAll(/<pre class="args-content"[^>]*>([\s\S]*?)<\/pre>/g)].map(m => m[1])
    expect(blocks).toHaveLength(1)
    expect(blocks[0]).toBe('第一行\n第二行\n第三行 &lt;tag&gt; &quot;引用&quot;')
    expect(blocks[0]).not.toContain('\\n')
    expect(html).toContain('完整参数 JSON')
    expect(html).toContain('class="args-raw"')
  })

  it('file_write 超长原文与新内容默认折叠，摘要显示行数和字符数', async () => {
    const oldText = Array.from({ length: 20 }, (_, index) => `原文第 ${index + 1} 行`).join('\n')
    const content = Array.from({ length: 20 }, (_, index) => `新内容第 ${index + 1} 行`).join('\n')
    state.current = request({ input: { path: '.rule/project-charter.md', oldText, content } })

    const html = await render()
    const disclosures = [...html.matchAll(/<details[^>]*class="args-field args-field-long"[^>]*>([\s\S]*?)<\/details>/g)]
    expect(disclosures).toHaveLength(2)
    expect(disclosures[0][1]).toContain('原文')
    expect(disclosures[0][1]).toContain('20 行')
    expect(disclosures[0][1]).toContain(`${Array.from(oldText).length} 字符`)
    expect(disclosures[1][1]).toContain('新内容')
    expect(disclosures[1][1]).toContain('20 行')
    expect(disclosures[1][1]).toContain(`${Array.from(content).length} 字符`)
    expect(html).not.toMatch(/<details[^>]*args-field-long[^>]*\bopen/)
    expect(html).toContain('完整参数 JSON')
  })

  it('通用超长单行参数按字符数折叠，不依赖换行', async () => {
    const command = `echo ${'长'.repeat(900)}`
    state.current = request({ toolName: 'shell_exec', input: { command } })

    const html = await render()
    const disclosure = html.match(/<details[^>]*class="args-field args-field-long"[^>]*>([\s\S]*?)<\/details>/)
    expect(disclosure).not.toBeNull()
    expect(disclosure?.[1]).toContain('命令')
    expect(disclosure?.[1]).toContain(`${Array.from(command).length} 字符`)
    expect(disclosure?.[1]).not.toContain(' 行 · ')
  })

  it.each([
    ['追加', { path: 'a.txt', content: '新增内容', append: true }, '追加到文件末尾'],
    ['局部替换', { path: 'a.txt', oldText: '甲', content: '乙' }, '替换指定原文'],
    ['覆盖', { path: 'a.txt', content: '完整内容' }, '覆盖写入'],
  ])('file_write %s 模式在结构化预览中明确展示，不依赖完整 JSON', async (_mode, input, label) => {
    state.current = request({ input })
    const html = await render()
    expect(html).toContain('写入方式：')
    expect(html).toContain(label)
    expect(html.indexOf(label)).toBeLessThan(html.indexOf('完整参数 JSON'))
  })

  it('JSON 字符串入参先解析再结构化展示，解析失败回退原文', async () => {
    state.current = request({ input: JSON.stringify({ path: 'a.txt', oldText: '甲\n乙', content: '甲\n丙' }) })
    const parsedHtml = await render()
    const blocks = [...parsedHtml.matchAll(/<pre class="args-content"[^>]*>([\s\S]*?)<\/pre>/g)].map(m => m[1])
    expect(blocks).toEqual(['甲\n乙', '甲\n丙'])

    state.current = request({ input: 'not json {' })
    const rawHtml = await render()
    expect(rawHtml).toContain('not json {')
  })

  it('通用多行命令参数也按真实换行展示', async () => {
    state.current = request({ toolName: 'shell_exec', input: { command: 'echo 一\necho 二' } })
    const html = await render()
    expect(html).toMatch(/<span class="tool-name"[^>]*>执行命令<\/span>/)
    expect(html).toMatch(/<pre class="args-content"[^>]*>echo 一\necho 二<\/pre>/)
  })
})
