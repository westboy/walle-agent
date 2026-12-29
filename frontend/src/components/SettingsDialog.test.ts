import { createPinia } from 'pinia'
import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import NaiveUI, { NMessageProvider } from 'naive-ui'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { aboutHelpText, helpRepositoryUrl } from '@/composables/useHelpMenu'
import { settingsEntries, settingsGroups, useSettingsDialog, type SettingsCategory } from '@/composables/useSettingsDialog'
import SettingsDialog from './SettingsDialog.vue'

vi.hoisted(() => { vi.stubEnv('WALLE_APP_VERSION', '1.2.3-test') })
vi.mock('@/api', () => ({}))
vi.mock('@wailsio/runtime', () => ({}))
vi.mock('@/composables/useTheme', () => ({ useTheme: () => ({ mode: 'system' }) }))
vi.mock('./WalleLogo.vue', () => ({ default: () => null }))

async function renderSettings(category?: SettingsCategory) {
  useSettingsDialog().open(category)
  const app = createSSRApp({
    render: () => h(NMessageProvider, null, { default: () => h(SettingsDialog) }),
  })
  app.use(createPinia())
  app.use(NaiveUI)
  app.component('n-modal', (_, { attrs, slots }) => attrs.show ? h('div', slots.default?.()) : null)
  app.component('n-button', (_, { attrs, slots }) => h('button', { title: attrs.title }, slots.default?.()))
  app.component('n-select', () => null)
  app.component('n-date-picker', () => null)
  return renderToString(app)
}

describe('设置导航', () => {
  afterEach(() => useSettingsDialog().close())

  it('默认打开通用，关于 walle 独立于五个设置分组', async () => {
    const html = await renderSettings()
    expect(html).toContain('>通用</h2>')
    expect(settingsGroups.map(group => [group.label, ...group.items.map(item => item.label)])).toEqual([
      ['应用', '通用', '桌面伙伴', '附件存储', '日志与诊断'],
      ['模型', '模型供应商', '模型偏好', '用量与费用'],
      ['智能体', '能力预设', '会话设置', '跨对话记忆', '知识库'],
      ['扩展', '技能', '插件', '外部工具（MCP）'],
      ['连接', '外部连接'],
    ])
    const [groups, footer] = html.split('class="settings-nav-footer"')
    expect(groups).not.toContain('关于 walle')
    expect(footer.split('</nav>')[0]).toContain('关于 walle')
    expect(new Set(settingsEntries.map(item => item.key)).size).toBe(16)
  })

  it('逐项直达后，选中项与实际页面标题一致', async () => {
    for (const item of settingsEntries) {
      const html = await renderSettings(item.key)
      const selected = html.split('</button>').filter(button => button.includes('aria-current="page"'))
      expect(selected).toHaveLength(1)
      expect(selected[0]).toContain(`>${item.label}</span>`)
      expect(html).toContain(`>${item.label}</h2>`)
    }
  })

  it('会话设置管理长对话压缩和摘要，模型偏好只管理备用模型', async () => {
    const session = await renderSettings('session')
    const model = await renderSettings('behavior')
    for (const label of ['自动压缩长对话', '保留原文的轮数', '开始压缩的 Token 数', '生成摘要的模型']) {
      expect(session).toContain(label)
      expect(model).not.toContain(label)
    }
    expect(session).not.toContain('自动切换备用模型')
    expect(model).toContain('自动切换备用模型')
  })

  it('附件存储页只配置本地目录，不展示后端状态说明', async () => {
    const html = await renderSettings('storage')
    for (const label of ['本地目录', '测试目录', '保存配置']) {
      expect(html).toContain(label)
    }
    expect(html).not.toContain('存储后端')
    expect(html).not.toContain('S3')
    expect(html).toContain('历史附件仍从各自记录的原目录读取')
  })

  it('关于页和帮助菜单展示相同的桌面版本与项目主页', async () => {
    const html = await renderSettings('about')
    expect(html).toContain('当前版本 1.2.3-test')
    expect(html.split('</nav>')[0]).toContain('v1.2.3-test')
    expect(html).toContain(helpRepositoryUrl)
    expect(aboutHelpText()).toContain('walle v1.2.3-test')
    expect(aboutHelpText()).toContain(helpRepositoryUrl)
  })
})
