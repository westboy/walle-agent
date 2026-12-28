<template>
  <div ref="rootEl" class="virtual-progress" :data-visible-blocks="virtualWindow.entries.length">
    <div class="virtual-progress-spacer" :style="{ height: `${virtualWindow.totalHeight}px` }">
      <div
        v-for="entry in virtualWindow.entries"
        :key="entry.item.id"
        class="virtual-progress-item"
        :data-block-id="entry.item.id"
        :style="{ transform: `translateY(${entry.offset}px)`, height: `${entry.height}px` }"
      >
        <div :ref="itemRef(entry.item.id)" class="virtual-progress-content">
          <slot :item="entry.item" :index="entry.index" />
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts" generic="T extends VirtualProgressItem">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { messageAtBottom } from '@/composables/messageScroll'
import { useMessageScrollInteractionObserver } from '@/composables/useMessageScrollInteraction'
import { VirtualProgressIndex, type VirtualProgressItem } from '@/composables/virtualProgress'

const props = withDefaults(defineProps<{
  items: T[]
  overscan?: number
  maxRendered?: number
  followTail?: boolean
  heightCache?: Map<string, number>
}>(), {
  overscan: 6,
  maxRendered: 120,
  followTail: false,
})

const rootEl = ref<HTMLElement>()
const scrollInteraction = useMessageScrollInteractionObserver()
const heights = props.heightCache ?? reactive(new Map<string, number>())
const itemElements = new Map<string, HTMLElement>()
const itemRefCallbacks = new Map<string, (element: Element | import('vue').ComponentPublicInstance | null) => void>()
const observedItemIds = new Set<string>()
const scrollOffset = ref(0)
const rootOffset = ref(0)
const viewportHeight = ref(800)
const followingBottom = ref(true)
let scrollParent: HTMLElement | Window | undefined
let resizeObserver: ResizeObserver | undefined
let frame = 0
let disposed = false
let pendingAnchorDelta = 0
let compensationQueued = false

const geometry = new VirtualProgressIndex(props.items, heights)
const geometryVersion = ref(0)
const virtualWindow = computed(() => {
  geometryVersion.value
  return geometry.window(
    Math.max(0, scrollOffset.value - rootOffset.value),
    viewportHeight.value,
    props.overscan,
    props.maxRendered,
  )
})
const renderedEntryIds = computed(() => virtualWindow.value.entries.map(entry => entry.item.id).join('\u0000'))

watch(() => props.items, (items) => {
  geometry.setItems(items)
  geometryVersion.value++
}, { flush: 'sync' })

function findScrollParent(element: HTMLElement): HTMLElement | Window {
  let parent = element.parentElement
  while (parent) {
    const style = getComputedStyle(parent)
    if (parent.classList.contains('message-list') || /(auto|scroll)/.test(style.overflowY)) return parent
    parent = parent.parentElement
  }
  return window
}

function updateFollowingBottom(): void {
  const parent = scrollParent
  if (parent instanceof HTMLElement) {
    followingBottom.value = messageAtBottom(parent.scrollTop, parent.clientHeight, parent.scrollHeight)
  } else if (parent) {
    followingBottom.value = messageAtBottom(window.scrollY, window.innerHeight, document.documentElement.scrollHeight)
  }
}

function setParentScrollTop(parent: HTMLElement, top: number): void {
  const maxScrollTop = Math.max(0, parent.scrollHeight - parent.clientHeight)
  const next = Math.max(0, Math.min(top, maxScrollTop))
  if (scrollInteraction) scrollInteraction.expectedScrollTop.value = next
  parent.scrollTop = next
}

function onParentScroll(): void {
  // 先同步底部状态，避免 ResizeObserver 在下一帧前使用旧的跟随意图。
  updateFollowingBottom()
  scheduleMeasure()
}

function measureViewport(): void {
  const root = rootEl.value
  if (!root) return
  const parent = findScrollParent(root)
  scrollParent = parent
  if (parent instanceof HTMLElement) {
    rootOffset.value = root.getBoundingClientRect().top - parent.getBoundingClientRect().top + parent.scrollTop
    viewportHeight.value = parent.clientHeight
    scrollOffset.value = parent.scrollTop
  } else {
    rootOffset.value = root.getBoundingClientRect().top + window.scrollY
    viewportHeight.value = window.innerHeight
    scrollOffset.value = window.scrollY
  }
  updateFollowingBottom()
}

function scheduleMeasure(): void {
  if (frame) return
  frame = requestAnimationFrame(() => {
    frame = 0
    measureViewport()
  })
}

function itemRef(id: string): (element: Element | import('vue').ComponentPublicInstance | null) => void {
  let callback = itemRefCallbacks.get(id)
  if (!callback) {
    callback = element => setItemRef(id, element)
    itemRefCallbacks.set(id, callback)
  }
  return callback
}

function setItemRef(id: string, element: Element | import('vue').ComponentPublicInstance | null): void {
  if (element instanceof HTMLElement) {
    itemElements.set(id, element)
    if (resizeObserver && !observedItemIds.has(id)) {
      resizeObserver.observe(element)
      observedItemIds.add(id)
    }
  } else {
    const previous = itemElements.get(id)
    if (previous) resizeObserver?.unobserve(previous)
    observedItemIds.delete(id)
    itemElements.delete(id)
  }
}

function syncObservedItems(): void {
  if (!resizeObserver) return
  const nextIds = new Set(virtualWindow.value.entries.map(entry => entry.item.id))
  for (const id of observedItemIds) {
    if (nextIds.has(id)) continue
    const element = itemElements.get(id)
    if (element) resizeObserver.unobserve(element)
    observedItemIds.delete(id)
  }
  for (const id of nextIds) {
    if (observedItemIds.has(id)) continue
    const element = itemElements.get(id)
    if (!element) continue
    resizeObserver.observe(element)
    observedItemIds.add(id)
  }
}

function measureItem(id: string, element: HTMLElement, visibleStart = virtualWindow.value.visibleStart): void {
  const height = Math.ceil(element.getBoundingClientRect().height || element.offsetHeight)
  if (height <= 0) return
  const index = geometry.indexOf(id)
  if (index === undefined) return
  const previousHeight = geometry.offsetAt(index + 1) - geometry.offsetAt(index)
  if (height === previousHeight) return
  const aboveViewport = index < visibleStart
  heights.set(id, height)
  geometry.setHeight(id, height)
  geometryVersion.value++
  // 上方块变高会推动当前视口；滚轮位移由用户负责，布局位移在这里一次性补偿。
  if (aboveViewport && !followingBottom.value) pendingAnchorDelta += height - previousHeight
  scheduleCompensation()
}

function scheduleCompensation(): void {
  if (compensationQueued) return
  compensationQueued = true
  void nextTick(() => {
    compensationQueued = false
    if (disposed) return
    const parent = scrollParent
    const delta = pendingAnchorDelta
    pendingAnchorDelta = 0
    // 原生滚动条拖拽由指针直接控制坐标；滚轮/惯性滚动只抑制拖拽，不抑制高度补偿。
    if (scrollInteraction?.dragging.value) return
    if (parent instanceof HTMLElement) {
      if (delta && !followingBottom.value) setParentScrollTop(parent, parent.scrollTop + delta)
      if (props.followTail && followingBottom.value) setParentScrollTop(parent, parent.scrollHeight)
    } else if (parent && props.followTail && followingBottom.value) {
      window.scrollTo({ top: document.documentElement.scrollHeight })
    }
  })
}

function measureVisibleItems(): void {
  const visibleStart = virtualWindow.value.visibleStart
  for (const entry of virtualWindow.value.entries) {
    const element = itemElements.get(entry.item.id)
    if (element) measureItem(entry.item.id, element, visibleStart)
  }
}

watch(renderedEntryIds, () => {
  void nextTick(() => {
    if (disposed) return
    syncObservedItems()
    measureVisibleItems()
  })
}, { flush: 'post' })

watch(() => props.items.length, (length, previousLength) => {
  // 追加块不需要遍历全部 ID 清理缓存；只在窗口缩小时移除已消失块的高度。
  if (previousLength !== undefined && length < previousLength) {
    const ids = new Set(props.items.map(item => item.id))
    for (const id of heights.keys()) {
      if (!ids.has(id)) heights.delete(id)
    }
  }
  void nextTick(() => {
    if (disposed) return
    measureViewport()
    measureVisibleItems()
  })
}, { flush: 'post' })

watch(() => props.followTail, (follow) => {
  if (!follow) return
  void nextTick(() => {
    if (disposed || scrollInteraction?.active.value) return
    const parent = scrollParent
    if (parent instanceof HTMLElement) setParentScrollTop(parent, parent.scrollHeight)
    else if (parent) window.scrollTo({ top: document.documentElement.scrollHeight })
  })
})

onMounted(() => {
  measureViewport()
  const parent = scrollParent
  if (parent instanceof HTMLElement) parent.addEventListener('scroll', onParentScroll, { passive: true })
  else window.addEventListener('scroll', onParentScroll, { passive: true })
  window.addEventListener('resize', scheduleMeasure)
  if (typeof ResizeObserver !== 'undefined') {
    resizeObserver = new ResizeObserver(entries => {
      for (const entry of entries) {
        const id = entry.target.parentElement?.dataset.blockId
        if (id) measureItem(id, entry.target as HTMLElement)
      }
      scheduleMeasure()
    })
    if (rootEl.value) resizeObserver.observe(rootEl.value)
    if (parent instanceof HTMLElement) resizeObserver.observe(parent)
  }
  void nextTick(() => {
    syncObservedItems()
    measureVisibleItems()
  })
})

onBeforeUnmount(() => {
  disposed = true
  if (frame) cancelAnimationFrame(frame)
  const parent = scrollParent
  if (parent instanceof HTMLElement) parent.removeEventListener('scroll', onParentScroll)
  else window.removeEventListener('scroll', onParentScroll)
  window.removeEventListener('resize', scheduleMeasure)
  resizeObserver?.disconnect()
  observedItemIds.clear()
  itemRefCallbacks.clear()
})
</script>

<style scoped>
.virtual-progress { position: relative; min-width: 0; }
.virtual-progress-spacer { position: relative; width: 100%; }
.virtual-progress-item {
  position: absolute;
  top: 0;
  left: 0;
  width: 100%;
  min-width: 0;
  overflow: hidden;
  overflow-anchor: none;
}
.virtual-progress-content { min-width: 0; }
</style>
