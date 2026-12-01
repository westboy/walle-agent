<template>
  <div class="window-chrome" :class="{ 'is-mac': isMac }">
    <router-link to="/" class="chrome-brand" title="返回对话">
      <span class="chrome-logo">W</span>
      <span class="chrome-name">walle</span>
    </router-link>
    <div class="chrome-drag" aria-hidden="true"></div>
    <div v-if="!isMac" class="window-controls" role="toolbar" aria-label="窗口控制">
      <button type="button" class="window-button" title="最小化" aria-label="最小化" @click="minimise">
        <Icon name="minimize" />
      </button>
      <button type="button" class="window-button" :title="maximised ? '还原' : '最大化'" :aria-label="maximised ? '还原' : '最大化'" @click="toggleMaximise">
        <Icon :name="maximised ? 'restore' : 'maximize'" />
      </button>
      <button type="button" class="window-button window-close" title="关闭" aria-label="关闭" @click="close">
        <Icon name="close" />
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { Events, System, Window } from '../api'
import Icon from './Icon.vue'

const isMac = System.IsMac()
const maximised = ref(false)
const unsubscribers: (() => void)[] = []

async function minimise() { await Window.Minimise() }
async function toggleMaximise() { await Window.ToggleMaximise() }
async function close() { await Window.Close() }

onMounted(async () => {
  if (isMac) return
  unsubscribers.push(
    Events.On('common:WindowMaximise', () => { maximised.value = true }),
    Events.On('common:WindowUnMaximise', () => { maximised.value = false }),
  )
  maximised.value = await Window.IsMaximised()
})

onUnmounted(() => unsubscribers.forEach((unsubscribe) => unsubscribe()))
</script>

<style scoped>
.window-chrome {
  height: var(--w-chrome-height);
  flex-shrink: 0;
  display: flex;
  justify-content: flex-start;
  background: var(--w-shell-bg);
  border-bottom: 1px solid var(--w-color-border);
  user-select: none;
}
.chrome-brand {
  height: 100%;
  flex-shrink: 0;
  display: flex;
  align-items: center;
  gap: var(--w-space-2);
  padding: 0 var(--w-space-3);
  color: inherit;
  text-decoration: none;
  cursor: pointer;
}
.chrome-logo {
  width: 20px;
  height: 20px;
  display: grid;
  place-items: center;
  border-radius: 6px;
  background: var(--w-color-primary);
  color: #fff;
  font-size: 11px;
  font-weight: 700;
}
.chrome-name { font-size: 14px; font-weight: 600; }
.chrome-drag {
  flex: 1;
  height: 100%;
  --wails-draggable: drag;
}
.is-mac .chrome-brand { margin-left: var(--w-mac-controls-width); }
.window-controls { display: flex; height: 100%; }
.window-button {
  width: 46px;
  height: 100%;
  display: grid;
  place-items: center;
  border: 0;
  background: transparent;
  color: var(--w-color-text);
  font: inherit;
  font-size: 12px;
  cursor: default;
}
.window-button:hover { background: var(--w-color-surface-2); }
.window-button:active { background: var(--w-color-border); }
.window-button:focus-visible { outline: 2px solid var(--w-color-text); outline-offset: -3px; }
.window-button .w-icon { stroke-width: 1.2; }
.window-close:hover, .window-close:active { background: var(--w-color-danger); color: #fff; }
</style>
