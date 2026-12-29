// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, nextTick, type App } from 'vue'
import WorkspaceToggleButton from './WorkspaceToggleButton.vue'

let host: HTMLDivElement
let app: App | undefined

beforeEach(() => {
  host = document.createElement('div')
  document.body.append(host)
})

afterEach(() => {
  app?.unmount()
  host.remove()
})

function mountButton(open: boolean, onToggle: () => void): void {
  app = createApp(WorkspaceToggleButton, { open, onToggle })
  app.mount(host)
}

describe('右侧工作区开关', () => {
  it('收起状态提供可访问的打开入口并触发切换', async () => {
    const onToggle = vi.fn()
    mountButton(false, onToggle)

    const button = host.querySelector('button')
    expect(button).not.toBeNull()
    expect(button?.getAttribute('aria-label')).toBe('打开工作区')
    expect(button?.getAttribute('title')).toBe('打开工作区')
    expect(button?.getAttribute('aria-expanded')).toBe('false')
    expect(button?.getAttribute('aria-controls')).toBe('chat-workspace-panel')
    expect(button?.querySelector('.w-icon')).not.toBeNull()

    button!.click()
    await nextTick()

    expect(onToggle).toHaveBeenCalledOnce()
  })

  it('展开状态沿用同一图标按钮并提供收起语义', () => {
    mountButton(true, vi.fn())

    const button = host.querySelector('button')
    expect(button?.getAttribute('aria-label')).toBe('收起工作区')
    expect(button?.getAttribute('aria-expanded')).toBe('true')
  })
})
