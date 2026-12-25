// @vitest-environment happy-dom
import { describe, expect, it, vi } from 'vitest'

vi.mock('dompurify', () => ({ default: { sanitize: (value: string) => value } }))

import { hydrateMermaid } from './mermaid'

describe('Mermaid 真实渲染集成', () => {
  it('flowchart 源码生成带节点文字的 SVG', async () => {
    const root = document.createElement('div')
    const diagram = document.createElement('div')
    diagram.className = 'w-mermaid w-mermaid-pending'
    const fallback = document.createElement('pre')
    fallback.className = 'w-mermaid-fallback'
    const code = document.createElement('code')
    code.textContent = 'flowchart LR\nA[Start] --> B[End]'
    fallback.append(code)
    const status = document.createElement('p')
    status.className = 'w-mermaid-status'
    status.textContent = '正在渲染图表…'
    const error = document.createElement('p')
    error.className = 'w-mermaid-error'
    error.textContent = '图表渲染失败，已显示源码。'
    diagram.append(fallback, status, error)
    root.append(diagram)
    document.body.append(root)

    hydrateMermaid(root)
    await vi.waitFor(() => expect(root.querySelector('.w-mermaid.w-mermaid-rendered, .w-mermaid.w-mermaid-error')).not.toBeNull(), { timeout: 10_000 })

    expect(root.querySelector('.w-mermaid-rendered')).not.toBeNull()
    expect(root.querySelector('svg')?.textContent).toContain('Start')
    expect(root.querySelector('svg')?.textContent).toContain('End')
  }, 15_000)
})
