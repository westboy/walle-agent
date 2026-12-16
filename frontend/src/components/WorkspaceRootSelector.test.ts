import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it, vi } from 'vitest'
import type { WorkspaceRootDTO } from '@/api'
import WorkspaceRootSelector from './WorkspaceRootSelector.vue'

vi.mock('naive-ui', async () => {
  const { defineComponent, h } = await import('vue')
  return {
    NDropdown: defineComponent({
      name: 'NDropdown',
      props: ['options', 'renderLabel'],
      setup(props, { slots }) {
        return () => h('div', { class: 'dropdown-stub' }, [
          slots.default?.(),
          h('div', { class: 'dropdown-options' }, (props.options ?? []).map((option) =>
            option.type === 'divider'
              ? h('hr', { key: option.key })
              : h('div', { key: option.key, class: 'dropdown-option' }, props.renderLabel?.(option) ?? option.label))),
        ])
      },
    }),
  }
})

const roots: WorkspaceRootDTO[] = [
  { id: 'primary', kind: 'primary', displayName: '主工作区', path: '/repo', source: 'primary', status: 'active' },
  { id: 'shared', kind: 'additional', displayName: '共享目录', path: '/shared/readonly', source: 'manual', status: 'active' },
]

async function renderSelector(modelValue = 'primary', loading = false, rootList = roots): Promise<string> {
  const app = createSSRApp({
    render: () => h(WorkspaceRootSelector, { roots: rootList, modelValue, loading }),
  })
  return renderToString(app)
}

describe('工作区根选择器', () => {
  it('使用紧凑自定义触发器替代原生 select', async () => {
    const html = await renderSelector()
    expect(html).not.toContain('<select')
    expect(html).toContain('aria-haspopup="menu"')
    expect(html).toContain('aria-label="目录操作"')
    expect(html).toContain('刷新文件')
    expect(html).toContain('复制目录路径')
    expect(html).toContain('添加只读目录')
    expect(html).toContain('repo')
    expect(html).not.toMatch(/<button[^>]*class="root-trigger"[^>]*title=/)
    expect(html).toContain('root-chevron')
  })

  it('菜单隐藏完整路径并保留目录类型', async () => {
    const html = await renderSelector('shared')
    expect(html).not.toContain('/shared/readonly')
    expect(html).not.toContain('/repo')
    expect(html).toContain('只读')
    expect(html).toContain('共享目录')
    expect(html).toContain('root-menu-item')
    expect(html).toContain('primary-badge')
  })

  it('仅在当前附加根显示撤销操作', async () => {
    const primary = await renderSelector('primary')
    const additional = await renderSelector('shared')
    expect(primary).not.toContain('移除只读目录')
    expect(additional).toContain('移除只读目录')
    expect(additional).toContain('is-compact')
  })

  it('根列表为空时不误显示只读状态', async () => {
    const html = await renderSelector('primary', false, [])
    expect(html).toContain('工作目录')
    expect(html).not.toContain('class="readonly-badge"')
  })
})
