<template>
  <main
    class="companion-view"
    :class="{ 'is-resting': status === 'resting', 'is-input-open': inputOpen, 'is-menu-open': menuOpen, 'is-hidden': !companion.visible }"
    @contextmenu.prevent="toggleMenu"
    @blur.capture="onBlur"
  >
    <div class="companion-stage">
      <div class="companion-overlay">
        <CompanionBubble
          v-if="companion.bubble && showBubble"
          :text="companion.bubble.text"
          :tone="companion.bubble.tone"
          @open="openMain"
          @close="companion.dismissBubble"
        />
        <p
          v-if="desktopIndicator"
          class="companion-desktop-state"
          :class="{ 'is-other-active': companion.desktop.otherAppActive }"
          role="status"
          aria-live="polite"
        >
          <span class="companion-desktop-dot" aria-hidden="true"></span>
          {{ desktopIndicator }}
        </p>
        <p v-if="displayError" class="companion-error" role="alert">{{ displayError }}</p>
      </div>
      <button
        class="companion-trigger"
        type="button"
        aria-label="打开 walle 当前对话"
        @click="openMain"
        @pointerenter="curious = true"
        @pointerleave="curious = false"
        @focusin="curious = true"
        @focusout="curious = false"
      >
        <CompanionCharacter :status="status" :curious="curious" />
      </button>
    </div>

    <div v-if="!inputOpen" class="companion-actions" aria-label="伙伴操作">
      <button type="button" @click="openInput">对话</button>
      <button type="button" @click="openMain">打开</button>
      <button type="button" aria-haspopup="menu" :aria-expanded="menuOpen" @click="menuOpen = !menuOpen">更多</button>
    </div>

    <CompanionInput
      v-if="inputOpen"
      v-model="draft"
      :sending="companion.sending"
      :generating="companion.generating"
      @submit="submit"
      @cancel="closeInput"
    />

    <div v-if="menuOpen" class="companion-menu" role="menu" aria-label="小瓦菜单" @click.stop @contextmenu.stop>
      <button type="button" role="menuitem" @click="runAction('open')">打开 walle</button>
      <button type="button" role="menuitem" @click="runAction('dialogue')">对话</button>
      <button type="button" role="menuitem" @click="runAction('mute')">{{ companion.settings.muted ? '取消静音' : '静音' }}</button>
      <button type="button" role="menuitem" @click="runAction('rest')">{{ companion.settings.resting ? '唤醒' : '休息' }}</button>
      <button type="button" role="menuitem" @click="runAction('settings')">设置</button>
      <button type="button" role="menuitem" @click="runAction('hide')">隐藏小瓦</button>
    </div>
  </main>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { Events, type CompanionDesktopObservationDTO, type CompanionSettingsDTO } from '@/api'
import CompanionBubble from '@/components/companion/CompanionBubble.vue'
import CompanionCharacter from '@/components/companion/CompanionCharacter.vue'
import CompanionInput from '@/components/companion/CompanionInput.vue'
import { useCompanionStore } from '@/stores/companion'

const companion = useCompanionStore()
const inputOpen = ref(false)
const menuOpen = ref(false)
const draft = ref('')
const loadError = ref(false)
const actionError = ref('')
const curious = ref(false)

const status = computed(() => companion.status)
const showBubble = computed(() => !inputOpen.value && !companion.settings.muted && !companion.settings.resting)
const desktopIndicator = computed(() => {
  if (inputOpen.value) return ''
  if (!companion.desktop.authorized && companion.desktop.state !== 'unavailable') return ''
  return companion.desktop.message || '前台状态观察暂不可用。'
})
const displayError = computed(() => loadError.value
  ? '伙伴加载失败，请打开设置重试。'
  : actionError.value || companion.error || companion.shortcutError)

async function openMain(): Promise<void> {
  menuOpen.value = false
  try {
    await companion.openMain()
  } catch {
    loadError.value = true
  }
}

function openInput(): void {
  menuOpen.value = false
  inputOpen.value = true
  void companion.refreshGenerating()
  void companion.refreshSnapshot()
}

function toggleInput(): void {
  if (inputOpen.value) closeInput()
  else openInput()
}

function closeInput(): void {
  inputOpen.value = false
}

async function submit(): Promise<void> {
  const result = await companion.send(draft.value)
  if (!result) return
  draft.value = ''
  inputOpen.value = false
}

function toggleMenu(): void {
  menuOpen.value = !menuOpen.value
}

async function runAction(action: 'open' | 'dialogue' | 'mute' | 'rest' | 'settings' | 'hide'): Promise<void> {
  menuOpen.value = false
  actionError.value = ''
  try {
    if (action === 'open') await openMain()
    else if (action === 'dialogue') openInput()
    else if (action === 'mute') await companion.setMuted(!companion.settings.muted)
    else if (action === 'rest') await companion.setResting(!companion.settings.resting)
    else if (action === 'settings') await companion.openSettings()
    else await companion.hide()
  } catch {
    actionError.value = '操作未完成，请重试。'
  }
}

function onBlur(event: FocusEvent): void {
  const current = event.currentTarget as HTMLElement | null
  const next = event.relatedTarget as Node | null
  if (current && next && current.contains(next)) return
  menuOpen.value = false
}

function onGlobalKeydown(event: KeyboardEvent): void {
  if (event.key === 'Escape') menuOpen.value = false
}

function eventText(event: any): string {
  return String(event?.data ?? event ?? '')
}

function eventData<T>(event: any): T {
  return (event?.data ?? event) as T
}

let stopShortcut: (() => void) | null = null
let stopShortcutStatus: (() => void) | null = null
let stopChat: (() => void) | null = null
let stopVisibility: (() => void) | null = null
let stopSettings: (() => void) | null = null
let stopRefresh: (() => void) | null = null
let stopDesktop: (() => void) | null = null

onMounted(() => {
  stopShortcut = Events.On('companion:toggle-input', toggleInput)
  stopShortcutStatus = Events.On('companion:shortcut-status', (event: any) => {
    companion.applyShortcutError(eventText(event))
  })
  stopChat = Events.On('chat:event', (event: any) => companion.applyStreamEvent(event))
  stopVisibility = Events.On('companion:visibility', (event: any) => companion.setVisible(Boolean(eventData<boolean>(event))))
  stopSettings = Events.On('companion:settings-changed', (event: any) => companion.applySettings(eventData<CompanionSettingsDTO>(event)))
  stopRefresh = Events.On('companion:refresh-snapshot', () => { void companion.refreshSnapshot() })
  stopDesktop = Events.On('companion:desktop-observation-changed', (event: any) => companion.applyDesktopObservation(eventData<CompanionDesktopObservationDTO>(event)))
  window.addEventListener('keydown', onGlobalKeydown)
  window.addEventListener('blur', onWindowBlur)
  void companion.load().catch(() => { loadError.value = true })
})

function onWindowBlur(): void {
  menuOpen.value = false
}

onUnmounted(() => {
  stopShortcut?.()
  stopShortcutStatus?.()
  stopChat?.()
  stopVisibility?.()
  stopSettings?.()
  stopRefresh?.()
  stopDesktop?.()
  window.removeEventListener('keydown', onGlobalKeydown)
  window.removeEventListener('blur', onWindowBlur)
})
</script>

<style scoped>
.companion-view {
  position: relative;
  width: 100%;
  height: 100%;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 8px;
  padding: 12px;
  overflow: hidden;
  background: transparent;
  color: var(--w-color-text);
  user-select: none;
  -webkit-app-region: no-drag;
}
.companion-overlay {
  position: absolute;
  left: 50%;
  bottom: calc(100% + 8px);
  z-index: 4;
  display: flex;
  flex-direction: column-reverse;
  align-items: center;
  gap: 6px;
  width: max-content;
  max-width: min(280px, calc(100vw - 24px));
  transform: translateX(-50%);
  pointer-events: none;
}
.companion-overlay :deep(.companion-bubble) { pointer-events: auto; }
.companion-stage {
  position: relative;
  z-index: 1;
  width: min(160px, 66.666%);
  display: grid;
  place-items: center;
  transition: width 150ms ease;
  -webkit-app-region: drag;
}
.companion-stage :deep(.companion-character) { width: 100%; }
.companion-trigger {
  display: grid;
  place-items: center;
  padding: 0;
  border: 0;
  border-radius: 28px;
  background: transparent;
  color: inherit;
  cursor: grab;
  transition: transform 160ms ease;
  -webkit-app-region: drag;
}
.companion-trigger:hover { transform: translateY(-2px); }
.companion-trigger:active {
  cursor: grabbing;
  transform: translateY(0) scale(.97);
  outline: 1px dashed color-mix(in srgb, var(--w-color-primary) 45%, transparent);
  outline-offset: 4px;
}
.companion-trigger:focus-visible {
  outline: 2px solid var(--w-color-primary);
  outline-offset: 6px;
}
.companion-actions {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 4px;
  opacity: 0;
  transform: translateY(4px);
  pointer-events: none;
  transition: opacity 150ms ease, transform 150ms ease;
  -webkit-app-region: no-drag;
}
.companion-actions button {
  padding: 5px 9px;
  border: 1px solid color-mix(in srgb, var(--w-color-primary) 16%, var(--w-color-border));
  border-radius: 9px;
  background: color-mix(in srgb, var(--w-color-surface) 94%, transparent);
  color: var(--w-color-text-2);
  font-size: var(--w-font-size-xs);
  cursor: pointer;
  backdrop-filter: blur(8px);
}
.companion-actions button:hover,
.companion-actions button:focus-visible {
  color: var(--w-color-primary);
  border-color: color-mix(in srgb, var(--w-color-primary) 45%, var(--w-color-border));
}
.companion-view:hover .companion-actions,
.companion-view:focus-within .companion-actions,
.companion-view.is-menu-open .companion-actions {
  opacity: 1;
  transform: translateY(0);
  pointer-events: auto;
}
.companion-desktop-state {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 5px;
  width: 100%;
  max-width: 100%;
  margin: 0;
  color: var(--w-color-text-3);
  font-size: 10px;
  line-height: 1.4;
  text-align: center;
  -webkit-app-region: no-drag;
}
.companion-desktop-dot {
  width: 5px;
  height: 5px;
  flex: none;
  border-radius: 50%;
  background: var(--w-color-text-3);
}
.companion-desktop-state.is-other-active { color: var(--w-color-primary); }
.companion-desktop-state.is-other-active .companion-desktop-dot { background: var(--w-color-primary); }
.companion-error {
  width: 100%;
  margin: 0;
  color: var(--w-color-danger-text);
  font-size: 10px;
  line-height: 1.4;
  text-align: center;
}
.companion-menu {
  position: absolute;
  right: 8px;
  bottom: 44px;
  z-index: 5;
  width: 140px;
  max-height: 220px;
  overflow: auto;
  padding: 4px;
  border: 1px solid var(--w-color-border);
  border-radius: 12px;
  background: color-mix(in srgb, var(--w-color-surface) 98%, transparent);
  box-shadow: var(--w-shadow-composer);
  backdrop-filter: blur(12px);
  -webkit-app-region: no-drag;
}
.companion-menu button {
  display: block;
  width: 100%;
  padding: 7px 9px;
  border: 0;
  border-radius: 8px;
  background: transparent;
  color: var(--w-color-text-2);
  font-size: var(--w-font-size-xs);
  text-align: left;
  cursor: pointer;
}
.companion-menu button:hover,
.companion-menu button:focus-visible {
  background: color-mix(in srgb, var(--w-color-primary) 10%, transparent);
  color: var(--w-color-primary);
}
.is-input-open { justify-content: flex-start; padding-top: 16px; }
.is-input-open .companion-stage { width: min(96px, 42%); }
.is-input-open .companion-error { margin-bottom: 2px; }
.is-resting .companion-stage { opacity: 0.82; }
.is-hidden :deep(.companion-character *) { animation-play-state: paused !important; }
@media (prefers-reduced-motion: reduce) {
  .companion-stage,
  .companion-actions,
  .companion-trigger { transition: none; }
  .companion-trigger:hover,
  .companion-trigger:active { transform: none; }
}
</style>
