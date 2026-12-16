import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it, vi } from 'vitest'
import RunMetricsBar from './RunMetricsBar.vue'

vi.mock('./RunMetricPopover.vue', () => ({
  default: (_, { attrs }) => h('span', { class: 'run-metrics' }, `${attrs.label} ${attrs.value}`),
}))

describe('底部运行指标', () => {
  it('首响不足一秒和整数速度也保留一位小数', async () => {
    const root = createSSRApp({
      render: () => h(RunMetricsBar, {
        metrics: {
          source: 'test', startedAtMs: 0, running: false,
          firstReplyMs: 850, elapsedMs: 2800, outputTokensPerSecond: 88,
        },
      }),
    })
    root.component('NTooltip', (_, { slots }) => h('span', slots.default?.()))
    const html = await renderToString(root)

    expect(html).toContain('TTFT 0.9s')
    expect(html).toContain('TPS 88.0 tok/s')
  })
})
