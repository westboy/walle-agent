/* useCodeHighlight：统一源码语法高亮。语言按文件名或扩展名解析，
 * highlight.js 会转义原始文本；未知语言、超限与高亮失败均退化为转义文本。
 * 浏览器内再经 DOMPurify 白名单消毒，只保留语法高亮产生的 span。
 * 语言识别与大小阈值同时供 CodeMirror 复用，避免两套预览策略漂移。 */
import DOMPurify from 'dompurify'
import hljs from 'highlight.js/lib/core'
import javascript from 'highlight.js/lib/languages/javascript'
import typescript from 'highlight.js/lib/languages/typescript'
import python from 'highlight.js/lib/languages/python'
import go from 'highlight.js/lib/languages/go'
import java from 'highlight.js/lib/languages/java'
import rust from 'highlight.js/lib/languages/rust'
import c from 'highlight.js/lib/languages/c'
import cpp from 'highlight.js/lib/languages/cpp'
import json from 'highlight.js/lib/languages/json'
import bash from 'highlight.js/lib/languages/bash'
import powershell from 'highlight.js/lib/languages/powershell'
import sql from 'highlight.js/lib/languages/sql'
import yaml from 'highlight.js/lib/languages/yaml'
import html from 'highlight.js/lib/languages/xml'
import css from 'highlight.js/lib/languages/css'
import markdown from 'highlight.js/lib/languages/markdown'
import diff from 'highlight.js/lib/languages/diff'
import ini from 'highlight.js/lib/languages/ini'
import dockerfile from 'highlight.js/lib/languages/dockerfile'
import makefile from 'highlight.js/lib/languages/makefile'

const LANGUAGES: Record<string, Parameters<typeof hljs.registerLanguage>[1]> = {
  javascript, typescript, python, go, java, rust, c, cpp, json, bash, powershell,
  sql, yaml, html, css, markdown, diff, ini, dockerfile, makefile,
}
const ALIASES: Record<string, string> = {
  js: 'javascript', jsx: 'javascript', mjs: 'javascript', cjs: 'javascript',
  ts: 'typescript', tsx: 'typescript', mts: 'typescript', cts: 'typescript',
  py: 'python', pyw: 'python', golang: 'go', kotlin: 'java', rs: 'rust', 'c++': 'cpp',
  json5: 'json', sh: 'bash', shell: 'bash', zsh: 'bash', console: 'bash',
  ps1: 'powershell', psm1: 'powershell', psd1: 'powershell',
  yml: 'yaml', xml: 'html', htm: 'html', svg: 'html', vue: 'html', scss: 'css', less: 'css',
  md: 'markdown', markdown: 'markdown', mdx: 'markdown', patch: 'diff',
  toml: 'ini', mk: 'makefile', mak: 'makefile', make: 'makefile', docker: 'dockerfile',
}
const FILE_LANGUAGES: Record<string, string> = {
  dockerfile: 'dockerfile', containerfile: 'dockerfile',
  makefile: 'makefile', gnumakefile: 'makefile',
}
for (const [name, definition] of Object.entries(LANGUAGES)) hljs.registerLanguage(name, definition)
for (const [alias, name] of Object.entries(ALIASES)) hljs.registerLanguage(alias, LANGUAGES[name])

/** 超过任一阈值即按纯文本显示，避免压缩代码阻塞预览。 */
export const CODE_HIGHLIGHT_LIMITS = {
  maxChars: 256 * 1024,
  maxLineChars: 16 * 1024,
} as const

export type CodeHighlightResult = {
  html: string
  language: string
  limited: boolean
}

export function escapeCodeHtml(src: string): string {
  return src
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
}

export function codeLanguage(path: string): string {
  const fileName = path.replaceAll('\\', '/').split('/').pop()?.toLowerCase() ?? ''
  const namedLanguage = FILE_LANGUAGES[fileName]
  if (namedLanguage) return namedLanguage
  const dot = fileName.lastIndexOf('.')
  const extension = dot >= 0 ? fileName.slice(dot + 1) : ''
  const language = ALIASES[extension] ?? extension
  return Object.hasOwn(LANGUAGES, language) ? language : ''
}

/** 预览与编辑器共用同一超限判定；编辑器超限后仍可编辑，但关闭语言解析。 */
export function exceedsCodeHighlightLimits(src: string): boolean {
  if (src.length > CODE_HIGHLIGHT_LIMITS.maxChars) return true
  let lineStart = 0
  for (let index = 0; index <= src.length; index += 1) {
    if (index !== src.length && src.charCodeAt(index) !== 10) continue
    if (index - lineStart > CODE_HIGHLIGHT_LIMITS.maxLineChars) return true
    lineStart = index + 1
  }
  return false
}

function sanitizeHighlight(html: string): string {
  // Node/SSR 没有 DOM；此时 hljs 已负责转义，浏览器内始终执行白名单消毒。
  if (typeof DOMPurify.sanitize !== 'function') return html
  return DOMPurify.sanitize(html, { ALLOWED_TAGS: ['span'], ALLOWED_ATTR: ['class'] })
}

function highlightLanguage(src: string, language: string): string {
  try {
    return sanitizeHighlight(hljs.highlight(src, { language, ignoreIllegals: true }).value)
  } catch {
    return escapeCodeHtml(src)
  }
}

export function highlightCodeLanguage(src: string, language: string): string {
  const normalized = language.trim().toLowerCase().split(/\s+/)[0]
  if (!src || !normalized || !hljs.getLanguage(normalized) || exceedsCodeHighlightLimits(src)) return escapeCodeHtml(src)
  return highlightLanguage(src, normalized)
}

export function highlightCodeResult(src: string, path: string): CodeHighlightResult {
  const language = codeLanguage(path)
  if (!src || !language) return { html: escapeCodeHtml(src), language, limited: false }
  if (exceedsCodeHighlightLimits(src)) return { html: escapeCodeHtml(src), language, limited: true }
  return { html: highlightLanguage(src, language), language, limited: false }
}

export function highlightCode(src: string, path: string): string {
  return highlightCodeResult(src, path).html
}
