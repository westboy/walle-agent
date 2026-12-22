import { describe, expect, it } from 'vitest'
import {
  CODE_MIRROR_LANGUAGE_OPTIONS,
  codeMirrorLanguageForContent,
  detectCodeLanguage,
  isCodeMirrorLanguage,
  loadCodeMirrorLanguage,
} from './codeMirrorLanguage'
import { CODE_HIGHLIGHT_LIMITS } from './useCodeHighlight'

describe('CodeMirror 语言策略', () => {
  it('标题扩展名与完整文件名沿用现有语言识别', () => {
    expect(detectCodeLanguage('src/main.TS', '{}')).toBe('typescript')
    expect(detectCodeLanguage('Dockerfile', 'FROM alpine')).toBe('dockerfile')
    expect(detectCodeLanguage('build/GNUmakefile', 'all:')).toBe('makefile')
    expect(detectCodeLanguage('assets/vector.svg', '<svg/>')).toBe('html')
    expect(detectCodeLanguage('notes.unknown', '{}')).toBe('json')
  })

  it('无扩展名时仅接受 shebang、完整 JSON 与明确 HTML 根特征', () => {
    expect(detectCodeLanguage('script', '#!/usr/bin/env python3\nprint(1)')).toBe('python')
    expect(detectCodeLanguage('script', '#!/usr/bin/env node\nconsole.log(1)')).toBe('javascript')
    expect(detectCodeLanguage('script', '#!/bin/sh\necho ok')).toBe('bash')
    expect(detectCodeLanguage('data', '{"answer":42}')).toBe('json')
    expect(detectCodeLanguage('page', '<!doctype html><html></html>')).toBe('html')
    expect(detectCodeLanguage('page', '<svg><rect/></svg>')).toBe('html')
    expect(detectCodeLanguage('partial', '{"answer":')).toBe('')
    expect(detectCodeLanguage('plain', 'const answer = 42')).toBe('')
  })

  it('所有可选语言均能按需加载，且同一语言复用同一 Promise', async () => {
    for (const option of CODE_MIRROR_LANGUAGE_OPTIONS) {
      if (!option.value) continue
      expect(isCodeMirrorLanguage(option.value)).toBe(true)
      const support = await loadCodeMirrorLanguage(option.value)
      expect(support, option.label).not.toBeNull()
      expect(support?.extension, option.label).toBeTruthy()
    }
    const first = loadCodeMirrorLanguage('typescript')
    expect(loadCodeMirrorLanguage('typescript')).toBe(first)
    expect(isCodeMirrorLanguage('unknown')).toBe(false)
    expect(await loadCodeMirrorLanguage('unknown')).toBeNull()
  })

  it('总字符数或单行超限后仅关闭语法解析', () => {
    expect(codeMirrorLanguageForContent('typescript', 'x'.repeat(CODE_HIGHLIGHT_LIMITS.maxChars + 1))).toBe('')
    expect(codeMirrorLanguageForContent('typescript', 'x'.repeat(CODE_HIGHLIGHT_LIMITS.maxLineChars + 1))).toBe('')
    expect(codeMirrorLanguageForContent('typescript', 'const answer = 42')).toBe('typescript')
  })
})
