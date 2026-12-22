/* walle CodeMirror 主题：只引用设计令牌，浅色/暗色随 CSS 变量切换。
 * CodeMirror 6 当前版本由 EditorView 注入基础样式，这里补充品牌化外观。 */
import { HighlightStyle, syntaxHighlighting } from '@codemirror/language'
import { EditorView } from '@codemirror/view'
import { tags } from '@lezer/highlight'

export const walleHighlightStyle = HighlightStyle.define([
  { tag: tags.comment, color: 'var(--w-hl-comment)', fontStyle: 'italic' },
  { tag: tags.keyword, color: 'var(--w-color-thinking)' },
  { tag: [tags.string, tags.special(tags.string)], color: 'var(--w-color-success-text)' },
  { tag: [tags.number, tags.bool, tags.null], color: 'var(--w-color-warning-text)' },
  { tag: [tags.function(tags.variableName), tags.function(tags.definition(tags.variableName))], color: 'var(--w-color-info-text)' },
  { tag: [tags.variableName, tags.definition(tags.variableName)], color: 'var(--w-color-text)' },
  { tag: [tags.propertyName, tags.definition(tags.propertyName)], color: 'var(--w-color-agent)' },
  { tag: [tags.operator, tags.punctuation], color: 'var(--w-color-text-2)' },
  { tag: [tags.typeName, tags.className, tags.namespace], color: 'var(--w-color-agent)' },
  { tag: [tags.tagName, tags.angleBracket], color: 'var(--w-color-primary)' },
  { tag: [tags.attributeName, tags.attributeValue], color: 'var(--w-color-warning-text)' },
  { tag: [tags.meta, tags.processingInstruction], color: 'var(--w-color-text-3)' },
  { tag: [tags.heading, tags.heading1, tags.heading2, tags.heading3, tags.heading4, tags.heading5, tags.heading6], color: 'var(--w-color-primary)', fontWeight: '600' },
  { tag: tags.link, color: 'var(--w-color-link)', textDecoration: 'underline' },
  { tag: tags.emphasis, fontStyle: 'italic' },
  { tag: tags.strong, fontWeight: '600' },
  { tag: tags.invalid, color: 'var(--w-color-danger-text)' },
])

export const walleEditorTheme = EditorView.theme({
  '&': {
    backgroundColor: 'var(--w-color-surface-2)',
    color: 'var(--w-color-text)',
    fontSize: 'var(--w-font-size-sm)',
    borderRadius: 'var(--w-radius-sm)',
  },
  '&.cm-focused': {
    outline: '1px solid var(--w-color-primary)',
    outlineOffset: '-1px',
  },
  '& .cm-scroller': {
    fontFamily: 'var(--w-font-mono)',
    lineHeight: 'var(--w-line-height)',
  },
  '& .cm-content': {
    padding: 'var(--w-space-3) 0',
    caretColor: 'var(--w-color-primary)',
  },
  '& .cm-line': {
    padding: '0 var(--w-space-3)',
  },
  '& .cm-gutters': {
    backgroundColor: 'var(--w-color-surface-2)',
    color: 'var(--w-color-text-3)',
    borderRight: '1px solid var(--w-color-border)',
  },
  '& .cm-lineNumbers .cm-gutterElement': {
    padding: '0 var(--w-space-2)',
    minWidth: 'var(--w-space-6)',
  },
  '& .cm-activeLine': {
    backgroundColor: 'color-mix(in srgb, var(--w-color-primary) 7%, transparent)',
  },
  '& .cm-activeLineGutter': {
    backgroundColor: 'color-mix(in srgb, var(--w-color-primary) 10%, transparent)',
    color: 'var(--w-color-selected-text)',
  },
  '& .cm-selectionBackground': {
    backgroundColor: 'var(--w-color-selection-bg)',
  },
  '&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground': {
    backgroundColor: 'var(--w-color-selection-bg)',
  },
  '& .cm-content ::selection': {
    backgroundColor: 'var(--w-color-selection-bg)',
    color: 'var(--w-color-selection-text)',
  },
  '& .cm-cursor, & .cm-dropCursor': {
    borderLeftColor: 'var(--w-color-primary)',
  },
  '& .cm-matchingBracket': {
    backgroundColor: 'color-mix(in srgb, var(--w-color-primary) 22%, transparent)',
    outline: '1px solid color-mix(in srgb, var(--w-color-primary) 45%, transparent)',
  },
  '& .cm-foldPlaceholder': {
    backgroundColor: 'var(--w-color-surface)',
    border: '1px solid var(--w-color-border)',
    color: 'var(--w-color-text-3)',
    padding: '0 var(--w-space-1)',
  },
  '& .cm-foldGutter .cm-gutterElement': {
    color: 'var(--w-color-text-3)',
    cursor: 'pointer',
  },
  '& .cm-searchMatch': {
    backgroundColor: 'color-mix(in srgb, var(--w-color-warning) 28%, transparent)',
  },
  '& .cm-searchMatch-selected': {
    backgroundColor: 'color-mix(in srgb, var(--w-color-primary) 32%, transparent)',
  },
  '& .cm-tooltip': {
    backgroundColor: 'var(--w-color-surface)',
    color: 'var(--w-color-text)',
    border: '1px solid var(--w-color-border)',
    borderRadius: 'var(--w-radius-sm)',
    boxShadow: 'var(--w-shadow-pop)',
  },
  '& .cm-tooltip-autocomplete > ul > li[aria-selected]': {
    backgroundColor: 'var(--w-color-primary-soft)',
    color: 'var(--w-color-selected-text)',
  },
  '& .cm-panel.cm-search': {
    backgroundColor: 'var(--w-color-surface)',
    color: 'var(--w-color-text)',
    borderBottom: '1px solid var(--w-color-border)',
    padding: 'var(--w-space-2) var(--w-space-3)',
    fontFamily: 'var(--w-font-family)',
    fontSize: 'var(--w-font-size-sm)',
  },
  '& .cm-panel.cm-search .cm-textfield': {
    backgroundColor: 'var(--w-color-surface-2)',
    color: 'var(--w-color-text)',
    border: '1px solid var(--w-color-border)',
    borderRadius: 'var(--w-radius-sm)',
    padding: '2px var(--w-space-1)',
  },
  '& .cm-panel.cm-search button': {
    backgroundColor: 'var(--w-color-surface-2)',
    color: 'var(--w-color-text-2)',
    border: '1px solid var(--w-color-border)',
    borderRadius: 'var(--w-radius-sm)',
    padding: '2px var(--w-space-1)',
  },
  '& .cm-panel.cm-search button:hover': {
    backgroundColor: 'var(--w-color-primary-soft)',
    color: 'var(--w-color-selected-text)',
  },
  '& .cm-panel.cm-search label': {
    color: 'var(--w-color-text-2)',
  },
})

export const walleSyntaxHighlighting = syntaxHighlighting(walleHighlightStyle)
