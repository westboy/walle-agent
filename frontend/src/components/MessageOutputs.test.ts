import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it, vi } from 'vitest'
import { messageOutputItems } from '@/composables/messageOutputs'
import MessageOutputs from './MessageOutputs.vue'

vi.mock('@/stores/workspace', () => ({ useWorkspaceStore: () => ({ open: false }) }))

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
