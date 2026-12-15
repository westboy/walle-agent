/* theme/naive.ts：把 walle 设计令牌（tokens.css，唯一事实来源）映射为 naive-ui 主题。
 * 背景：应用此前未对 naive-ui 做任何主题化，组件全部按默认亮色主题渲染
 * （默认绿主色、暗色下白色输入框），与自有暗色表面 + 橙色令牌直接冲突。
 * 令牌在运行时从 CSS 自定义属性读取，主题切换（data-theme）后 computed 重新求值。 */
import { computed } from 'vue'
import { darkTheme, type GlobalTheme, type GlobalThemeOverrides } from 'naive-ui'
import { useTheme } from '../composables/useTheme'

function readToken(name: string): string {
  return getComputedStyle(document.documentElement).getPropertyValue(name).trim()
}

function buildOverrides(): GlobalThemeOverrides {
  const c = readToken
  const primary = c('--w-color-primary')
  const primaryHover = c('--w-color-primary-hover')
  const border = c('--w-color-border')
  const surface2 = c('--w-color-surface-2')
  const text3 = c('--w-color-text-3')
  const radiusSm = c('--w-radius-sm')
  const radiusMd = c('--w-radius-md')

  return {
    common: {
      // 主色与语义色（walle 橙）
      primaryColor: primary,
      primaryColorHover: primaryHover,
      primaryColorPressed: primaryHover,
      primaryColorSuppl: primary,
      infoColor: c('--w-color-info'),
      infoColorHover: c('--w-color-info'),
      infoColorPressed: c('--w-color-info'),
      infoColorSuppl: c('--w-color-info'),
      successColor: c('--w-color-success'),
      successColorHover: c('--w-color-success'),
      successColorPressed: c('--w-color-success'),
      successColorSuppl: c('--w-color-success'),
      warningColor: c('--w-color-warning'),
      warningColorHover: c('--w-color-warning'),
      warningColorPressed: c('--w-color-warning'),
      warningColorSuppl: c('--w-color-warning'),
      errorColor: c('--w-color-danger'),
      errorColorHover: c('--w-color-danger'),
      errorColorPressed: c('--w-color-danger'),
      errorColorSuppl: c('--w-color-danger'),

      // 文本与图标
      textColor1: c('--w-color-text'),
      textColor2: c('--w-color-text-2'),
      textColor3: text3,
      textColorDisabled: text3,
      placeholderColor: text3,
      placeholderColorDisabled: text3,
      iconColor: c('--w-color-text-2'),
      iconColorHover: c('--w-color-text'),
      iconColorPressed: c('--w-color-text'),
      iconColorDisabled: text3,

      // 表面与边框（暗色模式由此接管输入框/卡片/弹层底色）
      bodyColor: c('--w-color-bg'),
      cardColor: c('--w-color-surface'),
      modalColor: c('--w-color-surface'),
      popoverColor: c('--w-color-surface'),
      tableColor: c('--w-color-surface'),
      inputColor: surface2,
      inputColorDisabled: surface2,
      actionColor: surface2,
      hoverColor: surface2,
      pressedColor: border,
      buttonColor2: c('--w-color-surface'),
      buttonColor2Hover: surface2,
      buttonColor2Pressed: border,
      tagColor: surface2,
      clearColor: text3,
      clearColorHover: c('--w-color-text'),
      clearColorPressed: c('--w-color-text'),
      borderColor: border,
      dividerColor: border,
      scrollbarColor: border,
      scrollbarColorHover: text3,

      // 形状与排版（桌面密度）
      borderRadius: radiusSm,
      borderRadiusSmall: '4px',
      fontFamily: c('--w-font-family'),
      fontFamilyMono: c('--w-font-mono'),
      fontWeight: c('--w-font-weight-normal'),
      fontWeightStrong: c('--w-font-weight-semibold'),
      fontSize: c('--w-font-size'),
      fontSizeSmall: c('--w-font-size-sm'),
      fontSizeMini: c('--w-font-size-xs'),
      fontSizeTiny: c('--w-font-size-xs'),
      fontSizeMedium: c('--w-font-size-lg'),
      fontSizeLarge: '16px',
      lineHeight: '1.6',
      heightSmall: '26px',
      heightMedium: '30px',
      heightLarge: '36px',
      boxShadow1: '0 1px 2px rgba(0, 0, 0, 0.05)',
      boxShadow2: '0 4px 16px rgba(0, 0, 0, 0.10)',
      boxShadow3: '0 8px 32px rgba(0, 0, 0, 0.14)',
    },
    Button: {
      textColorPrimary: c('--w-color-on-primary'),
      textColorHoverPrimary: c('--w-color-on-primary'),
      textColorPressedPrimary: c('--w-color-on-primary'),
      textColorFocusPrimary: c('--w-color-on-primary'),
      textColorDisabledPrimary: c('--w-color-on-primary'),
    },
    Card: {
      borderRadius: radiusMd,
      borderColor: border,
    },
    Tag: {
      borderRadius: '4px',
      borderColor: border,
      textColorInfo: c('--w-color-info-text'),
      textColorSuccess: c('--w-color-success-text'),
      textColorWarning: c('--w-color-warning-text'),
      textColorError: c('--w-color-danger-text'),
    },
    Input: {
      borderFocus: primary,
      borderHover: primaryHover,
    },
    Select: {
      menuColor: c('--w-color-surface'),
      borderRadius: radiusSm,
    },
    Dropdown: {
      color: c('--w-color-surface'),
      borderRadius: radiusSm,
      optionColorHover: surface2,
    },
    Popover: {
      // 普通浮层沿用 common.popoverColor，Tooltip 保留配套的背景与文字色。
      borderRadius: radiusSm,
      padding: '10px 12px',
    },
    Modal: {
      borderRadius: radiusMd,
    },
    Message: {
      borderRadius: radiusSm,
      padding: '8px 14px',
      fontSize: c('--w-font-size'),
    },
    Dialog: {
      borderRadius: radiusMd,
    },
    Tooltip: {
      borderRadius: '4px',
      padding: '4px 8px',
    },
    Empty: {
      textColor: text3,
    },
  }
}

/** naive-ui 主题：暗色用内置 darkTheme 打底 + 令牌覆盖，亮色仅覆盖。
 * themeOverrides 显式依赖 effective：令牌经 getComputedStyle 读取（非响应式），
 * 主题切换时必须重新求值，否则覆盖值停留在旧主题。 */
export function useNaiveTheme() {
  const { effective } = useTheme()
  const theme = computed<GlobalTheme | null>(() => (effective.value === 'dark' ? darkTheme : null))
  const themeOverrides = computed<GlobalThemeOverrides>(() => {
    void effective.value
    return buildOverrides()
  })
  return { theme, themeOverrides }
}
