import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it } from 'vitest'
import { accountModels } from '@/composables/modelCatalog'
import ModelPicker from './ModelPicker.vue'

async function render(efforts: string[], allowEffort = true, requireImage = false) {
  const models = accountModels([{ id: 'p', name: '研发账号', type: 'openai-compatible', enabled: true,
    hasKey: true, isLocal: false, baseUrl: '', models: [{ id: 'sample', name: '测试模型',
      contextWindow: 1000000, capabilities: [], reasoningEfforts: efforts }] }])
  if (requireImage) {
    models.push({...models[0], ref:'p::v', id:'v', modelName:'视觉模型', imageSupport:'supported'})
    models.push({...models[0], ref:'p::t', id:'t', modelName:'文本模型', imageSupport:'unsupported'})
  }
  const app = createSSRApp(ModelPicker, { models, selected: models[0], effort: 'xhigh', allowEffort, requireImage })
  app.component('NPopover', (_, { slots }) => h('div', [slots.trigger?.(), slots.default?.()]))
  return renderToString(app)
}

describe('输入框模型选择器', () => {
  it('含图片时优先列出兼容模型，禁用能力未知或不支持的项', async () => {
    const html = await render([], true, true)
    const list = html.slice(html.indexOf('class="list"'))
    expect(list).toContain('视觉模型')
    expect(list.indexOf('视觉模型')).toBeLessThan(list.indexOf('测试模型'))
    expect(list).toContain('不支持图片')
    expect(list).toContain('图片能力未知')
    expect(list.match(/ disabled/g)).toHaveLength(2)
  })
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
