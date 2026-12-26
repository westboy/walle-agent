import { createSSRApp } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it } from 'vitest'
import ModelRetryNotice from './ModelRetryNotice.vue'

describe('ModelRetryNotice', () => {
  it('默认收起为中性过程记录，展开项使用标准中文原因且不暴露英文原文', async () => {
    const app = createSSRApp(ModelRetryNotice, {
      entries: [
        { id: 'r1', attempt: 1, code: 'provider_rate_limit', error: '429 too many requests' },
        { id: 'r2', attempt: 2, code: '', error: 'timeout while dialing tcp 10.0.0.1:443' },
      ],
    })
    const html = await renderToString(app)
    expect(html).toContain('<details')
    expect(html).not.toContain('<details open')
    expect(html).not.toContain('open=""')
    expect(html).toContain('过程记录 · 已自动重试模型请求 2 次')
    expect(html).toContain('请求过于频繁，请稍后重试。')
    expect(html).toContain('模型请求暂时失败，已自动重试。')
    expect(html).not.toContain('429 too many requests')
    expect(html).not.toContain('timeout while dialing')
  })

  it('无重试记录时不渲染', async () => {
    const app = createSSRApp(ModelRetryNotice, { entries: [] })
    expect(await renderToString(app)).not.toContain('model-retry-notice')
  })
})
