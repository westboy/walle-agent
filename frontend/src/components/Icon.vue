/* Icon：内联 SVG 图标集（stroke 风格，跟随 currentColor）。
 * 不引图标库依赖（工程契约 §1.1：新增依赖前先确认无同等能力），
 * 按需在此注册路径。 */
<template>
  <svg
    class="w-icon"
    viewBox="0 0 24 24"
    fill="none"
    stroke="currentColor"
    stroke-width="1.8"
    stroke-linecap="round"
    stroke-linejoin="round"
    aria-hidden="true"
  >
    <template v-for="(d, i) in paths" :key="i">
      <path v-if="isPath(d)" :d="pathData(d)" />
      <circle v-else-if="isCircle(d)" :cx="circleData(d)[0]" :cy="circleData(d)[1]" :r="circleData(d)[2]" />
    </template>
  </svg>
</template>

<script setup lang="ts">
import { computed } from 'vue'

type IconPath = string | { d: string }
type IconCircle = { circle: [number, number, number] }

function isPath(value: IconPath | IconCircle): value is IconPath {
  return typeof value === 'string' || 'd' in value
}

function isCircle(value: IconPath | IconCircle): value is IconCircle {
  return !isPath(value)
}

function pathData(value: IconPath): string {
  return typeof value === 'string' ? value : value.d
}

function circleData(value: IconCircle): [number, number, number] {
  return value.circle
}

const PATHS: Record<string, (IconPath | IconCircle)[]> = {
  plus: ['M12 5v14', 'M5 12h14'],
  chat: ['M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z', 'M8 9h8', 'M8 13h5'],
  message: ['M4 4h16v12H8l-4 4z', 'M8 8h8', 'M8 12h5'],
  'chat-plus': ['M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z', 'M12 7v6', 'M9 10h6'],
  target: [{ circle: [12, 12, 9] }, { circle: [12, 12, 5] }, { circle: [12, 12, 1] }],
  zap: ['M13 2L3 14h9l-1 8 10-12h-9l1-8z'],
  package: ['M21 8l-9-5-9 5v8l9 5 9-5z', 'M3 8l9 5 9-5', 'M12 13v8'],
  plug: ['M9 7V3', 'M15 7V3', 'M6 7v4a6 6 0 0 0 12 0V7', 'M6 7h12', 'M12 17v5'],
  book: ['M2 4h6a4 4 0 0 1 4 4v14a3 3 0 0 0-3-3H2z', 'M22 4h-6a4 4 0 0 0-4 4v14a3 3 0 0 1 3-3h7z'],
  chart: ['M18 20V10', 'M12 20V4', 'M6 20v-6'],
  radio: [{ circle: [12, 12, 2] }, 'M4.9 19.1a10 10 0 0 1 0-14.2', 'M7.8 16.2a6 6 0 0 1 0-8.4', 'M16.2 7.8a6 6 0 0 1 0 8.4', 'M19.1 4.9a10 10 0 0 1 0 14.2'],
  sliders: ['M4 21v-7', 'M4 10V3', 'M12 21v-9', 'M12 8V3', 'M20 21v-5', 'M20 12V3', 'M1 14h6', 'M9 8h6', 'M17 16h6'],
  gear: ['M12 8a4 4 0 1 0 0 8 4 4 0 0 0 0-8z', 'M19.4 15a1.7 1.7 0 0 0 .3 1.9l.1.1-2.8 2.8-.1-.1a1.7 1.7 0 0 0-1.9-.3 1.7 1.7 0 0 0-1 1.6v.2h-4V21a1.7 1.7 0 0 0-1-1.6 1.7 1.7 0 0 0-1.9.3l-.1.1L4.2 17l.1-.1a1.7 1.7 0 0 0 .3-1.9A1.7 1.7 0 0 0 3 14H2.8v-4H3a1.7 1.7 0 0 0 1.6-1 1.7 1.7 0 0 0-.3-1.9L4.2 7 7 4.2l.1.1A1.7 1.7 0 0 0 9 4.6 1.7 1.7 0 0 0 10 3v-.2h4V3a1.7 1.7 0 0 0 1 1.6 1.7 1.7 0 0 0 1.9-.3l.1-.1L19.8 7l-.1.1a1.7 1.7 0 0 0-.3 1.9 1.7 1.7 0 0 0 1.6 1h.2v4H21a1.7 1.7 0 0 0-1.6 1z'],
  sun: [{ circle: [12, 12, 4] }, 'M12 2v2', 'M12 20v2', 'M4.9 4.9l1.4 1.4', 'M17.7 17.7l1.4 1.4', 'M2 12h2', 'M20 12h2', 'M4.9 19.1l1.4-1.4', 'M17.7 6.3l1.4-1.4'],
  moon: ['M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8z'],
  layers: ['M12 2L2 7l10 5 10-5z', 'M2 12l10 5 10-5', 'M2 17l10 5 10-5'],
  activity: ['M22 12h-4l-3 9L9 3l-3 9H2'],
  copy: ['M9 9h11v11H9z', 'M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1'],
  'select-all': ['M4 9V4h5', 'M15 4h5v5', 'M20 15v5h-5', 'M9 20H4v-5', 'M8 8h8v8H8z'],
  'thumb-up': ['M7 10v11H3V10z', 'M7 19h10a2 2 0 0 0 2-1.6l1-7A2 2 0 0 0 18 8h-5l1-4a2 2 0 0 0-2-2.4L7 10v9z'],
  'thumb-down': ['M7 14V3H3v11z', 'M7 5h10a2 2 0 0 1 2 1.6l1 7A2 2 0 0 1 18 16h-5l1 4a2 2 0 0 1-2 2.4L7 14z'],
  dots: [{ circle: [5, 12, 1] }, { circle: [12, 12, 1] }, { circle: [19, 12, 1] }],
  trash: ['M3 6h18', 'M8 6V4h8v2', 'M19 6l-1 14H6L5 6', 'M10 11v5', 'M14 11v5'],
  edit: ['M12 20h9', 'M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4z'],
  pin: ['M12 17v5', 'M9 3h6l-1 6 4 3H6l4-3z'],
  clock: [{ circle: [12, 12, 9] }, 'M12 7v5l3 2'],
  calendar: ['M5 4h14a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2z', 'M3 10h18', 'M8 2v4', 'M16 2v4'],
  refresh: ['M21 12a9 9 0 1 1-2.6-6.4', 'M21 3v6h-6'],
  play: ['M6 4l14 8-14 8z'],
  pause: ['M6 4h4v16H6z', 'M14 4h4v16h-4z'],
  check: ['M20 6L9 17l-5-5'],
  'check-circle': [{ circle: [12, 12, 9] }, 'M8 12l3 3 5-6'],
  alert: ['M12 3l10 18H2z', 'M12 10v5', 'M12 18.5v.5'],
  info: [{ circle: [12, 12, 9] }, 'M12 11v5', 'M12 8h.01'],
  server: ['M3 4h18v6H3z', 'M3 14h18v6H3z', 'M7 7h.01', 'M7 17h.01'],
  database: ['M12 3c4.4 0 8 1.3 8 3s-3.6 3-8 3-8-1.3-8-3 3.6-3 8-3z', 'M20 6v6c0 1.7-3.6 3-8 3s-8-1.3-8-3V6', 'M20 12v6c0 1.7-3.6 3-8 3s-8-1.3-8-3v-6'],
  brain: ['M12 5a3 3 0 1 0-5.9-.7A3 3 0 0 0 4 7c-1.2.7-2 2-2 3.5S2.8 13.3 4 14a3 3 0 0 0 5.9.7A3 3 0 0 0 12 13z', 'M12 5a3 3 0 1 1 5.9-.7A3 3 0 0 1 20 7c1.2.7 2 2 2 3.5s-.8 2.8-2 3.5a3 3 0 0 1-5.9.7A3 3 0 0 1 12 13z'],
  file: ['M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z', 'M14 2v6h6', 'M8 13h8', 'M8 17h5'],
  folder: ['M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z'],
  'folder-plus': ['M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z', 'M12 11v6', 'M9 14h6'],
  'folder-open': ['M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v2', 'M3 9h18l-2 10H5L3 9z'],
  'file-text': ['M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z', 'M14 2v6h6', 'M8 13h8', 'M8 17h8', 'M8 21h5'],
  'file-markdown': ['M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z', 'M14 2v6h6', 'M7 16l2-2 2 2', 'M13 16l2-2 2 2', 'M12 14v6'],
  'file-code': ['M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z', 'M14 2v6h6', 'M10 12l-2 2 2 2', 'M14 12l2 2-2 2'],
  'file-image': ['M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z', 'M14 2v6h6', { circle: [8, 11, 1] }, 'M7 18l3-3 2 2 2-3 3 4'],
  'file-pdf': ['M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z', 'M14 2v6h6', 'M8 12h8', 'M8 16h8', 'M8 20h5', 'M11 9h2'],
  'file-table': ['M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z', 'M14 2v6h6', 'M8 13h8v8H8z', 'M8 17h8', 'M12 13v8'],
  'file-presentation': ['M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z', 'M14 2v6h6', 'M8 12h8', 'M12 12v6', 'M9 21h6'],
  terminal: ['M4 17l5-5-5-5', 'M12 19h8'],
  search: [{ circle: [11, 11, 7] }, 'M21 21l-4.3-4.3'],
  filter: ['M4 6h16', 'M7 12h10', 'M10 18h4'],
  key: ['M15 7a4 4 0 1 0-4 4l-6 6v3h3l6-6a4 4 0 0 0 1-7z'],
  globe: [{ circle: [12, 12, 9] }, 'M3 12h18', 'M12 3a14 14 0 0 0 0 18 14 14 0 0 0 0-18z'],
  cpu: ['M6 6h12v12H6z', 'M9 9h6v6H9z', 'M9 2v2', 'M15 2v2', 'M9 20v2', 'M15 20v2', 'M2 9h2', 'M2 15h2', 'M20 9h2', 'M20 15h2'],
  list: ['M8 6h13', 'M8 12h13', 'M8 18h13', 'M3 6h.01', 'M3 12h.01', 'M3 18h.01'],
  'clipboard-list': ['M16 4h2a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2h2', 'M9 2h6v4H9z', 'M12 11h4', 'M12 17h4', 'M8 11h.01', 'M8 17h.01'],
  download: ['M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4', 'M7 10l5 5 5-5', 'M12 15V3'],
  external: ['M14 3h7v7', 'M21 3l-9 9', 'M19 14v5a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V7a2 2 0 0 1 2-2h5'],
  send: ['M22 2L11 13', 'M22 2l-7 20-4-9-9-4z'],
  'arrow-up': ['M12 19V5', 'M5 12l7-7 7 7'],
  square: ['M7 7h10v10H7z'],
  minimize: ['M5 12h14'],
  maximize: ['M5 5h14v14H5z'],
  restore: ['M8 8h11v11H8z', 'M5 16V5h11'],
  close: ['M6 6l12 12', 'M18 6L6 18'],
  columns: ['M3.5 3.5h17v17h-17z', 'M12 3.5v17'],
  'sidebar-collapse': ['M3 5h18v14H3z', 'M15 5v14'],
  'sidebar-expand': ['M3 5h18v14H3z', 'M9 5v14'],
  'chevron-down': ['M6 9l6 6 6-6'],
  'chevron-right': ['M9 6l6 6-6 6'],
  'chevron-left': ['M15 6l-6 6 6 6'],
  'expand-all': ['M7 10l5-5 5 5', 'M7 14l5 5 5-5'],
  'collapse-all': ['M7 4l5 5 5-5', 'M7 20l5-5 5 5'],
  git: ['M6 3v12', { circle: [6, 18, 3] }, { circle: [18, 6, 3] }, 'M18 9v9', 'M15 6h6'],
  eye: ['M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7-10-7-10-7z', { circle: [12, 12, 3] }],
  code: ['M7 7l-5 5 5 5', 'M17 7l5 5-5 5', 'M14 4l-4 16'],
  wrap: ['M3 6h18', 'M3 10h18', 'M3 14h11a3 3 0 0 1 0 6h-3', 'm14 17-3 3 3 3'],
}

const props = defineProps<{ name: keyof typeof PATHS | string }>()

const paths = computed(() => PATHS[props.name] ?? PATHS.dots)
</script>

<style scoped>
.w-icon { width: 1em; height: 1em; flex-shrink: 0; }
</style>
