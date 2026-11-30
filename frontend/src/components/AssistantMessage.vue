/* AssistantMessage：助手消息。思考区块（流式 + 落库双通道）+
 * 工具卡片列表 + Markdown 正文 + 流式光标 + 错误边条。 */
<template>
  <div class="msg assistant" :class="{ error: message.status === 'error' }">
    <div class="meta">
      <span class="badge">walle</span>
      <span v-if="message.status === 'streaming'" class="status streaming">生成中…</span>
      <span v-else-if="message.status === 'cancelled'" class="status cancelled">已取消</span>
      <span v-else-if="message.status === 'error'" class="status error">出错了</span>
      <span v-if="usage" class="usage">{{ usage.inputTokens + usage.outputTokens }} tokens</span>
      <n-button quaternary size="tiny" class="copy-btn" title="复制回答" @click="copyText">复制</n-button>
    </div>

    <!-- 思考区块（流式 buffer + 落库 thinking parts） -->
    <div v-if="thinkingText" class="thinking">
      <button type="button" class="thinking-toggle" @click="thinkOpen = !thinkOpen">
        <Icon name="brain" class="thinking-icon" />
        <span class="thinking-label">{{ thinkingLive ? '思考中…' : `已思考 ${thinkingText.length} 字` }}</span>
        <Icon name="play" class="thinking-caret" :class="{ open: thinkOpen }" />
      </button>
      <pre v-if="thinkOpen" class="thinking-body">{{ thinkingText }}</pre>
    </div>

    <!-- 工具卡片 -->
    <div v-if="toolList.length" class="tool-list">
      <ToolCard v-for="tc in toolList" :key="tc.toolCallId" :call="tc" />
    </div>

    <!-- 子智能体嵌套卡片 -->
    <div v-if="subagentList.length" class="subagent-list">
      <div v-for="s in subagentList" :key="s.childRunId" class="subagent-card">
        <div class="subagent-header">
          <span class="subagent-icon">⑂</span>
          <span class="subagent-brief">{{ s.brief }}</span>
          <span v-if="s.status === 'running'" class="subagent-status running">执行中</span>
          <span v-else class="subagent-status done">已完成</span>
        </div>
        <p v-if="s.summary" class="subagent-summary">{{ s.summary }}</p>
      </div>
    </div>

    <div class="content markdown-body" v-html="rendered"></div>
    <span v-if="message.status === 'streaming'" class="w-cursor"></span>

    <div v-if="message.status === 'error'" class="error-box">
      <p>{{ errorText }}</p>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useMessage } from 'naive-ui'
import { renderMarkdown } from '@/composables/useMarkdown'
import ToolCard from './ToolCard.vue'
import Icon from './Icon.vue'
import { useConversationStore } from '@/stores/conversation'
import type { MessageDTO } from '@/api'

const props = defineProps<{ message: MessageDTO }>()
const store = useConversationStore()
const message = useMessage()
const thinkOpen = ref(false)

const streamState = computed(() => store.streaming[props.message.id])

// 流式时用 store buffer（rAF flush 后的内容），完成后用落库 parts
const rendered = computed(() => {
  if (props.message.status === 'streaming' && streamState.value) {
    return renderMarkdown(streamState.value.buffer)
  }
  const text = props.message.parts.filter((p) => p.type === 'text').map((p) => p.content).join('')
  return renderMarkdown(text)
})

const thinkingText = computed(() => {
  const live = store.thinking[props.message.id]?.buffer ?? ''
  const persisted = props.message.parts.filter((p) => p.type === 'thinking').map((p) => p.content).join('')
  return live || persisted
})

// 流式进行中：思考标签显示「思考中…」，落库完成后显示字数
const thinkingLive = computed(() => props.message.status === 'streaming')

const toolList = computed(() => store.toolCalls[props.message.id] ?? [])

// 子智能体嵌套卡片（subagent_start/end 事件）
const subagentList = computed(() => store.subagents[props.message.id] ?? [])

const usage = computed(() => (props.message as any).usage)

const errorText = computed(() => {
  const errParts = props.message.parts.filter((p) => p.type === 'error')
  if (errParts.length) return errParts[errParts.length - 1].content
  return streamState.value?.error ?? '生成失败'
})

// 复制整条回答的纯文本（代码块复制由 useMarkdown 的全局委托处理）
async function copyText() {
  const text = props.message.parts.filter((p) => p.type === 'text').map((p) => p.content).join('')
  if (!text) return
  try {
    await navigator.clipboard.writeText(text)
    message.success('已复制回答')
  } catch {
    message.error('复制失败')
  }
}
</script>

<style scoped>
.msg {
  margin-bottom: var(--w-space-4);
  padding: var(--w-space-3) var(--w-space-4);
  background: var(--w-color-surface);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-md);
  transition: border-color 0.15s ease;
}
.msg:hover { border-color: var(--w-color-text-3); }
.meta { display: flex; align-items: center; gap: var(--w-space-2); margin-bottom: var(--w-space-2); }
.badge {
  font-size: var(--w-font-size-sm); font-weight: 600;
  color: #fff; background: var(--w-color-primary);
  padding: 1px var(--w-space-2); border-radius: var(--w-radius-sm);
}
.status { font-size: var(--w-font-size-sm); }
.status.streaming { color: var(--w-color-info); }
.status.cancelled { color: var(--w-color-text-3); }
.status.error { color: var(--w-color-danger); }
.usage { font-size: var(--w-font-size-sm); color: var(--w-color-text-3); font-family: var(--w-font-mono); }
.copy-btn { margin-left: auto; flex-shrink: 0; opacity: 0; transition: opacity 0.15s ease; }
.msg:hover .copy-btn { opacity: 0.7; }
.copy-btn:hover { opacity: 1; }
.thinking { margin-bottom: var(--w-space-2); }
.thinking-toggle {
  display: inline-flex; align-items: center; gap: var(--w-space-1);
  border: none; background: transparent; cursor: pointer;
  font-family: inherit; font-size: var(--w-font-size-sm);
  color: var(--w-color-thinking);
  padding: var(--w-space-1) var(--w-space-2);
  margin-left: calc(-1 * var(--w-space-2));
  border-radius: var(--w-radius-sm);
  transition: background 0.15s ease;
}
.thinking-toggle:hover { background: var(--w-color-surface-2); }
.thinking-icon { font-size: 13px; flex-shrink: 0; }
.thinking-label { font-weight: 600; }
/* 折叠指示：play 三角旋转 90°，与 ToolCard 一致 */
.thinking-caret {
  font-size: 10px; color: var(--w-color-text-3); flex-shrink: 0;
  transition: transform 0.15s ease;
}
.thinking-caret.open { transform: rotate(90deg); }
.thinking-body {
  margin-top: var(--w-space-1); padding: var(--w-space-2) var(--w-space-3);
  background: var(--w-color-surface-2);
  border-left: 2px solid var(--w-color-thinking);
  border-radius: 0 var(--w-radius-sm) var(--w-radius-sm) 0;
  color: var(--w-color-text-2); font-size: var(--w-font-size-sm);
  white-space: pre-wrap; word-break: break-word;
  max-height: 200px; overflow-y: auto;
}
.tool-list { margin-bottom: var(--w-space-2); }
.subagent-list { margin-bottom: var(--w-space-2); display: flex; flex-direction: column; gap: var(--w-space-1); }
.subagent-card {
  border-left: 2px solid var(--w-color-agent);
  background: var(--w-color-surface-2);
  border-radius: 0 var(--w-radius-sm) var(--w-radius-sm) 0;
  padding: var(--w-space-2) var(--w-space-3);
  font-size: var(--w-font-size-sm);
}
.subagent-header { display: flex; align-items: center; gap: var(--w-space-2); }
.subagent-icon { color: var(--w-color-agent); }
.subagent-brief { font-weight: 600; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.subagent-status { margin-left: auto; flex-shrink: 0; }
.subagent-status.running { color: var(--w-color-info); }
.subagent-status.done { color: var(--w-color-success); }
.subagent-summary { margin-top: var(--w-space-1); color: var(--w-color-text-2); white-space: pre-wrap; }
.content { font-size: var(--w-font-size-lg); line-height: var(--w-line-height); }
.msg.error { border-color: var(--w-color-danger); }
.msg.error .content { border-left: 3px solid var(--w-color-danger); padding-left: var(--w-space-3); }
.error-box {
  margin-top: var(--w-space-2); padding: var(--w-space-2) var(--w-space-3);
  background: var(--w-color-surface-2); border-radius: var(--w-radius-sm);
  color: var(--w-color-danger); font-size: var(--w-font-size-sm);
}
</style>
