import { inject, provide, ref, type InjectionKey, type Ref } from 'vue'

export interface MessageScrollInteractionState {
  active: Ref<boolean>
  /** 原生滚动条拖拽会直接竞争 scrollTop；滚轮/惯性滚动仍需要布局补偿。 */
  dragging: Ref<boolean>
  expectedScrollTop: Ref<number | null>
  markUserScroll: () => void
}

const messageScrollInteractionKey: InjectionKey<MessageScrollInteractionState> = Symbol('walle-message-scroll-interaction')

/** 消息列表提供滚动交互状态；expectedScrollTop 用于区分自身补偿与用户/原生滚动。 */
export function useMessageScrollInteractionState(markUserScroll: () => void): MessageScrollInteractionState {
  const state: MessageScrollInteractionState = {
    active: ref(false),
    dragging: ref(false),
    expectedScrollTop: ref(null),
    markUserScroll,
  }
  provide(messageScrollInteractionKey, state)
  return state
}

/** 虚拟列表位于消息列表内时读取共享状态；独立使用时不启用共享抑制。 */
export function useMessageScrollInteractionObserver(): MessageScrollInteractionState | undefined {
  return inject(messageScrollInteractionKey, undefined)
}
