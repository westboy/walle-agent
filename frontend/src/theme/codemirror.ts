/* walle CodeMirror 主题：只引用设计令牌，浅色/暗色随 CSS 变量切换。
 * CodeMirror 6 当前版本由 EditorView 注入基础样式，这里补充品牌化外观。 */
import { HighlightStyle, syntaxHighlighting } from '@codemirror/language'
import { EditorView } from '@codemirror/view'
import { tags } from '@lezer/highlight'

// Windows 无边框窗口在最右/最下保留约 8px 原生缩放命中区。滚动条若只有 8px，
// 滑块中心会落进该区域并触发 HTLEFT/HTRIGHT，因此把命中区加宽、视觉滑块仍保持 8px。
export const CODE_EDITOR_SCROLLBAR_HIT_SIZE = 20
export const CODE_EDITOR_SCROLLBAR_THUMB_INSET = 6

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
    height: '100%',
    minHeight: 0,
    backgroundColor: 'var(--w-color-surface-2)',
    color: 'var(--w-color-text)',
    fontSize: 'var(--w-font-size-sm)',
    borderRadius: '0',
  },
  '&.cm-focused': {
    outline: 'none',
  },
  '& .cm-scroller': {
    '--cm-scrollbar-thumb': 'transparent',
    minHeight: 0,
    fontFamily: 'var(--w-font-mono)',
    lineHeight: 'var(--w-line-height)',
    // 命中区必须越过 Windows 原生缩放边框；透明边框让可见滑块仍为细滚动条。
    '&::-webkit-scrollbar': {
      width: `${CODE_EDITOR_SCROLLBAR_HIT_SIZE}px`,
      height: `${CODE_EDITOR_SCROLLBAR_HIT_SIZE}px`,
    },
    '&::-webkit-scrollbar-track': {
      background: 'transparent',
    },
    '&::-webkit-scrollbar-thumb': {
      backgroundColor: 'var(--cm-scrollbar-thumb)',
      backgroundClip: 'padding-box',
      border: `${CODE_EDITOR_SCROLLBAR_THUMB_INSET}px solid transparent`,
      borderRadius: '8px',
      transition: 'background-color 0.2s ease',
    },
    '&:hover::-webkit-scrollbar-thumb, &:focus-within::-webkit-scrollbar-thumb': {
      backgroundColor: 'var(--w-scrollbar-thumb)',
    },
    '&::-webkit-scrollbar-thumb:hover': {
      backgroundColor: 'var(--w-scrollbar-thumb-hover)',
    },
  },
  '& .cm-content': {
    padding: '0',
    caretColor: 'var(--w-color-primary)',
  },
  '& .cm-line': {
    padding: '0',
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
  // 搜索面板由 CodeMirror 直接创建，不经过 Vue 作用域样式；所有控件必须在这里
  // 显式重置基础主题的 70%/80% 字号、渐变按钮和浅色面板默认值。
  '& .cm-panels': {
    backgroundColor: 'var(--w-color-surface)',
    color: 'var(--w-color-text)',
    border: 0,
    borderRadius: 0,
    fontFamily: 'var(--w-font-family)',
    fontSize: 'var(--w-font-size-sm)',
  },
  '& .cm-panels-top': {
    borderBottom: '1px solid var(--w-color-border)',
  },
  '& .cm-panels-bottom': {
    borderTop: '1px solid var(--w-color-border)',
  },
  '& .cm-panel.cm-search': {
    display: 'flex',
    flexWrap: 'wrap',
    alignItems: 'center',
    gap: 'var(--w-space-1) var(--w-space-2)',
    padding: 'var(--w-space-2) calc(var(--w-space-8) + var(--w-space-2)) var(--w-space-2) var(--w-space-3)',
    backgroundColor: 'var(--w-color-surface)',
    color: 'var(--w-color-text)',
    border: 0,
    borderRadius: 0,
    boxShadow: 'none',
    fontFamily: 'var(--w-font-family)',
    fontSize: 'var(--w-font-size-sm)',
    lineHeight: 'var(--w-line-height)',
  },
  '& .cm-panel.cm-search br': {
    display: 'none',
  },
  '& .cm-panel.cm-search .cm-textfield': {
    flex: '0 1 220px',
    width: 'min(220px, 100%)',
    maxWidth: '100%',
    height: '26px',
    minHeight: '26px',
    margin: 0,
    padding: '0 var(--w-space-2)',
    backgroundColor: 'var(--w-color-surface-2)',
    color: 'var(--w-color-text)',
    border: '1px solid var(--w-color-border)',
    borderRadius: 'var(--w-radius-sm)',
    outline: 'none',
    fontFamily: 'var(--w-font-family)',
    fontSize: 'var(--w-font-size-sm)',
    lineHeight: 'normal',
  },
  '& .cm-panel.cm-search .cm-textfield:focus': {
    borderColor: 'var(--w-color-primary)',
    boxShadow: '0 0 0 2px color-mix(in srgb, var(--w-color-primary) 18%, transparent)',
  },
  '& .cm-panel.cm-search .cm-textfield::placeholder': {
    color: 'var(--w-color-text-3)',
  },
  '& .cm-panel.cm-search button': {
    flexShrink: 0,
    height: '26px',
    minHeight: '26px',
    margin: 0,
    padding: '0 var(--w-space-2)',
    backgroundColor: 'var(--w-color-surface-2)',
    backgroundImage: 'none',
    color: 'var(--w-color-text-2)',
    border: '1px solid var(--w-color-border)',
    borderRadius: 'var(--w-radius-sm)',
    appearance: 'none',
    fontFamily: 'var(--w-font-family)',
    fontSize: 'var(--w-font-size-sm)',
    fontWeight: 'var(--w-font-weight-medium)',
    lineHeight: 'normal',
    whiteSpace: 'nowrap',
    cursor: 'pointer',
  },
  '& .cm-panel.cm-search button:hover:not(:disabled)': {
    backgroundColor: 'var(--w-color-primary-soft)',
    color: 'var(--w-color-selected-text)',
  },
  '& .cm-panel.cm-search button:active:not(:disabled)': {
    backgroundColor: 'var(--w-color-selection-bg)',
  },
  '& .cm-panel.cm-search button:focus-visible': {
    outline: '2px solid var(--w-color-primary)',
    outlineOffset: '1px',
  },
  '& .cm-panel.cm-search button:disabled': {
    opacity: 0.5,
    cursor: 'default',
  },
  '& .cm-panel.cm-search label': {
    display: 'inline-flex',
    alignItems: 'center',
    gap: 'var(--w-space-1)',
    margin: 0,
    color: 'var(--w-color-text-2)',
    fontSize: 'var(--w-font-size-sm)',
    lineHeight: 'var(--w-line-height)',
    whiteSpace: 'nowrap',
    cursor: 'pointer',
    userSelect: 'none',
  },
  '& .cm-panel.cm-search input[type="checkbox"]': {
    width: '14px',
    height: '14px',
    margin: 0,
    accentColor: 'var(--w-color-primary)',
    cursor: 'pointer',
  },
  '& .cm-panel.cm-search button[name="close"]': {
    position: 'absolute',
    top: 'var(--w-space-2)',
    right: 'var(--w-space-2)',
    width: '26px',
    height: '26px',
    padding: 0,
    backgroundColor: 'transparent',
    backgroundImage: 'none',
    color: 'var(--w-color-text-3)',
    border: 0,
    borderRadius: 'var(--w-radius-sm)',
    fontSize: 'var(--w-font-size-lg)',
    lineHeight: 1,
  },
})

export const walleSyntaxHighlighting = syntaxHighlighting(walleHighlightStyle)
