import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it } from 'vitest'
import BrowserNewTab from './BrowserNewTab.vue'

describe('BrowserNewTab', () => {
  it('提供不依赖原生 WebView2 的默认网址入口', async () => {
    const app = createSSRApp({ render: () => h(BrowserNewTab) })
    const html = await renderToString(app)
    expect(html).toContain('aria-label="新标签页"')
    expect(html).toContain('新建网页')
    expect(html).toContain('aria-label="新标签页地址"')
    expect(html).toContain('例如 example.com')
    expect(html).toContain('打开')
  })
})
