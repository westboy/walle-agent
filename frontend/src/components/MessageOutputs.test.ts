// @vitest-environment happy-dom
import { createApp, createSSRApp, h, nextTick, type App } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { RunFileDTO } from '@/api'
import { messageOutputItems } from '@/composables/messageOutputs'
import MessageOutputs from './MessageOutputs.vue'

const api = vi.hoisted(() => ({
  open: vi.fn(),
  reveal: vi.fn(),
  save: vi.fn(),
  export: vi.fn(),
}))
const workspaceStore = vi.hoisted(() => ({
  open: false,
  activeConversationId: 'store-conversation' as string | null,
  activeTab: undefined,
  openPrimaryFile: vi.fn(),
  openRunDiff: vi.fn(),
  openArtifact: vi.fn(),
}))
vi.mock('@/stores/workspace', () => ({ useWorkspaceStore: () => workspaceStore }))
vi.mock('@/api', () => ({
  FileService: { OpenWorkspaceFile: api.open, RevealWorkspaceFile: api.reveal, ExportWorkspaceFile: api.export },
  Dialogs: { SaveFile: api.save },
}))

let app: App | undefined
let host: HTMLDivElement | undefined

beforeEach(() => {
  vi.clearAllMocks()
  api.open.mockResolvedValue(undefined)
  api.reveal.mockResolvedValue(undefined)
  api.save.mockResolvedValue('')
  api.export.mockResolvedValue(undefined)
  workspaceStore.open = false
  workspaceStore.activeConversationId = 'store-conversation'
})

afterEach(() => {
  app?.unmount()
  app = undefined
  host?.remove()
  host = undefined
})

function generatedFile(relativePath: string, source: RunFileDTO['source'] = 'document_render'): RunFileDTO {
  return {
    source, relativePath, workspacePath: '/repo', outsideWorkspace: false,
    createdAt: '', diffState: 'added', added: 1, removed: 0, undoState: 'available',
  }
}

function renderOutputs(files: RunFileDTO[], props: Record<string, unknown> = {}): Promise<string> {
  return renderToString(createSSRApp({
    render: () => h(MessageOutputs, { items: messageOutputItems(files, []), runId: 'run', ...props }),
  }))
}

function mountOutputs(files: RunFileDTO[], props: Record<string, unknown> = {}): HTMLDivElement {
  host = document.createElement('div')
  document.body.append(host)
  app = createApp({
    render: () => h(MessageOutputs, { items: messageOutputItems(files, []), runId: 'run', ...props }),
  })
  app.mount(host)
  return host
}

function renderedRoot(html: string): HTMLDivElement {
  const root = document.createElement('div')
  root.innerHTML = html
  return root
}

describe('消息文件清单', () => {
  it('显示撤销入口与过期状态，全部处理后不再提供撤销按钮', async () => {
    const render = (state: string) => {
      const files = [state, 'expired'].map((undoState, i) => ({
        source: 'file_write', relativePath: i + '.ts', workspacePath: '/repo', outsideWorkspace: false,
        createdAt: '', diffState: 'modified', added: 1, removed: 1, undoState,
      }))
      return renderToString(createSSRApp({ render: () => h(MessageOutputs, { items: messageOutputItems(files, []), runId: 'r' }) }))
    }
    expect(await render('available')).toContain('撤销本轮')
    const done = await render('undone')
    expect(done).not.toContain('撤销本轮')
    expect(done).toContain('已撤销')
    expect(done).toContain('撤销已过期')
    expect(done).toContain('查看变更')
    const conflict = await render('conflict')
    expect(conflict).toContain('文件已变化')
    expect(conflict).toContain('不能自动撤销')
    expect(conflict).not.toContain('撤销本轮')
    expect(conflict).toContain('查看变更')
  })

  it('只在差异类型完整时统计新增或修改文件', async () => {
    const items = messageOutputItems([{
      source: 'file_write', relativePath: 'unknown.txt', workspacePath: '/repo', outsideWorkspace: false,
      createdAt: '', diffState: '',
    }], [])
    const html = await renderToString(createSSRApp({ render: () => h(MessageOutputs, { items, runId: 'run' }) }))
    expect(html).toContain('已写入 1 个文件')
    expect(html).not.toContain('新增/修改')
  })

  it('归并重复路径，最多展示五行，交付物和固定版本只显示一次', async () => {
    const files = ['a.md', 'a.md', 'b.ts', 'c.py', 'd.go', 'e.css', 'f.html', 'table.csv'].map(relativePath => ({
      source: 'file_write', relativePath, workspacePath: '/repo', outsideWorkspace: false,
      createdAt: '', diffState: 'modified', added: 2, removed: 1,
    }))
    const artifacts = [1, 2].map(version => ({
      artifactId: 'report', conversationId: 'c', title: '报告', type: 'markdown', createdAt: '', version,
    }))
    const items = messageOutputItems(files, artifacts)
    const html = await renderToString(createSSRApp({ render: () => h(MessageOutputs, { items, runId: 'run' }) }))
    expect(html).toContain('新增/修改 6 个文件')
    expect(html).toContain('新增 12 行，删除 6 行')
    expect(html.match(/class="change-file"/g)).toHaveLength(5)
    expect(html).not.toContain('f.html')
    expect(html).toContain('展开其余 1 个文件')
    expect(html.match(/class="message-output"/g)).toHaveLength(2)
    expect(html).toContain('table.csv')
    expect(html).toContain('v2')
    expect(html).not.toContain('v1 ·')
  })
})

describe('document_render 交付物卡片', () => {
  it.each([
    ['output/report.docx', 'Word'],
    ['output/matrix.xlsx', 'Sheet'],
  ])('为 %s 显示紧凑文件行与更多菜单，不显示撤销或变更状态', async (relativePath, label) => {
    const html = await renderOutputs([generatedFile(relativePath)], { conversationId: null })
    expect(html).toContain(relativePath)
    expect(html).toContain(label)
    expect(html).toContain('另存为')
    expect(html).toContain('在文件夹中')
    expect(html).toContain(`aria-label="更多操作 ${relativePath}"`)
    expect(html.match(/class="output-menu-trigger"/g)).toHaveLength(1)
    expect(html).not.toContain('>撤销<')
    expect(html).not.toContain('撤销本轮')
    expect(html).not.toContain('无快照')
    expect(html).not.toContain('查看变更')
    expect(renderedRoot(html).querySelector('button button')).toBeNull()
  })

  it('为 document_render Markdown 保留右侧预览，同时提供另存与定位', async () => {
    const html = await renderOutputs([generatedFile('output/report.md')])
    expect(html).toContain('Markdown')
    expect(html).toContain('另存为')
    expect(html).toContain('在文件夹中')
    expect(html).not.toContain('查看变更')
    expect(html).not.toContain('>撤销<')
  })

  it('长文件名只显示 basename，完整路径保留在标题提示中', async () => {
    const relativePath = `output/${'很长的季度总结报告文件名-'.repeat(6)}最终版.docx`
    const root = renderedRoot(await renderOutputs([generatedFile(relativePath)]))
    const title = root.querySelector('.output-title')
    expect(title?.textContent).toBe(relativePath.split('/').pop())
    expect(title?.getAttribute('title')).toBe(relativePath)
    expect(root.querySelector('.outputs-heading')?.textContent).toContain('本次生成')
    expect(root.querySelector('.output-menu')?.getAttribute('style')).toContain('display:none')
  })

  it('更多菜单支持点击外部与 Escape 关闭', async () => {
    const mounted = mountOutputs([generatedFile('output/report.docx')], { conversationId: 'conversation-1' })
    const trigger = mounted.querySelector<HTMLButtonElement>('.output-menu-trigger')!
    trigger.click()
    await nextTick()
    expect(trigger.getAttribute('aria-expanded')).toBe('true')
    document.body.click()
    await nextTick()
    expect(trigger.getAttribute('aria-expanded')).toBe('false')
    trigger.click()
    await nextTick()
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await nextTick()
    expect(trigger.getAttribute('aria-expanded')).toBe('false')
  })

  it('与 file_write 文本变更混排时只显示一次查看变更，Word 卡片无撤销', async () => {
    const html = await renderOutputs([
      generatedFile('src/index.ts', 'file_write'),
      generatedFile('output/report.docx'),
    ])
    expect(html.match(/查看变更/g)).toHaveLength(1)
    const root = renderedRoot(html)
    const delivery = root.querySelector('.message-outputs .delivery')
    expect(delivery?.querySelector('.output-title')?.getAttribute('title')).toBe('output/report.docx')
    expect(delivery?.querySelectorAll('.output-menu-trigger')).toHaveLength(1)
    expect(delivery?.querySelector('.undo')).toBeNull()
    expect(delivery?.textContent).not.toContain('无快照')
  })

  it('保持多根 fragment，不添加包裹元素，空会话 ID 可安全回退渲染', async () => {
    const root = renderedRoot(await renderOutputs([generatedFile('output/report.docx')], { conversationId: null }))
    expect(root.children).toHaveLength(1)
    expect(root.firstElementChild?.tagName).toBe('UL')
    expect(root.firstElementChild?.classList.contains('message-outputs')).toBe(true)

    const mixed = renderedRoot(await renderOutputs([
      generatedFile('src/index.ts', 'file_write'),
      generatedFile('output/report.docx'),
    ]))
    expect(Array.from(mixed.children).map(element => element.tagName)).toEqual(['SECTION', 'UL'])
  })

  it('读取错误仍与原 v-if/v-else-if 分支互斥', async () => {
    const root = renderedRoot(await renderOutputs([generatedFile('output/report.docx')], { error: 'load failed' }))
    expect(root.children).toHaveLength(1)
    expect(root.firstElementChild?.classList.contains('message-outputs-error')).toBe(true)
    expect(root.querySelector('ul')).toBeNull()
    expect(root.querySelector('section')).toBeNull()
    expect(root.textContent).toContain('重试')
  })
})

describe('交付物动作交互', () => {
  it('Markdown 主打开仍只调用右侧预览', async () => {
    const mounted = mountOutputs([generatedFile('output/report.md')], { conversationId: 'conversation-1' })
    mounted.querySelector<HTMLButtonElement>('button.message-output')?.click()
    await vi.waitFor(() => expect(workspaceStore.openPrimaryFile).toHaveBeenCalledExactlyOnceWith('output/report.md'))
    expect(api.open).not.toHaveBeenCalled()
  })

  it('异步主打开期间禁用按钮并防止重复发起', async () => {
    let finishOpen!: () => void
    api.open.mockImplementation(() => new Promise<void>(resolve => { finishOpen = resolve }))
    const mounted = mountOutputs([generatedFile('output/report.docx')], { conversationId: 'conversation-1' })
    const button = mounted.querySelector<HTMLButtonElement>('button.message-output')!
    button.click()
    await nextTick()
    expect(button.disabled).toBe(true)
    button.click()
    expect(api.open).toHaveBeenCalledExactlyOnceWith('conversation-1', 'output/report.docx')
    finishOpen()
    await vi.waitFor(() => expect(button.disabled).toBe(false))
  })

  it('另存为对话框期间防连点，成功后更多菜单显示已导出状态', async () => {
    let finishDialog!: (target: string) => void
    api.save.mockImplementation(() => new Promise<string>(resolve => { finishDialog = resolve }))
    const mounted = mountOutputs([generatedFile('output/report.docx')], { conversationId: 'conversation-1' })
    const trigger = mounted.querySelector<HTMLButtonElement>('.output-menu-trigger')!
    trigger.click()
    await nextTick()
    const exportButton = mounted.querySelector<HTMLButtonElement>('[data-action="export"]')!
    exportButton.click()
    await nextTick()
    expect(exportButton.textContent).toContain('导出中…')
    expect(exportButton.disabled).toBe(true)
    expect(mounted.querySelector<HTMLButtonElement>('button.message-output')?.disabled).toBe(true)
    exportButton.click()
    expect(api.save).toHaveBeenCalledOnce()
    finishDialog('C:\\exports\\copy.docx')
    await vi.waitFor(() => expect(trigger.classList.contains('is-exported')).toBe(true))
    expect(api.export).toHaveBeenCalledExactlyOnceWith('conversation-1', 'output/report.docx', 'C:\\exports\\copy.docx')
  })

  it('显式会话 ID 为空时定位回退到 store 会话', async () => {
    const mounted = mountOutputs([generatedFile('output/report.docx')], { conversationId: null })
    mounted.querySelector<HTMLButtonElement>('.output-menu-trigger')?.click()
    await nextTick()
    mounted.querySelector<HTMLButtonElement>('[data-action="reveal"]')?.click()
    await vi.waitFor(() => expect(api.reveal).toHaveBeenCalledExactlyOnceWith('store-conversation', 'output/report.docx'))
  })

  it('动作失败作为列表后的第四个根节点显示，不打断变更分支', async () => {
    api.open.mockRejectedValue(new Error('C:\\secret\\report.docx'))
    const mounted = mountOutputs([
      generatedFile('src/index.ts', 'file_write'),
      generatedFile('output/report.docx'),
    ], { conversationId: 'conversation-1' })
    mounted.querySelector<HTMLButtonElement>('button.message-output')?.click()
    await vi.waitFor(() => expect(mounted.querySelector('[role="alert"]')?.textContent)
      .toContain('无法打开文件：请确认已安装对应文档程序，或在右侧文件树中定位后手动打开。'))
    expect(Array.from(mounted.children).map(element => element.tagName)).toEqual(['SECTION', 'UL', 'P'])
    expect(mounted.lastElementChild?.getAttribute('role')).toBe('alert')
    expect(mounted.textContent).not.toContain('secret')
  })
})
