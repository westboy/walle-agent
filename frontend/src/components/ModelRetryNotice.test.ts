import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it } from 'vitest'
import type { ModelRetryEntry } from '@/composables/modelRetry'
import ModelRetryNotice from './ModelRetryNotice.vue'

async function renderNotice(entries: ModelRetryEntry[]): Promise<string> {
  const app = createSSRApp({ render: () => h(ModelRetryNotice, { entries }) })
  return renderToString(app)
}

function retry(id: string, attempt: number, code = 'provider_timeout', error = 'request timeout'): ModelRetryEntry {
  return { id, attempt, code, error }
}

describe('ModelRetryNotice', () => {
  it('默认收起为中性过程记录，展开项使用标准中文原因且不暴露英文原文', async () => {
    const html = await renderNotice([
      retry('r1', 1, 'provider_rate_limit', '429 too many requests'),
      retry('r2', 2, '', 'timeout while dialing tcp 10.0.0.1:443'),
    ])

    expect(html).toContain('<details')
    expect(html).not.toContain('<details open')
    expect(html).not.toContain('open=""')
    expect(html).toContain('过程记录 · 已自动重试模型请求 2 次')
    expect(html).toContain('请求过于频繁，请稍后重试。')
    expect(html).toContain('模型请求暂时失败，已自动重试。')
    expect(html).not.toContain('429 too many requests')
    expect(html).not.toContain('timeout while dialing')
  })

  it('连续相同原因只展示一行并保留总次数与原始轮次', async () => {
    const entries = Array.from({ length: 9 }, (_, index) => retry(`retry-${index}`, index + 1))
    const html = await renderNotice(entries)

    expect(html).toContain('已自动重试模型请求 9 次')
    expect(html.match(/<li/g)).toHaveLength(1)
    expect(html).toContain('等待模型回复超时，请重试。')
    expect(html).toContain('×9')
    expect(html).toContain('第 1、2、3、4、5、6、7、8、9 次')
  })

  it('不同原因分别聚合，不把网络失败与超时混为一条', async () => {
    const html = await renderNotice([
      retry('retry-1', 1),
      retry('retry-2', 2, 'provider_network'),
      retry('retry-3', 3),
    ])

    expect(html.match(/<li/g)).toHaveLength(2)
    expect(html).toContain('等待模型回复超时，请重试。')
    expect(html).toContain('模型服务连接失败，请检查网络后重试。')
    expect(html).toContain('×2')
    expect(html).toContain('×1')
  })

  it('没有重试记录时不渲染空白容器', async () => {
    const html = await renderNotice([])
    expect(html).not.toContain('<details')
    expect(html).not.toContain('model-retry-notice')
  })
})
