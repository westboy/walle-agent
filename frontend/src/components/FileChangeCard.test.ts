// @vitest-environment happy-dom
import { createApp, h, nextTick, type App } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { FileChangeSummary } from '@/composables/messageOutputs'
import FileChangeCard from './FileChangeCard.vue'

const workspace = vi.hoisted(() => ({ openPrimaryFile: vi.fn(), openRunDiff: vi.fn() }))
vi.mock('@/stores/workspace', () => ({ useWorkspaceStore: () => workspace }))
vi.mock('./DiffBody.vue', () => ({ default: () => h('div', '差异正文') }))
vi.mock('@/api', () => ({
  FileService: { OpenWorkspaceFile: vi.fn(), RevealWorkspaceFile: vi.fn(), ExportWorkspaceFile: vi.fn() },
  Dialogs: { SaveFile: vi.fn() },
}))

let app: App | undefined
let host: HTMLDivElement | undefined

beforeEach(() => {
  vi.clearAllMocks()
})

afterEach(() => {
  app?.unmount()
  host?.remove()
  app = undefined
  host = undefined
})

function change(extra: Partial<FileChangeSummary> = {}): FileChangeSummary {
  return {
    relativePath: 'src/a.ts', source: 'file_write', diffState: 'modified', added: 2, removed: 1,
    recorded: true, outsideWorkspace: false, ...extra,
  }
}

function mount(file: FileChangeSummary, running = true, onUndo?: (path: string) => void): HTMLDivElement {
  host = document.createElement('div')
  document.body.append(host)
  app = createApp({ render: () => h(FileChangeCard, { conversationId: 'c', runId: 'r', file, running, onUndo }) })
  app.mount(host)
  return host
}

describe('文件变更卡片', () => {
  it('单行展示文件名与目录，完整路径保留在标题提示中', () => {
    const root = mount(change({ relativePath: 'frontend/src/composables/messageOutputs.ts' }))
    expect(root.querySelector('.change-name')?.textContent).toBe('messageOutputs.ts')
    expect(root.querySelector('.change-dir')?.textContent).toBe('frontend/src/composables/')
    expect(root.querySelector('button.change-toggle')?.getAttribute('title'))
      .toBe('frontend/src/composables/messageOutputs.ts')
  })

  it('组内同态变更可隐藏重复状态标签，文件名与差异仍保留', () => {
    const root = mount(change())
    expect(root.querySelector('.change-label')?.textContent).toBe('已修改')
    app?.unmount()
    host?.remove()

    host = document.createElement('div')
    document.body.append(host)
    app = createApp({ render: () => h(FileChangeCard, { conversationId: 'c', runId: 'r', file: change(), running: true, hideLabel: true }) })
    app.mount(host)
    expect(host.querySelector('.change-label')).toBeNull()
    expect(host.querySelector('.change-name')?.textContent).toBe('a.ts')
    expect(host.querySelector('.diff-count')?.textContent).toContain('+2')
  })

  it('默认不加载差异，点击行后才挂载差异组件', async () => {
    const root = mount(change())
    expect(root.querySelector('.diff-panel')).toBeNull()
    const toggle = root.querySelector<HTMLButtonElement>('button.change-toggle')!
    expect(toggle.getAttribute('aria-expanded')).toBe('false')
    toggle.click()
    await nextTick()
    expect(toggle.getAttribute('aria-expanded')).toBe('true')
    expect(root.querySelector('.diff-panel')?.textContent).toContain('差异正文')
  })

  it('未登记文件只提示一次降级状态，不提供差异、撤销和结束后可撤销承诺', () => {
    const root = mount(change({ diffState: 'unrecorded', recorded: false, added: 0, removed: 0 }))
    expect(root.querySelector('.file-change')?.classList.contains('warning')).toBe(false)
    expect(root.textContent).toContain('变更记录暂不可用')
    expect(root.textContent).not.toContain('文件内容不受影响')
    expect(root.textContent).not.toContain('查看差异')
    expect(root.textContent).not.toContain('在变更中查看')
    expect(root.textContent).not.toContain('撤销')
    expect(root.textContent).toContain('打开文件')
    expect(root.querySelector('button.change-toggle')).toBeNull()
  })

  it('内容未变化只显示一次状态，不重复说明也不提供无差异的变更入口', () => {
    const root = mount(change({ diffState: 'unchanged', added: 0, removed: 0 }))
    expect(root.textContent).toContain('内容未变化')
    expect(root.textContent).not.toContain('本轮写入后文件内容没有变化')
    expect(root.textContent).not.toContain('查看差异')
    expect(root.textContent).not.toContain('在变更中查看')
    expect(root.textContent).not.toContain('撤销')
    expect(root.textContent).toContain('打开文件')
  })

  it('运行中不显示撤销，终态可撤销时在行尾提供撤销入口', () => {
    const running = mount(change({ undoState: 'available' }))
    expect(running.textContent).not.toContain('撤销')
    app?.unmount()
    host?.remove()

    const paths: string[] = []
    const done = mount(change({ undoState: 'available' }), false, path => paths.push(path))
    const undo = done.querySelector<HTMLButtonElement>('.change-link.undo')!
    expect(undo.textContent).toContain('撤销')
    undo.click()
    expect(paths).toEqual(['src/a.ts'])
  })

  it('展开后提供打开文件与跳转变更审阅，复用工作区动作', async () => {
    const root = mount(change())
    root.querySelector<HTMLButtonElement>('button.change-toggle')!.click()
    await nextTick()
    const buttons = Array.from(root.querySelectorAll<HTMLButtonElement>('.change-actions button'))
    buttons.find(button => button.textContent?.includes('打开文件'))!.click()
    await nextTick()
    expect(workspace.openPrimaryFile).toHaveBeenCalledWith('src/a.ts')
    buttons.find(button => button.textContent?.includes('在变更中查看'))!.click()
    expect(workspace.openRunDiff).toHaveBeenCalledWith('r', 'src/a.ts')
  })
})
