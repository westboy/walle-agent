/* ToolCard：工具调用卡片。四态（pending/running/done/error）+ 耗时 +
 * 参数与结果可折叠（点击头部）。折叠默认值随状态变化：运行中默认展开
 * 便于实时观察输出，终态默认收起保持对话流整洁；用户一旦手动展开/收起，
 * 后续状态变化不再自动改其开合，避免覆盖用户意图。 */
<template>
  <div class="tool-card" :class="statusClass">
    <div class="tool-header" @click="toggle">
      <span class="status-dot" :class="`dot-${call.status}`" />
      <span class="tool-name" :title="call.name">{{ toolDisplayName(call.name, call.input) }}</span>
      <n-tag class="status-tag" size="small" :bordered="false" :type="tagType">{{ tagLabel }}</n-tag>
      <span v-if="call.durationMs != null" class="duration">{{ formatDurationMs(call.durationMs) }}</span>
      <Icon name="play" class="caret" :class="{ open: expanded }" />
    </div>
    <div v-if="expanded" class="tool-body">
      <div class="tool-section">
        <p class="section-label"><Icon name="sliders" />参数</p>
        <pre class="code" v-html="highlightedInput" />
      </div>
      <div v-if="call.output" class="tool-section">
        <p class="section-label"><Icon name="file" />结果</p>
        <pre class="code" :class="{ 'code-error': call.status === 'error' }" v-html="highlightedOutput" />
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import Icon from './Icon.vue'
import { highlightJson } from '@/composables/useMarkdown'
import { formatDurationMs, toolDisplayName } from '@/composables/toolPresentation'
import type { ToolCallState } from '@/stores/conversation'

const props = defineProps<{ call: ToolCallState }>()

// 进行中（pending/running）视为活跃态：默认展开；终态（done/error）默认收起
const isLive = (s: ToolCallState['status']) => s === 'pending' || s === 'running'
const expanded = ref(isLive(props.call.status))
const userToggled = ref(false)

watch(
  () => props.call.status,
  (s) => {
    if (!userToggled.value) expanded.value = isLive(s)
  },
)

const statusClass = computed(() => `status-${props.call.status}`)

// 状态 tag：naive-ui 语义色，done/error 与成功/危险令牌同源，双主题自适应
const tagType = computed(() =>
  props.call.status === 'done'
    ? 'success'
    : props.call.status === 'error'
      ? 'error'
      : props.call.status === 'running'
        ? 'info'
        : 'default',
)
const tagLabel = computed(() =>
  props.call.status === 'done'
    ? '已完成'
    : props.call.status === 'error'
      ? '失败'
      : props.call.status === 'running'
        ? '运行中'
        : '等待中',
)

const formattedInput = computed(() => {
  try {
    const v = props.call.input
    return typeof v === 'string' ? JSON.stringify(JSON.parse(v), null, 2) : JSON.stringify(v ?? {}, null, 2)
  } catch {
    return String(props.call.input ?? '')
  }
})

// 参数/输出高亮：JSON 走 hljs，非 JSON 纯文本转义（均过 DOMPurify）
const highlightedInput = computed(() => highlightJson(formattedInput.value))
const highlightedOutput = computed(() => highlightJson(props.call.output ?? ''))

function toggle() {
  userToggled.value = true
  expanded.value = !expanded.value
}
</script>

<style scoped>
.tool-card {
  background: var(--w-color-surface-2);
  border: 1px solid transparent;
  border-radius: var(--w-radius-md);
  padding: var(--w-space-2) var(--w-space-3);
  margin-bottom: var(--w-space-2);
  font-size: var(--w-font-size-sm);
  transition: border-color 0.15s ease;
}
.tool-card:hover { border-color: var(--w-color-border); }
/* 错误态用 danger 描边（含 hover，避免被通用 hover 描边盖掉） */
.tool-card.status-error,
.tool-card.status-error:hover { border-color: var(--w-color-danger); }

.tool-header {
  display: flex; align-items: center; gap: var(--w-space-2);
  cursor: pointer; user-select: none;
}

/* 状态色点：running 用呼吸动画传达“仍在进行” */
.status-dot {
  width: 8px; height: 8px; border-radius: 50%;
  flex-shrink: 0; background: var(--w-color-text-3);
}
.dot-running { background: var(--w-color-info); animation: dot-pulse 1s ease-in-out infinite; }
.dot-done { background: var(--w-color-success); }
.dot-error { background: var(--w-color-danger); }
@keyframes dot-pulse { 0%, 100% { opacity: 1; } 50% { opacity: 0.25; } }

.tool-name {
  font-family: var(--w-font-mono); font-weight: 600;
  min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.status-tag { flex-shrink: 0; }
.duration { color: var(--w-color-text-3); font-family: var(--w-font-mono); flex-shrink: 0; }

/* 折叠指示：play 三角旋转 90°，收起朝右、展开朝下 */
.caret {
  margin-left: auto; flex-shrink: 0;
  color: var(--w-color-text-3); font-size: 12px;
  transition: transform 0.15s ease;
}
.caret.open { transform: rotate(90deg); }

.tool-body { margin-top: var(--w-space-2); display: flex; flex-direction: column; gap: var(--w-space-2); }
.tool-section { min-width: 0; }
.section-label {
  display: flex; align-items: center; gap: var(--w-space-1);
  color: var(--w-color-text-3); font-size: var(--w-font-size-sm);
  margin-bottom: var(--w-space-1);
}
.section-label .w-icon { font-size: 12px; }
.code {
  font-family: var(--w-font-mono); font-size: var(--w-font-size-sm);
  background: var(--w-color-surface);
  padding: var(--w-space-2);
  border-radius: var(--w-radius-sm);
  max-height: 240px; overflow: auto;
  white-space: pre-wrap; word-break: break-all;
}
.code-error { border-left: 3px solid var(--w-color-danger); }
</style>
