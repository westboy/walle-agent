import { createSSRApp } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it } from 'vitest'
import type { ConversationTaskDTO } from '@/api'
import TaskWorkspaceNotice from './TaskWorkspaceNotice.vue'

async function renderNotice(workspaceNotice?: ConversationTaskDTO['workspaceNotice']): Promise<string> {
  const app = createSSRApp(TaskWorkspaceNotice, {
    task: { workspaceNotice } as ConversationTaskDTO,
  })
  return renderToString(app)
}

describe('任务工作区同步通知', () => {
  it('没有恢复记录时不渲染通知', async () => {
    const html = await renderNotice()
    expect(html).not.toContain('工作区已同步')
  })

  it('展示同步摘要和具体文件路径', async () => {
    const html = await renderNotice({
      summary: '检测到工作区外部变化，已按当前现场重建恢复基线',
      reconciledAt: '2026-12-15T09:54:14Z',
      changes: [{ kind: 'file_modified', path: 'frontend/src/App.vue' }],
    })
    expect(html).toContain('aria-label="工作区同步通知"')
    expect(html).toContain('工作区已同步')
    expect(html).toContain('检测到工作区外部变化，已按当前现场重建恢复基线')
    expect(html).toMatch(/<code[^>]*>frontend\/src\/App\.vue<\/code>/)
    expect(html).toContain('内容已变化')
  })

  it('仅去重完全相同的类型和路径并保留首次记录', async () => {
    const html = await renderNotice({
      summary: '检测到工作区外部变化，已按当前现场重建恢复基线',
      reconciledAt: '2026-12-15T09:54:14Z',
      changes: [
        { kind: 'file_modified', path: 'frontend/src/App.vue' },
        { kind: 'git' },
        { kind: 'file_modified', path: 'frontend/src/App.vue' },
        { kind: 'file_modified', path: 'frontend/src/Main.vue' },
      ],
    })
    expect((html.match(/frontend\/src\/App\.vue/g) ?? []).length).toBe(1)
    expect((html.match(/frontend\/src\/Main\.vue/g) ?? []).length).toBe(1)
    expect(html).toContain('Git 分支或 HEAD 已变化')
    expect(html.indexOf('frontend/src/App.vue')).toBeLessThan(html.indexOf('Git 分支或 HEAD 已变化'))
    expect(html.indexOf('Git 分支或 HEAD 已变化')).toBeLessThan(html.indexOf('frontend/src/Main.vue'))
  })

  it('同一路径的不同变化类型分别展示类型标签', async () => {
    const html = await renderNotice({
      summary: '检测到工作区外部变化，已按当前现场重建恢复基线',
      reconciledAt: '2026-12-15T09:54:14Z',
      changes: [
        { kind: 'file_modified', path: 'frontend/src/App.vue' },
        { kind: 'worktree', path: 'frontend/src/App.vue' },
        { kind: 'file_type_changed', path: 'frontend/src/App.vue' },
      ],
    })
    expect((html.match(/frontend\/src\/App\.vue/g) ?? []).length).toBe(3)
    expect(html).toContain('内容已变化')
    expect(html).toContain('工作树内容已变化')
    expect(html).toContain('文件类型已变化')
  })

  it('无路径变化展示对应的工作区状态文案', async () => {
    const html = await renderNotice({
      summary: '工作区复核通过',
      reconciledAt: '2026-12-15T09:54:14Z',
      changes: [
        { kind: 'git' },
        { kind: 'index' },
        { kind: 'baseline_changed' },
        { kind: 'rechecked' },
        { kind: 'other' },
      ],
    })
    expect(html).toContain('Git 分支或 HEAD 已变化')
    expect(html).toContain('暂存区已变化')
    expect(html).toContain('工作区基线已更新')
    expect(html).toContain('工作区状态已更新')
  })
})
