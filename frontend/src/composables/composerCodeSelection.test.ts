import { describe, expect, it } from 'vitest'
import { appendComposerCodeSelection, formatComposerCodeSelection } from './composerCodeSelection'

describe('会话代码选区', () => {
  it('格式化来源、行号、语言与选区正文', () => {
    expect(formatComposerCodeSelection({
      source: 'src/main.ts',
      language: 'typescript',
      startLine: 12,
      endLine: 14,
      text: 'const answer = 42',
    })).toBe('来源：src/main.ts:12-14\n```typescript\nconst answer = 42\n```')
  })

  it('单行选区使用单一行号，空选区不生成内容', () => {
    expect(formatComposerCodeSelection({ source: 'a.go', startLine: 3, endLine: 3, text: 'x' }))
      .toBe('来源：a.go:3\n```\nx\n```')
    expect(formatComposerCodeSelection({ source: 'a.go', text: '  \n ' })).toBe('')
  })

  it('代码包含反引号时自动加长 Markdown 围栏', () => {
    const formatted = formatComposerCodeSelection({ source: 'README.md', text: '```ts\nconst x = 1\n```' })
    expect(formatted).toContain('\n````\n```ts\nconst x = 1\n```\n````')
  })

  it('追加时保留已有草稿并避免同一次选区重复插入', () => {
    const selection = { source: 'src/main.ts', startLine: 1, endLine: 1, text: 'first' }
    const addition = formatComposerCodeSelection(selection)
    const draft = appendComposerCodeSelection('请解释这段代码', selection)
    expect(draft).toBe(`请解释这段代码\n\n${addition}`)
    expect(appendComposerCodeSelection(draft, selection)).toBe(draft)
  })
})
