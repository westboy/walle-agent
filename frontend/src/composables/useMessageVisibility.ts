import { computed, onBeforeUnmount, onMounted, ref, watch, type Ref } from 'vue'

export interface MessageVisibilityOptions {
  rootMargin?: string
}

/**
 * 消息可见性只负责 IntersectionObserver 和 ID 集合，不持有消息对象。
 * rootMargin 形成轻量预取窗口；不可用环境回退为全部可见，避免功能缺失。
 */
export function useMessageVisibility(
  root: Ref<HTMLElement | undefined>,
  items: Ref<Array<{ id: string }>>,
  options: MessageVisibilityOptions = {},
) {
  const visibleIds = ref(new Set<string>())
  const initialized = ref(false)
  const settled = ref(false)
  let observer: IntersectionObserver | undefined
  let observedRoot: HTMLElement | undefined
  const observedElements = new Map<string, HTMLElement>()
  let knownIds = new Set<string>()
  const pendingIds = ref(new Set<string>())
  let signatureSource: Array<{ id: string }> | undefined
  let signatureLength = -1
  let signatureFirst = ''
  let signatureLast = ''
  let idsSignature = ''
  const structuralIds = computed(() => {
    const list = items.value
    const length = list.length
    const first = list[0]?.id ?? ''
    const last = list.at(-1)?.id ?? ''
    // 流式增量只替换消息对象或修改正文；ID 结构未变时保持 O(1)，避免每个输出帧断开重连观察器。
    if (list === signatureSource && length === signatureLength && first === signatureFirst && last === signatureLast) return idsSignature
    signatureSource = list
    signatureLength = length
    signatureFirst = first
    signatureLast = last
    idsSignature = list.map(item => item.id).join('\u0000')
    return idsSignature
  })

  function replaceVisible(next: Set<string>): void {
    initialized.value = true
    settled.value = true
    pendingIds.value = new Set()
    if (next.size === visibleIds.value.size && [...next].every(id => visibleIds.value.has(id))) return
    visibleIds.value = next
  }

  function isVisible(id: string): boolean {
    // SSR 没有视口与 IntersectionObserver，按全部可见回退，避免输出占位符。
    if (typeof window === 'undefined' || typeof document === 'undefined') return true
    if (visibleIds.value.has(id)) return true
    // 首次回调前保持占位，避免长会话在观察器建立前先 hydration 全部历史。
    // 初始化完成后，新消息在首次回调前仍按可见处理，避免新行短暂空白。
    return initialized.value && pendingIds.value.has(id)
  }

  function resetObservedRoot(): void {
    observer?.disconnect()
    observer = undefined
    observedRoot = undefined
    observedElements.clear()
    initialized.value = false
    visibleIds.value = new Set()
  }

  function refresh(): void {
    const element = root.value
    if (!element) return
    settled.value = false
    const nextIds = new Set(items.value.map(item => item.id))
    const nextPending = new Set(pendingIds.value)
    for (const id of nextIds) if (!knownIds.has(id)) nextPending.add(id)
    for (const id of nextPending) if (!nextIds.has(id)) nextPending.delete(id)
    pendingIds.value = nextPending
    knownIds = nextIds
    if (typeof IntersectionObserver === 'undefined') {
      resetObservedRoot()
      replaceVisible(new Set(items.value.map(item => item.id)))
      return
    }
    if (observedRoot !== element) resetObservedRoot()
    if (!observer) {
      observedRoot = element
      observer = new IntersectionObserver(entries => {
        const next = new Set(visibleIds.value)
        for (const entry of entries) {
          const id = (entry.target as HTMLElement).dataset.messageId
          if (!id) continue
          if (pendingIds.value.has(id)) {
            const nextPending = new Set(pendingIds.value)
            nextPending.delete(id)
            pendingIds.value = nextPending
          }
          if (entry.isIntersecting) next.add(id)
          else next.delete(id)
        }
        replaceVisible(next)
      }, { root: element, rootMargin: options.rootMargin ?? '600px 0px', threshold: 0 })
    }

    const present = new Map<string, HTMLElement>()
    for (const row of element.querySelectorAll<HTMLElement>('[data-message-id]')) {
      const id = row.dataset.messageId
      if (id && nextIds.has(id)) present.set(id, row)
    }
    for (const [id, row] of observedElements) {
      if (present.get(id) === row) continue
      observer.unobserve(row)
      observedElements.delete(id)
    }
    for (const [id, row] of present) {
      if (observedElements.has(id)) continue
      observer.observe(row)
      observedElements.set(id, row)
    }
  }

  watch(
    structuralIds,
    () => refresh(),
    { flush: 'post' },
  )
  watch(root, () => refresh(), { flush: 'post' })
  onMounted(refresh)
  onBeforeUnmount(() => {
    observer?.disconnect()
    observer = undefined
    observedElements.clear()
  })

  return { visibleIds, initialized, settled, isVisible, refresh }
}
