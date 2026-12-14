import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it } from 'vitest'
import { accountModels } from '@/composables/modelCatalog'
import ModelPicker from './ModelPicker.vue'

async function render(efforts: string[], allowEffort = true) {
  const models = accountModels([{ id: 'p', name: '研发账号', type: 'openai-compatible', enabled: true,
    hasKey: true, isLocal: false, baseUrl: '', models: [{ id: 'sample', name: '测试模型',
      contextWindow: 1000000, capabilities: [], reasoningEfforts: efforts }] }])
  const app = createSSRApp(ModelPicker, { models, selected: models[0], effort: 'xhigh', allowEffort })
  app.component('NPopover', (_, { slots }) => h('div', [slots.trigger?.(), slots.default?.()]))
  return renderToString(app)
}

describe('输入框模型选择器', () => {
  it('按账号显示已配置模型，只使用声明的推理档位', async () => {
    const html = await render(['low', 'high', 'xhigh', 'max'])
    expect(html).toContain('研发账号')
    expect(html).toContain('测试模型')
    expect(html).toContain('1M')
    expect(html).toContain('搜索模型')
    expect(html).toContain('极高')
    expect(html).toContain('最高')
    expect(html).not.toContain('>中<')
  })
  it('没有推理档位或请求不传等级时隐藏控制', async () => {
    expect(await render([])).not.toContain('推理等级')
    expect(await render(['low', 'high'], false)).not.toContain('推理等级')
  })
})
