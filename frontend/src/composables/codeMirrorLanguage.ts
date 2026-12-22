/* CodeMirror 语言策略：文件名识别沿用 highlight.js 的单一事实来源，
 * 官方 LanguageSupport 与 legacy StreamLanguage 均按需加载并缓存。
 * 无法识别或加载失败时返回空扩展，由编辑器退化为纯文本。 */
import type { Language, LanguageSupport, StreamParser } from '@codemirror/language'
import { CODE_HIGHLIGHT_LIMITS, codeLanguage, exceedsCodeHighlightLimits } from './useCodeHighlight'

export type CodeMirrorLanguageOption = { label: string; value: string }

/** 与 useCodeHighlight 的规范语言集合一致，供产物编辑器手动纠正。 */
export const CODE_MIRROR_LANGUAGE_OPTIONS: CodeMirrorLanguageOption[] = [
  { label: '纯文本', value: '' },
  { label: 'JavaScript', value: 'javascript' },
  { label: 'TypeScript', value: 'typescript' },
  { label: 'Python', value: 'python' },
  { label: 'Go', value: 'go' },
  { label: 'Java', value: 'java' },
  { label: 'Rust', value: 'rust' },
  { label: 'C', value: 'c' },
  { label: 'C++', value: 'cpp' },
  { label: 'JSON', value: 'json' },
  { label: 'HTML / XML', value: 'html' },
  { label: 'CSS', value: 'css' },
  { label: 'Markdown', value: 'markdown' },
  { label: 'SQL', value: 'sql' },
  { label: 'Shell', value: 'bash' },
  { label: 'PowerShell', value: 'powershell' },
  { label: 'YAML', value: 'yaml' },
  { label: 'Diff', value: 'diff' },
  { label: 'INI / TOML', value: 'ini' },
  { label: 'Dockerfile', value: 'dockerfile' },
  { label: 'Makefile', value: 'makefile' },
]

type LanguageLoader = () => Promise<LanguageSupport>

/** 用结构化对象包装 legacy 语言，避免把 @codemirror/language 运行时带入入口包。 */
function streamSupport(language: Language): LanguageSupport {
  return { language, support: [], extension: language.extension }
}

/** simpleMode 不自动推导语言名，显式补齐以保持编辑器语言身份稳定。 */
function namedStreamParser<S>(parser: StreamParser<S>, name: string): StreamParser<S> {
  return { ...parser, name }
}

const LANGUAGE_LOADERS: Record<string, LanguageLoader> = {
  javascript: async () => (await import('@codemirror/lang-javascript')).javascript(),
  typescript: async () => (await import('@codemirror/lang-javascript')).javascript({ jsx: true, typescript: true }),
  python: async () => (await import('@codemirror/lang-python')).python(),
  java: async () => (await import('@codemirror/lang-java')).java(),
  rust: async () => (await import('@codemirror/lang-rust')).rust(),
  c: async () => (await import('@codemirror/lang-cpp')).cpp(),
  cpp: async () => (await import('@codemirror/lang-cpp')).cpp(),
  json: async () => (await import('@codemirror/lang-json')).json(),
  css: async () => (await import('@codemirror/lang-css')).css(),
  html: async () => (await import('@codemirror/lang-html')).html(),
  markdown: async () => (await import('@codemirror/lang-markdown')).markdown(),
  sql: async () => (await import('@codemirror/lang-sql')).sql(),
  go: async () => {
    const [{ StreamLanguage }, { go }] = await Promise.all([
      import('@codemirror/language'),
      import('@codemirror/legacy-modes/mode/go'),
    ])
    return streamSupport(StreamLanguage.define(go))
  },
  bash: async () => {
    const [{ StreamLanguage }, { shell }] = await Promise.all([
      import('@codemirror/language'),
      import('@codemirror/legacy-modes/mode/shell'),
    ])
    return streamSupport(StreamLanguage.define(shell))
  },
  powershell: async () => {
    const [{ StreamLanguage }, { powerShell }] = await Promise.all([
      import('@codemirror/language'),
      import('@codemirror/legacy-modes/mode/powershell'),
    ])
    return streamSupport(StreamLanguage.define(powerShell))
  },
  yaml: async () => {
    const [{ StreamLanguage }, { yaml }] = await Promise.all([
      import('@codemirror/language'),
      import('@codemirror/legacy-modes/mode/yaml'),
    ])
    return streamSupport(StreamLanguage.define(yaml))
  },
  diff: async () => {
    const [{ StreamLanguage }, { diff }] = await Promise.all([
      import('@codemirror/language'),
      import('@codemirror/legacy-modes/mode/diff'),
    ])
    return streamSupport(StreamLanguage.define(diff))
  },
  ini: async () => {
    const [{ StreamLanguage }, { properties }] = await Promise.all([
      import('@codemirror/language'),
      import('@codemirror/legacy-modes/mode/properties'),
    ])
    return streamSupport(StreamLanguage.define(properties))
  },
  dockerfile: async () => {
    const [{ StreamLanguage }, { dockerFile }] = await Promise.all([
      import('@codemirror/language'),
      import('@codemirror/legacy-modes/mode/dockerfile'),
    ])
    return streamSupport(StreamLanguage.define(namedStreamParser(dockerFile, 'dockerfile')))
  },
  makefile: async () => {
    const [{ StreamLanguage }, { simpleMode }] = await Promise.all([
      import('@codemirror/language'),
      import('@codemirror/legacy-modes/mode/simple-mode'),
    ])
    return streamSupport(StreamLanguage.define(namedStreamParser(simpleMode({
      start: [
        { regex: /#.*/, token: 'comment' },
        { regex: /^\t+.*$/, token: 'string' },
        { regex: /^[A-Za-z0-9_./$(){}%.-]+\s*(?=:)/, token: 'variable-2' },
        { regex: /\$[({][A-Za-z_][A-Za-z0-9_]*[)}]/, token: 'variable-2' },
        { regex: /\b(?:ifeq|ifneq|ifdef|ifndef|else|endif|include|sinclude|export|override|unexport|vpath)\b/, token: 'keyword' },
        { regex: /:=|\+=|\?=|=/, token: 'operator' },
        { regex: /"[^"]*"|'[^']*'/, token: 'string' },
      ],
    }), 'makefile')))
  },
}

const languageCache = new Map<string, Promise<LanguageSupport | null>>()

export function isCodeMirrorLanguage(language: string): boolean {
  return Object.hasOwn(LANGUAGE_LOADERS, language)
}

/** 同一语言只发起一次动态导入；失败结果同样缓存，避免渲染时反复重试。 */
export function loadCodeMirrorLanguage(language: string): Promise<LanguageSupport | null> {
  const normalized = language.trim().toLowerCase()
  if (!isCodeMirrorLanguage(normalized)) return Promise.resolve(null)
  const cached = languageCache.get(normalized)
  if (cached) return cached
  const pending = LANGUAGE_LOADERS[normalized]().catch(() => null)
  languageCache.set(normalized, pending)
  return pending
}

/** 产物标题优先；无扩展名时只接受 shebang、可解析 JSON 与明确 HTML 根特征。 */
export function detectCodeLanguage(title: string, content: string): string {
  const named = codeLanguage(title)
  if (named) return named

  const source = content.trimStart()
  if (!source || exceedsCodeHighlightLimits(content)) return ''
  const shebang = source.split(/\r?\n/, 1)[0] ?? ''
  if (/^#!.*\bpython(?:3(?:\.\d+)?)?\b/i.test(shebang)) return 'python'
  if (/^#!.*\bnode(?:js)?\b/i.test(shebang)) return 'javascript'
  if (/^#!.*\b(?:ba|z|k)?sh\b/i.test(shebang)) return 'bash'

  if (source.startsWith('{') || source.startsWith('[')) {
    try {
      const parsed: unknown = JSON.parse(source)
      if (parsed !== null && typeof parsed === 'object') return 'json'
    } catch {
      // 不完整 JSON 可能正在编辑，保持纯文本而不是猜测语言。
    }
  }
  if (/^(?:<!doctype\s+html\b|<html\b|<head\b|<body\b|<svg\b|<\?xml\b)/i.test(source)) return 'html'
  return ''
}

/** 产物超限后仍保留 CodeMirror 的编辑能力，只关闭语法解析。 */
export function codeMirrorLanguageForContent(language: string, content: string): string {
  return exceedsCodeHighlightLimits(content) ? '' : language
}

export { CODE_HIGHLIGHT_LIMITS }
