<template>
  <section class="settings-section">
    <header class="settings-section-head">
      <h2 class="settings-section-title">桌面伙伴</h2>
      <p class="settings-section-desc">让“小瓦”以透明悬浮窗留在桌面，单击即可回到当前对话。默认关闭。</p>
    </header>
    <div class="settings-section-body">
      <div class="list-row">
        <div class="list-row-main">
          <div class="list-row-title" id="companion-enabled-label">启用桌面伙伴</div>
          <div class="list-row-sub">关闭后隐藏窗口；可从托盘菜单重新显示。</div>
        </div>
        <n-switch
          :value="companion.settings.enabled"
          :loading="companion.saving"
          :disabled="!loaded"
          aria-labelledby="companion-enabled-label"
          @update:value="setEnabled"
        />
      </div>
      <div class="list-row">
        <div class="list-row-main">
          <div class="list-row-title" id="companion-scale-label">伙伴大小</div>
          <div class="list-row-sub">调整角色与悬浮窗尺寸，位置会自动保持在屏幕工作区内。</div>
        </div>
        <n-radio-group
          :value="companion.settings.scale"
          :disabled="companion.saving || !loaded"
          size="small"
          aria-labelledby="companion-scale-label"
          @update:value="setScale"
        >
          <n-radio-button :value="0.75">75%</n-radio-button>
          <n-radio-button :value="1">100%</n-radio-button>
          <n-radio-button :value="1.25">125%</n-radio-button>
          <n-radio-button :value="1.5">150%</n-radio-button>
        </n-radio-group>
      </div>
      <div class="list-row">
        <div class="list-row-main">
          <div class="list-row-title" id="companion-muted-label">静音</div>
          <div class="list-row-sub">只保留角色状态，不显示气泡；执行与审批不受影响。</div>
        </div>
        <n-switch
          :value="companion.settings.muted"
          :loading="companion.saving"
          :disabled="!loaded"
          aria-labelledby="companion-muted-label"
          @update:value="setMuted"
        />
      </div>
      <div class="list-row">
        <div class="list-row-main">
          <div class="list-row-title" id="companion-resting-label">休息模式</div>
          <div class="list-row-sub">暂停气泡与安抚；有新任务时可在右键菜单唤醒。</div>
        </div>
        <n-switch
          :value="companion.settings.resting"
          :loading="companion.saving"
          :disabled="!loaded"
          aria-labelledby="companion-resting-label"
          @update:value="setResting"
        />
      </div>
      <div class="list-row companion-quiet-row">
        <div class="list-row-main">
          <div class="list-row-title" id="companion-quiet-label">安静时段</div>
          <div class="list-row-sub">每天在此时段暂停气泡与安抚；支持跨午夜，留空表示关闭。</div>
        </div>
        <div class="companion-quiet-control">
          <n-input
            v-model="quietStartDraft"
            size="small"
            placeholder="22:00"
            :disabled="!loaded || companion.saving"
            aria-label="安静时段开始时间"
            style="width: 92px"
            @keyup.enter="saveQuietHours"
          />
          <span>至</span>
          <n-input
            v-model="quietEndDraft"
            size="small"
            placeholder="07:00"
            :disabled="!loaded || companion.saving"
            aria-label="安静时段结束时间"
            style="width: 92px"
            @keyup.enter="saveQuietHours"
          />
          <n-button size="small" :loading="companion.saving" :disabled="!loaded" @click="saveQuietHours">保存</n-button>
        </div>
      </div>
      <div class="list-row companion-shortcut-row">
        <div class="list-row-main">
          <div class="list-row-title" id="companion-shortcut-label">全局快捷键</div>
          <div class="list-row-sub">呼出或收起对话输入条。填写 off 可关闭；冲突时会提示，不会自动改键。</div>
        </div>
        <div class="companion-shortcut-control">
          <n-input
            v-model="shortcutDraft"
            size="small"
            placeholder="Ctrl+Shift+Space"
            :disabled="!loaded || companion.saving"
            aria-labelledby="companion-shortcut-label"
            style="width: 180px"
            @keyup.enter="saveShortcut"
          />
          <n-button size="small" :loading="companion.saving" :disabled="!loaded" @click="saveShortcut">保存</n-button>
        </div>
      </div>
      <div class="list-row companion-desktop-row">
        <div class="list-row-main">
          <div class="list-row-title" id="companion-desktop-label">前台状态观察</div>
          <div class="list-row-sub">只判断是否有其他应用在前台，不读取窗口标题、内容、截图、剪贴板，也不发送键鼠操作。授权仅本次运行有效；隐藏小瓦会暂停，关闭伙伴或退出应用即撤回。</div>
          <div class="companion-desktop-status" role="status">{{ desktopStatus }}</div>
        </div>
        <n-switch
          :value="companion.desktop.authorized"
          :loading="companion.desktopSaving"
          :disabled="!loaded || !companion.desktop.supported"
          aria-labelledby="companion-desktop-label"
          @update:value="setDesktopObservation"
        />
      </div>
      <p class="companion-note">支持任务状态、悬停对话、快捷键、拖拽、静音、休息、安静时段与独立授权的前台状态观察；所有审批仍在主窗口完成。</p>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useMessage } from 'naive-ui'
import { Events, type CompanionDesktopObservationDTO } from '@/api'
import { useCompanionStore } from '@/stores/companion'

const companion = useCompanionStore()
const message = useMessage()
const loaded = ref(false)
const shortcutDraft = ref('Ctrl+Shift+Space')
const quietStartDraft = ref('')
const quietEndDraft = ref('')
const desktopStatus = computed(() => companion.desktop.message || '前台状态观察暂不可用。')
let stopDesktop: (() => void) | null = null

async function ensureLoaded(): Promise<boolean> {
  if (loaded.value) return true
  try {
    await companion.load()
    shortcutDraft.value = companion.settings.shortcut
    quietStartDraft.value = companion.settings.quietStart
    quietEndDraft.value = companion.settings.quietEnd
    loaded.value = true
    return true
  } catch {
    message.error('未能读取桌面伙伴设置，请重试')
    return false
  }
}

async function setEnabled(enabled: boolean): Promise<void> {
  if (!await ensureLoaded()) return
  try {
    await companion.setEnabled(enabled)
  } catch {
    message.error('未能保存桌面伙伴开关，请重试')
  }
}

async function setScale(value: string | number): Promise<void> {
  const scale = Number(value)
  if (!await ensureLoaded()) return
  try {
    await companion.setScale(scale)
  } catch {
    message.error('未能保存伙伴大小，请重试')
  }
}

async function setMuted(muted: boolean): Promise<void> {
  if (!await ensureLoaded()) return
  try {
    await companion.setMuted(muted)
  } catch {
    message.error('未能保存静音设置，请重试')
  }
}

async function setResting(resting: boolean): Promise<void> {
  if (!await ensureLoaded()) return
  try {
    await companion.setResting(resting)
  } catch {
    message.error('未能保存休息模式，请重试')
  }
}

async function setDesktopObservation(authorized: boolean): Promise<void> {
  if (!await ensureLoaded()) return
  try {
    await companion.setDesktopObservationAuthorized(authorized)
  } catch {
    message.error('未能更新前台观察授权，请重试')
  }
}

async function saveQuietHours(): Promise<void> {
  if (!await ensureLoaded()) return
  try {
    await companion.setQuietHours(quietStartDraft.value, quietEndDraft.value)
    quietStartDraft.value = companion.settings.quietStart
    quietEndDraft.value = companion.settings.quietEnd
  } catch {
    message.error('未能保存安静时段，请使用 HH:MM 格式')
  }
}

async function saveShortcut(): Promise<void> {
  if (!await ensureLoaded()) return
  try {
    await companion.setShortcut(shortcutDraft.value)
    const shortcutError = await companion.refreshShortcutError()
    if (shortcutError) message.warning(shortcutError)
  } catch {
    message.error('未能保存快捷键，请检查格式或重试')
  }
}

onMounted(() => {
  stopDesktop = Events.On('companion:desktop-observation-changed', (event: any) => {
    companion.applyDesktopObservation((event?.data ?? event) as CompanionDesktopObservationDTO)
  })
  void ensureLoaded()
})

onUnmounted(() => {
  stopDesktop?.()
})
</script>

<style scoped>
.companion-note {
  color: var(--w-color-text-3);
  font-size: var(--w-font-size-sm);
  line-height: 1.6;
}
.companion-shortcut-control {
  display: flex;
  align-items: center;
  gap: 8px;
  flex: none;
}
.companion-quiet-control {
  display: flex;
  align-items: center;
  gap: 6px;
  flex: none;
  color: var(--w-color-text-3);
  font-size: var(--w-font-size-xs);
}
.companion-desktop-status {
  margin-top: 6px;
  color: var(--w-color-text-3);
  font-size: var(--w-font-size-xs);
  line-height: 1.5;
}
@media (max-width: 720px) {
  .companion-shortcut-row,
  .companion-quiet-row,
  .companion-desktop-row { align-items: flex-start; flex-direction: column; gap: 10px; }
}
</style>
