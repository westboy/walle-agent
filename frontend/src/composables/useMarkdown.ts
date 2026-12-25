/* useMarkdown：markdown-it 渲染 + DOMPurify 消毒 + 代码块高亮。
 * LLM 输出不可信：渲染前强制消毒（安全红线，工程契约 §10.1）。
 * 代码块增强（语言标签 / 复制按钮）在消毒前以纯 HTML 注入：
 * DOMPurify 放行 class 与 data-*，内联事件一律不用，复制走全局事件委托。 */
import MarkdownIt from 'markdown-it'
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
import sql from 'highlight.js/lib/languages/sql'
import yaml from 'highlight.js/lib/languages/yaml'
import html from 'highlight.js/lib/languages/xml'
import css from 'highlight.js/lib/languages/css'
import markdown from 'highlight.js/lib/languages/markdown'
import diff from 'highlight.js/lib/languages/diff'

const LANGUAGES: Record<string, Parameters<typeof hljs.registerLanguage>[1]> = {
  javascript, js: javascript, jsx: javascript, mjs: javascript, cjs: javascript,
  typescript, ts: typescript, tsx: typescript,
  python, py: python,
  go, golang: go,
  java, kotlin: java,
  rust, rs: rust,
  c, cpp: cpp, 'c++': cpp,
  json, json5: json,
  bash, sh: bash, shell: bash, zsh: bash, console: bash,
  sql,
  yaml, yml: yaml,
  html, xml: html, vue: html,
  css, scss: css, less: css,
  markdown, md: markdown,
  diff, patch: diff,
}
for (const [name, def] of Object.entries(LANGUAGES)) hljs.registerLanguage(name, def)

function escapeHtml(src: string): string {
  return src
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
}

// 差异行只允许语法高亮的 span。未知语言和超长行按纯文本处理。
export function highlightDiffLine(src: string, path: string): string {
  const language = path.split('.').pop()?.toLowerCase() ?? ''
  if (!src || src.length > 2048 || !Object.hasOwn(LANGUAGES, language)) return escapeHtml(src)
  const html = hljs.highlight(src, { language, ignoreIllegals: true }).value
  return DOMPurify.sanitize(html, { ALLOWED_TAGS: ['span'], ALLOWED_ATTR: ['class'] })
}

const md = new MarkdownIt({
  html: false, // 不解析原始 HTML，安全第一
  linkify: true,
  breaks: true,
  highlight(str: string, lang: string): string {
    const language = (lang ?? '').trim().toLowerCase().split(/\s+/)[0]
    if (language && hljs.getLanguage(language)) {
      try {
        return hljs.highlight(str, { language, ignoreIllegals: true }).value
      } catch {
        // 高亮失败退化为纯文本，不阻塞渲染
      }
    }
    return escapeHtml(str)
  },
})

// Mermaid 必须异步渲染；Markdown 阶段只输出带源码回退的占位容器。
const renderFence = md.renderer.rules.fence!.bind(md.renderer)
md.renderer.rules.fence = (tokens, idx, options, env, self) => {
  const token = tokens[idx]
  const language = (token.info ?? '').trim().toLowerCase().split(/\s+/)[0]
  if (language !== 'mermaid') return renderFence(tokens, idx, options, env, self)
  return `<div class="w-mermaid w-mermaid-pending">` +
    `<pre class="w-mermaid-fallback"><code class="language-mermaid">${escapeHtml(token.content)}</code></pre>` +
    `<p class="w-mermaid-status" role="status">正在渲染图表…</p>` +
    `<p class="w-mermaid-error" role="alert">图表渲染失败，已显示源码。</p>` +
    `</div>`
}

// 工作区文档使用标准软换行。打开不可信文件时不向外部地址发起图片请求。
const fileMarkdown = new MarkdownIt({ ...md.options, breaks: false, html: true })
fileMarkdown.renderer.rules.fence = md.renderer.rules.fence

function renderDocument(src: string): string {
  // README 常混用 Markdown 和 HTML。只保留文档排版，禁止 src、事件、样式、表单和嵌入内容。
  const body = DOMPurify.sanitize(fileMarkdown.render(src), {
    RETURN_DOM: true,
    ALLOWED_TAGS: ['h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'p', 'div', 'span', 'strong', 'b', 'i', 'em',
      's', 'del', 'br', 'hr', 'blockquote', 'pre', 'code', 'kbd', 'sup', 'sub', 'a', 'img', 'ol', 'ul', 'li',
      'table', 'thead', 'tbody', 'tr', 'th', 'td', 'details', 'summary'],
    ALLOWED_ATTR: ['href', 'title', 'alt', 'align', 'start', 'class', 'colspan', 'rowspan'],
    ALLOW_DATA_ATTR: false,
  })
  // 极端情况下（如畸形 XHTML）消毒可能失败返回 null
  if (!body) return ''
  body.querySelectorAll('img').forEach(image => {
    const label = document.createElement('span')
    label.className = 'image-alt'
    label.textContent = image.alt || '图片'
    image.replaceWith(label)
  })
  return body.innerHTML
}

/** 代码块装饰：包一层带头部（语言标签 + 复制按钮）的容器。
 * 在消毒前对 HTML 字符串做结构注入，复制行为由全局事件委托完成。 */
function decorateCodeBlocks(html: string): string {
  const doc = new DOMParser().parseFromString(html, 'text/html')
  doc.querySelectorAll('pre').forEach((pre) => {
    if (pre.closest('.w-mermaid')) return
    const code = pre.querySelector('code')
    const lang = code?.className.match(/language-([\w+-]+)/)?.[1] ?? ''
    const wrapper = doc.createElement('div')
    wrapper.className = 'w-code-block'
    const head = doc.createElement('div')
    head.className = 'w-code-head'
    const label = doc.createElement('span')
    label.className = 'w-code-lang'
    label.textContent = lang || 'code'
    const copy = doc.createElement('button')
    copy.type = 'button'
    copy.className = 'w-code-copy'
    copy.textContent = '复制'
    head.append(label, copy)
    pre.parentNode?.insertBefore(wrapper, pre)
    wrapper.append(head, pre)
  })
  return doc.body.innerHTML
}

// LLM 输出不可信：渲染前强制消毒
export function renderMarkdown(src: string, source: 'chat' | 'file' = 'chat'): string {
  const html = source === 'file' ? renderDocument(src) : md.render(src ?? '')
  return DOMPurify.sanitize(decorateCodeBlocks(html))
}

// 代码块复制按钮：全局委托（v-html 内容无法绑定 Vue 事件）
document.addEventListener('click', (ev) => {
  const btn = (ev.target as HTMLElement | null)?.closest?.('.w-code-copy')
  if (!(btn instanceof HTMLElement)) return
  const block = btn.closest('.w-code-block')
  const code = block?.querySelector('code')
  if (!code) return
  void navigator.clipboard.writeText(code.textContent ?? '').then(() => {
    btn.textContent = '已复制'
    window.setTimeout(() => {
      if (btn.isConnected) btn.textContent = '复制'
    }, 1500)
  })
})

/** JSON 高亮（工具卡片参数/输出）：合法 JSON 走 hljs，否则按纯文本转义。
 * 工具输出与 LLM 输出同样不可信：结果统一过 DOMPurify 后才可 v-html。 */
export function highlightJson(src: string): string {
  let highlighted: string
  try {
    const parsed = JSON.parse(src)
    highlighted = hljs.highlight(JSON.stringify(parsed, null, 2), { language: 'json' }).value
  } catch {
    highlighted = escapeHtml(src)
  }
  return DOMPurify.sanitize(highlighted)
}
