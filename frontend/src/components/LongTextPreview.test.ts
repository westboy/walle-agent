import { createSSRApp, h } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it } from 'vitest'
import LongTextPreview from './LongTextPreview.vue'

async function render(text: string): Promise<string> {
  return renderToString(createSSRApp({ render: () => h(LongTextPreview, { text }) }))
}

describe('长文本预览组件', () => {
  it('短文本不显示展开入口', async () => {
    const html = await render('短输出')
    expect(html).toContain('短输出')
    expect(html).not.toContain('展开全部')
  })

  it('长输出默认折叠并给出展开入口', async () => {
    const text = Array.from({ length: 40 }, (_, index) => `row ${index + 1}`).join('\n')
    const html = await render(text)
    expect(html).toContain('展开全部（40 行）')
    expect(html).toContain('row 12')
    expect(html).not.toContain('row 13')
    expect(html).toContain('aria-expanded="false"')
  })
})
