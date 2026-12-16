import { describe, expect, it } from 'vitest'
import dialogSource from './AddWorkspaceRootDialog.vue?raw'

describe('添加只读目录弹窗', () => {
  it('使用已定义的不透明表面、文字与阴影令牌', () => {
    expect(dialogSource).toContain('background: var(--w-color-surface);')
    expect(dialogSource).toContain('color: var(--w-color-text);')
    expect(dialogSource).toContain('box-shadow: var(--w-shadow-pop);')
    expect(dialogSource).not.toContain('--w-color-surface-1')
    expect(dialogSource).not.toContain('--w-color-text-1')
    expect(dialogSource).not.toContain('--w-shadow-lg')
  })
})
