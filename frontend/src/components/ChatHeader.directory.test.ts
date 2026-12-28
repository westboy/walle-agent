// @vitest-environment happy-dom
import { createApp, defineComponent, h, nextTick, type App, type VNodeChild } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { DirectoryMenuOption } from '@/composables/directoryMenu'
import ChatHeader from './ChatHeader.vue'

const state = vi.hoisted(() => ({
  getApps: vi.fn(),
  openTarget: vi.fn(),
  openEditor: vi.fn(),
  error: vi.fn(),
  success: vi.fn(),
}))

vi.mock('naive-ui', () => ({
  useMessage: () => ({ error: state.error, success: state.success }),
}))
vi.mock('@/api', () => ({
  FileService: {
    GetWorkspaceExternalApps: state.getApps,
    OpenWorkspaceTarget: state.openTarget,
    OpenWorkspaceInCodeEditor: state.openEditor,
  },
  System: { IsWindows: () => true, IsMac: () => false, IsLinux: () => false },
}))
vi.mock('./TaskSummaryButton.vue', () => ({ default: { render: () => null } }))
vi.mock('./WorkspaceTabs.vue', () => ({ default: { render: () => null } }))

const DirectoryDropdownStub = defineComponent({
  name: 'DirectoryDropdownStub',
  props: {
    show: Boolean,
    options: { type: Array, default: () => [] },
    renderIcon: { type: Function, default: undefined },
  },
  emits: ['update:show', 'select'],
  setup(props, { slots, emit }) {
    return () => h('div', { class: 'directory-dropdown-stub' }, [
      h('div', {
        class: 'directory-dropdown-trigger',
        onClick: () => emit('update:show', !props.show),
      }, slots.default?.()),
      props.show
        ? h('div', { class: 'directory-menu', role: 'menu' }, (props.options as DirectoryMenuOption[])
          .filter((option) => option.type !== 'divider')
          .map((option) => h('button', {
            type: 'button',
            role: 'menuitem',
            title: option.props?.title,
            onClick: () => emit('select', option.key),
          }, [
            props.renderIcon?.(option) as VNodeChild,
            h('span', option.label),
          ])))
        : null,
    ])
  },
})

let app: App | undefined
let container: HTMLDivElement

beforeEach(() => {
  vi.clearAllMocks()
  state.getApps.mockResolvedValue({
    editor: 'notepad',
    terminal: 'Windows Terminal',
    codeEditor: { id: 'goland', label: 'GoLand', icon: 'data:image/png;base64,AAAA', language: 'Go' },
    codeEditors: [
      { id: 'goland', label: 'GoLand', icon: 'data:image/png;base64,AAAA', language: 'Go' },
      { id: 'zed', label: 'Zed', icon: 'data:image/png;base64,BBBB' },
    ],
  })
  state.openTarget.mockResolvedValue(undefined)
  state.openEditor.mockResolvedValue(undefined)
  container = document.createElement('div')
  document.body.append(container)
})

afterEach(() => {
  app?.unmount()
  app = undefined
  container.remove()
})

function mountHeader(overrides: Record<string, unknown> = {}): void {
  app = createApp(ChatHeader, {
    projectName: 'walle-agent',
    conversationTitle: '测试对话',
    directoryLabel: '默认工作区',
    directoryTooltip: 'F:/workspace',
    directoryPath: 'F:/workspace',
    conversationId: 'conversation-1',
    workspaceOpen: false,
    workspaceVisible: false,
    narrow: false,
    ...overrides,
  })
  app.component('NDropdown', DirectoryDropdownStub)
  app.mount(container)
}

async function flush(): Promise<void> {
  await nextTick()
  await Promise.resolve()
  await nextTick()
}

function menuButton(label: string): HTMLButtonElement | undefined {
  return Array.from(container.querySelectorAll<HTMLButtonElement>('.directory-menu [role="menuitem"]'))
    .find((button) => button.textContent?.trim() === label)
}

describe('代码编辑器拆分按钮', () => {
  it('显示推荐编辑器的真实图标和独立下拉箭头，初始不展开菜单', async () => {
    mountHeader()
    await flush()
    const primary = container.querySelector<HTMLButtonElement>('.directory-primary')
    const more = container.querySelector<HTMLButtonElement>('.directory-more')
    const icon = primary?.querySelector<HTMLImageElement>('.directory-editor-icon')

    expect(container.querySelectorAll<HTMLButtonElement>('.directory')).toHaveLength(2)
    expect(state.getApps).toHaveBeenCalledTimes(1)
    expect(state.getApps).toHaveBeenCalledWith('conversation-1')
    expect(icon?.getAttribute('src')).toBe('data:image/png;base64,AAAA')
    expect(icon?.alt).toBe('')
    expect(primary?.querySelector('svg')).toBeNull()
    expect(primary?.hasAttribute('aria-haspopup')).toBe(false)
    expect(more?.getAttribute('aria-haspopup')).toBe('menu')
    expect(more?.getAttribute('aria-expanded')).toBe('false')
    expect(more?.querySelector('.directory-chevron')).not.toBeNull()
    expect(container.querySelector('.directory-menu')).toBeNull()
  })

  it('点击主按钮直接打开推荐编辑器且不展开菜单', async () => {
    mountHeader()
    await flush()
    container.querySelector<HTMLButtonElement>('.directory-primary')?.click()
    await flush()

    expect(state.openEditor).toHaveBeenCalledWith('conversation-1', 'goland')
    expect(state.openTarget).not.toHaveBeenCalled()
    expect(container.querySelector('.directory-menu')).toBeNull()
    expect(container.querySelector<HTMLButtonElement>('.directory-primary')?.title).toContain('用 GoLand 打开')
    expect(container.querySelector<HTMLButtonElement>('.directory-primary')?.title).toContain('F:/workspace')
  })

  it('点击箭头只展开更多菜单，不启动外部程序', async () => {
    mountHeader()
    await flush()
    const more = container.querySelector<HTMLButtonElement>('.directory-more')
    more?.click()
    await flush()

    expect(more?.getAttribute('aria-expanded')).toBe('true')
    expect(state.openEditor).not.toHaveBeenCalled()
    expect(state.openTarget).not.toHaveBeenCalled()
    expect(Array.from(container.querySelectorAll('.directory-menu [role="menuitem"]'))
      .map((button) => button.textContent?.trim())).toEqual([
      'GoLand', 'Zed', 'File Explorer', 'Windows Terminal', 'Git Bash', '复制路径',
    ])
    expect(menuButton('GoLand')?.querySelector('img')?.getAttribute('src')).toBe('data:image/png;base64,AAAA')
    expect(menuButton('GoLand')?.title).toBe('按 Go 项目推荐')
    expect(menuButton('Zed')?.querySelector('img')?.getAttribute('src')).toBe('data:image/png;base64,BBBB')

    more?.click()
    await flush()
    expect(more?.getAttribute('aria-expanded')).toBe('false')
    expect(container.querySelector('.directory-menu')).toBeNull()
  })

  it('从菜单选择其他编辑器时打开对应编辑器并关闭菜单', async () => {
    mountHeader()
    await flush()
    container.querySelector<HTMLButtonElement>('.directory-more')?.click()
    await flush()
    menuButton('Zed')?.click()
    await flush()

    expect(state.openEditor).toHaveBeenCalledWith('conversation-1', 'zed')
    expect(state.openTarget).not.toHaveBeenCalled()
    expect(container.querySelector('.directory-menu')).toBeNull()
  })

  it('菜单中的终端入口仍按会话目录打开', async () => {
    mountHeader()
    await flush()
    container.querySelector<HTMLButtonElement>('.directory-more')?.click()
    await flush()
    menuButton('Windows Terminal')?.click()
    await flush()

    expect(state.openTarget).toHaveBeenCalledWith('conversation-1', 'terminal')
    expect(state.openEditor).not.toHaveBeenCalled()
    expect(container.querySelector('.directory-menu')).toBeNull()
  })

  it('推荐编辑器没有图标时主按钮回退到内置代码图标', async () => {
    state.getApps.mockResolvedValue({
      editor: 'notepad',
      terminal: '',
      codeEditor: { id: 'zed', label: 'Zed', icon: '', language: '' },
      codeEditors: [{ id: 'zed', label: 'Zed', icon: '' }],
    })
    mountHeader()
    await flush()
    const primary = container.querySelector<HTMLButtonElement>('.directory-primary')

    expect(primary?.querySelector('.directory-editor-icon')).toBeNull()
    expect(primary?.querySelector('svg')).not.toBeNull()
  })

  it('没有推荐代码编辑器时回退到默认文本编辑器', async () => {
    state.getApps.mockResolvedValue({ editor: 'notepad', terminal: '', codeEditor: null, codeEditors: [] })
    mountHeader()
    container.querySelector<HTMLButtonElement>('.directory-primary')?.click()
    await flush()

    expect(state.openTarget).toHaveBeenCalledWith('conversation-1', 'editor')
    expect(state.openEditor).not.toHaveBeenCalled()
  })

  it('未绑定工作目录时两个按钮都禁用且不读取应用', async () => {
    mountHeader({ directoryPath: '', conversationId: null })
    const primary = container.querySelector<HTMLButtonElement>('.directory-primary')
    const more = container.querySelector<HTMLButtonElement>('.directory-more')

    expect(primary?.disabled).toBe(true)
    expect(more?.disabled).toBe(true)
    primary?.click()
    more?.click()
    await flush()

    expect(state.getApps).not.toHaveBeenCalled()
    expect(state.openEditor).not.toHaveBeenCalled()
    expect(state.openTarget).not.toHaveBeenCalled()
  })

  it('后台预读失败不弹错，用户点击后提示且不启动外部程序', async () => {
    state.getApps.mockRejectedValue(new Error('读取失败'))
    mountHeader()
    await flush()

    expect(state.error).not.toHaveBeenCalled()
    expect(state.openEditor).not.toHaveBeenCalled()
    expect(state.openTarget).not.toHaveBeenCalled()

    container.querySelector<HTMLButtonElement>('.directory-primary')?.click()
    await flush()

    expect(state.error).toHaveBeenCalled()
    expect(state.openEditor).not.toHaveBeenCalled()
    expect(state.openTarget).not.toHaveBeenCalled()
  })
})
