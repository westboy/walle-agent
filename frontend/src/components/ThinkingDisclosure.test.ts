// @vitest-environment happy-dom
import { afterEach, describe, expect, it } from 'vitest'
import { createApp, nextTick, type App } from 'vue'
import ThinkingDisclosure from './ThinkingDisclosure.vue'

describe('ThinkingDisclosure 文本对齐', () => {
  let app: App | undefined
  let host: HTMLDivElement | undefined

  afterEach(() => {
    app?.unmount()
    app = undefined
    host?.remove()
    host = undefined
  })

  async function renderThinking(text: string): Promise<HTMLPreElement> {
    host = document.createElement('div')
    document.body.append(host)
    app = createApp(ThinkingDisclosure, { text })
    app.mount(host)
    host.querySelector<HTMLButtonElement>('.thinking-trigger')?.click()
    await nextTick()
    const pre = host.querySelector('pre')
    if (!pre) throw new Error('思考正文未渲染')
    return pre
  }

  it('移除模型输出在行首留下的空格和制表符，保留换行与行内空格', async () => {
    const pre = await renderThinking('  第一行  \n\t第二行\n 第三行')

    expect(pre.textContent).toBe('第一行  \n第二行\n第三行')
  })

  it('统一 CRLF 和 CR 换行，避免 Windows 换行造成额外错位', async () => {
    const pre = await renderThinking('第一行\r\n 第二行\r 第三行')

    expect(pre.textContent).toBe('第一行\n第二行\n第三行')
  })
})
