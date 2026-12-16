/* MemoryPanel：跨会话记忆管理面板（设置弹窗内嵌，轻量列表行）。
 * 分区标题由 SettingsMemory 的 settings-section-head 承载，这里只渲染列表本身。
 * 分类标签 + 来源 + 启停 + 删除；功能与 API 调用保持不变。 */
<template>
  <div class="memory-panel">
    <EmptyState
      v-if="!memories.length"
      icon="brain"
      title="暂无记忆"
      description="试着对 walle 说「记住，我喜欢简短的回答」。"
    />
    <div v-else class="list-rows">
      <div v-for="m in memories" :key="m.id" class="list-row mem-row">
        <div class="list-row-main">
          <!-- 记忆内容是整句文本，允许换行完整展示，不做单行截断 -->
          <p class="list-row-title mem-content">{{ m.content }}</p>
          <div class="list-row-sub mem-meta">
            <n-tag size="small" :bordered="false" :type="categoryType(m.category)">{{ m.category }}</n-tag>
            <span>{{ m.source === 'agent' ? 'walle 记录' : '手动添加' }} · {{ m.createdAt }}</span>
          </div>
        </div>
        <div class="list-row-actions">
          <n-switch :value="m.enabled" size="small" @update:value="(v) => toggle(m, v)" />
          <n-button size="tiny" quaternary type="error" @click="remove(m)">删除</n-button>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { MemoryService, type MemoryDTO } from '@/api'
import EmptyState from './EmptyState.vue'

const memories = ref<MemoryDTO[]>([])

async function load() {
  memories.value = await MemoryService.ListMemories()
}

async function toggle(m: MemoryDTO, enabled: boolean) {
  await MemoryService.SetMemoryEnabled(m.id, enabled)
  await load()
}

async function remove(m: MemoryDTO) {
  if (!window.confirm(`删除记忆「${m.content}」？`)) return
  await MemoryService.DeleteMemory(m.id)
  await load()
}

function categoryType(c: string) {
  return c === 'profile' ? 'info' : c === 'preference' ? 'success' : c === 'project' ? 'warning' : 'default'
}

onMounted(load)
</script>

<style scoped>
.mem-row { align-items: flex-start; }
.mem-content { white-space: normal; word-break: break-word; }
.mem-meta { display: flex; align-items: center; gap: var(--w-space-2); }
</style>
