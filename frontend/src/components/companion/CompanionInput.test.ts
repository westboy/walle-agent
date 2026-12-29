// @vitest-environment happy-dom
import { createApp, h, nextTick } from 'vue'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import CompanionInput from './CompanionInput.vue'

describe('伙伴迷你输入条', () => {
  beforeEach(() => {
    document.body.innerHTML = ''
  })

  it('Enter 发送、Shift+Enter 换行、Esc 收起', async () => {
    const submit = vi.fn()
    const cancel = vi.fn()
    const app = createApp({ render: () => h(CompanionInput, { modelValue: '你好', onSubmit: submit, onCancel: cancel }) })
    app.mount(document.body)
    await nextTick()
    const textarea = document.querySelector('textarea')!

    textarea.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    expect(submit).toHaveBeenCalledOnce()

    textarea.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', shiftKey: true, bubbles: true }))
    expect(submit).toHaveBeenCalledOnce()

    textarea.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    expect(cancel).toHaveBeenCalledOnce()
    app.unmount()
  })

  it('中文输入法组合态不触发发送', async () => {
    const submit = vi.fn()
    const app = createApp({ render: () => h(CompanionInput, { modelValue: '你好', onSubmit: submit }) })
    app.mount(document.body)
    await nextTick()
    const textarea = document.querySelector('textarea')!

    textarea.dispatchEvent(new Event('compositionstart', { bubbles: true }))
    textarea.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', isComposing: true, bubbles: true }))
    expect(submit).not.toHaveBeenCalled()

    textarea.dispatchEvent(new Event('compositionend', { bubbles: true }))
    textarea.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    expect(submit).toHaveBeenCalledOnce()
    app.unmount()
  })

  it('执行中禁用发送按钮', async () => {
    const app = createApp({ render: () => h(CompanionInput, { modelValue: '你好', generating: true }) })
    app.mount(document.body)
    await nextTick()
    const button = document.querySelector('button')!
    expect(button.disabled).toBe(true)
    expect(button.textContent).toContain('正在执行')
    app.unmount()
  })
})
