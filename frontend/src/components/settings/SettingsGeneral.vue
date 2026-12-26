/* SettingsGeneral：外观与对话偏好。
 * 主题三选经 useTheme 的模块级 mode 直接绑定，切换由 watch 统一应用。 */
<template>
  <section class="settings-section">
    <header class="settings-section-head">
      <h2 class="settings-section-title">通用</h2>
      <p class="settings-section-desc">调整主题、对话字号、执行过程的显示方式和自动标题。</p>
    </header>
    <div class="settings-section-body">
      <div class="list-row">
        <div class="list-row-main">
          <div class="list-row-title">主题</div>
          <div class="list-row-sub">选择「跟随系统」后，主题会随系统切换。</div>
        </div>
        <n-radio-group v-model:value="themeMode" size="small">
          <n-radio-button value="system">跟随系统</n-radio-button>
          <n-radio-button value="light">浅色</n-radio-button>
          <n-radio-button value="dark">暗色</n-radio-button>
        </n-radio-group>
      </div>
      <div class="list-row">
        <div class="list-row-main">
          <div class="list-row-title">执行过程</div>
          <div class="list-row-sub">连续步骤合并为摘要，默认折叠以保持对话整洁；需要时可展开查看命令与详情，手动选择优先。</div>
        </div>
        <n-radio-group :value="configStore.executionCollapseMode" size="small" @update:value="setCollapseMode">
          <n-radio-button value="collapsed">默认折叠</n-radio-button>
          <n-radio-button value="active">仅展开当前步骤</n-radio-button>
          <n-radio-button value="expanded">默认展开</n-radio-button>
        </n-radio-group>
      </div>
      <div class="list-row">
        <div class="list-row-main">
          <div class="list-row-title" id="chat-font-size-label">对话字号</div>
          <div class="list-row-sub" id="chat-font-size-info">调整消息、回答和输入框的字号。侧栏和文件预览保持原样。</div>
        </div>
        <n-radio-group :value="configStore.chatFontSize" :disabled="savingFontSize" size="small"
          aria-labelledby="chat-font-size-label" aria-describedby="chat-font-size-info" @update:value="setFontSize">
          <n-radio-button value="standard">标准 15px</n-radio-button>
          <n-radio-button value="large">大字 16px</n-radio-button>
        </n-radio-group>
      </div>
      <div class="font-sample chat-reading" :data-chat-font-size="configStore.chatFontSize">
        <div class="font-sample-label">对话显示预览</div>
        <div class="font-sample-reading markdown-body">
          <h1>长回答的标题</h1>
          <h2>二级标题</h2>
          <p>已更新 3 个文件，详见 <code>ChatView.vue</code>。本轮用时 <span class="font-sample-number">17 秒</span>。</p>
          <p>English text stays readable beside Chinese punctuation and code.</p>
          <p class="font-sample-status"><Icon name="check" />已完成 · 17 秒</p>
          <div class="font-sample-bubble">这是用户消息的气泡。</div>
        </div>
        <div class="font-sample-setting">
          <div class="list-row-main">
            <div class="list-row-title" id="ai-title-label">AI 生成对话标题</div>
            <div class="list-row-sub" id="ai-title-info">首次回复后自动生成标题，会额外消耗少量 Token。手动设置的标题保持不变。</div>
          </div>
          <n-switch :value="configStore.aiTitle" :loading="savingTitle" aria-labelledby="ai-title-label"
            aria-describedby="ai-title-info" @update:value="setTitleMode" />
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
.font-sample { margin-top: calc(-1 * var(--w-space-1)); padding: var(--w-space-3); border: 1px solid var(--w-color-border); border-radius: var(--w-radius-md); background: var(--w-color-surface); }
.font-sample-label { margin-bottom: var(--w-space-2); color: var(--w-color-text-3); font-size: var(--w-font-size-sm); font-weight: 500; }
.font-sample-reading { max-width: 72ch; }
.font-sample-reading h2 { margin-top: 0; }
.font-sample-status { display: flex; align-items: center; gap: var(--w-space-1); color: var(--w-color-success-text); }
.font-sample-number { font-variant-numeric: tabular-nums; }
.font-sample-bubble { font-size: var(--w-chat-font-size); line-height: var(--w-chat-line-height); width: fit-content; max-width: 100%; margin-top: var(--w-space-2); padding: var(--w-space-2) var(--w-space-3); border-radius: var(--w-radius-md) var(--w-radius-md) var(--w-radius-sm) var(--w-radius-md); background: var(--w-color-primary-soft); }
.font-sample-setting { display: flex; align-items: center; gap: var(--w-space-3); margin-top: var(--w-space-3); padding-top: var(--w-space-3); border-top: 1px solid var(--w-color-border); }
</style>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import Icon from '@/components/Icon.vue'
import { useMessage } from 'naive-ui'
import { useTheme } from '@/composables/useTheme'
import { useConfigStore, type ChatFontSize, type ExecutionCollapseMode } from '@/stores/config'

const { mode: themeMode } = useTheme()
const configStore = useConfigStore()
const savingTitle = ref(false)
const savingFontSize = ref(false)
const message = useMessage()

async function setTitleMode(enabled: boolean) {
  savingTitle.value = true
  try {
    await configStore.setAITitle(enabled)
  } catch {
    message.error('未能保存对话标题设置，请重试')
  } finally {
    savingTitle.value = false
  }
}

async function setFontSize(value: string) {
  if (value !== 'standard' && value !== 'large') return
  savingFontSize.value = true
  try {
    await configStore.setChatFontSize(value as ChatFontSize)
  } catch {
    message.error('未能保存对话字号设置，请重试')
  } finally {
    savingFontSize.value = false
  }
}

function setCollapseMode(value: string): void {
  if (value === 'collapsed' || value === 'active' || value === 'expanded') {
    void configStore.setExecutionCollapseMode(value as ExecutionCollapseMode)
  }
}

onMounted(() => {
  if (!configStore.loaded) void configStore.load()
})
</script>
