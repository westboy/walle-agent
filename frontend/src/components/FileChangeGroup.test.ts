// @vitest-environment happy-dom
import { createApp, h, nextTick, type App } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { FileChangeSummary } from '@/composables/messageOutputs'
import FileChangeGroup from './FileChangeGroup.vue'

vi.mock('./FileChangeCard.vue', () => ({
  default: (props: { file: FileChangeSummary; 'hide-label'?: boolean }) => h('div', {
    'data-file': props.file.relativePath,
    'data-hide-label': String(props['hide-label'] === true),
  }),
}))

let app: App | undefined
let host: HTMLDivElement | undefined

afterEach(() => {
  app?.unmount()
  host?.remove()
  app = undefined
  host = undefined
})

function change(relativePath: string, extra: Partial<FileChangeSummary> = {}): FileChangeSummary {
  return {
    relativePath, source: 'file_write', diffState: 'modified', added: 1, removed: 1,
    recorded: true, outsideWorkspace: false, ...extra,
  }
}

function mount(files: FileChangeSummary[]): HTMLDivElement {
  host = document.createElement('div')
  document.body.append(host)
  app = createApp({
    render: () => h(FileChangeGroup, { files, conversationId: 'c', runId: 'r', running: true }),
  })
  app.mount(host)
  return host
}

describe('文件变更组', () => {
  it('多个变更默认收成一条摘要，显示累计增删', () => {
    const root = mount([change('a.ts'), change('b.ts', { added: 2, removed: 0 })])
    expect(root.querySelector('.group-label')?.textContent).toBe('已修改 2 个文件')
    expect(root.querySelector('.diff-count')?.textContent).toContain('+3')
    expect(root.querySelector('.diff-count')?.textContent).toContain('−1')
    expect(root.querySelector('.group-toggle')?.getAttribute('aria-expanded')).toBe('false')
    expect(root.querySelectorAll('[data-file]')).toHaveLength(0)
  })

  it('展开后铺开文件卡片，同态变更隐藏重复状态标签', async () => {
    const root = mount([change('a.ts'), change('b.ts')])
    root.querySelector<HTMLButtonElement>('.group-toggle')!.click()
    await nextTick()
    expect(root.querySelectorAll('[data-file]')).toHaveLength(2)
    expect(Array.from(root.querySelectorAll('[data-hide-label]')).every(node => node.getAttribute('data-hide-label') === 'true')).toBe(true)
  })

  it('混合状态保留逐文件标签，不隐藏新增与修改的区别', async () => {
    const root = mount([change('a.ts'), change('b.ts', { diffState: 'added', added: 1, removed: 0 })])
    expect(root.querySelector('.group-label')?.textContent).toBe('文件变更 · 2 个文件')
    root.querySelector<HTMLButtonElement>('.group-toggle')!.click()
    await nextTick()
    expect(Array.from(root.querySelectorAll('[data-hide-label]')).every(node => node.getAttribute('data-hide-label') === 'false')).toBe(true)
  })

  it('未登记文件使用中性写入摘要，不显示成功状态', () => {
    const root = mount([
      change('a.ts', { recorded: false, diffState: 'unrecorded' }),
      change('b.ts', { recorded: false, diffState: 'unrecorded' }),
    ])
    expect(root.querySelector('.group-label')?.textContent).toBe('已写入 2 个文件')
    expect(root.querySelector('.group-icon.muted')).not.toBeNull()
  })
})
