/* TasksView：任务中心。页头（说明三类任务语义）+ 紧凑 chip 筛选 +
 * 按状态分区（执行中/待触发/已结束）的轻量行列表 + 统一空态。
 * 布局复用全局骨架 .page-view/.page-body/.page-section 与共享组件
 * PageHeader/EmptyState/Icon（工程契约 §3.3 组件规范）。 */
<template>
  <div class="page-view">
    <PageHeader title="自动化" description="按周期、指定时间或系统空闲自动执行任务。">
      <template #actions>
        <div class="header-tools">
          <div class="filter-chips" role="group" aria-label="任务类型筛选">
            <button
              v-for="opt in filterOptions"
              :key="opt.value"
              type="button"
              class="chip"
              :class="{ active: filter === opt.value }"
              :aria-pressed="filter === opt.value"
              @click="selectFilter(opt.value)"
            >{{ opt.label }}</button>
          </div>
          <n-button size="small" type="primary" @click="openCreate">新建任务</n-button>
        </div>
      </template>
    </PageHeader>

    <div class="page-body">
      <section v-for="g in groups" :key="g.key" v-show="g.items.length" class="page-section">
        <div class="page-section-label">
          <Icon :name="g.icon" />{{ g.label }}
          <span class="page-section-hint">{{ g.hint }}</span>
        </div>
        <div class="list-rows">
          <div
            v-for="t in g.items"
            :id="`task-${t.id}`"
            :key="t.id"
            class="list-row task-row"
            :class="{ 'notification-target': notificationTaskId === t.id }"
          >
            <div class="task-main">
              <div class="task-tags">
                <n-tag size="small" :bordered="false" :type="typeType(t.type)">{{ typeLabel(t.type) }}</n-tag>
                <n-tag v-if="notificationTaskId === t.id" size="small" :bordered="false" type="info">通知中的任务</n-tag>
                <n-tag v-if="t.scheduleActive && t.status !== 'running'" size="small" :bordered="false" type="info">周期已启用</n-tag>
                <n-tag size="small" :bordered="false" :type="statusType(t.status)">{{ t.scheduleActive && t.finishedAt && t.status !== 'running' ? '上次' : '' }}{{ statusLabel(t.status) }}</n-tag>
                <span v-if="t.scheduleCron" class="cron">{{ t.scheduleCron }}</span>
                <span v-if="t.idleOnly" class="cron">系统空闲时</span>
              </div>
              <p class="prompt">{{ t.prompt }}</p>
              <p v-if="t.resultSummary" class="summary">{{ t.resultSummary }}</p>
              <div class="meta">
                <span class="meta-item"><Icon name="calendar" />创建 {{ t.createdAt }}</span>
                <span v-if="t.nextRunAt" class="meta-item"><Icon name="clock" />下次 {{ t.nextRunAt }}</span>
                <span v-if="t.finishedAt" class="meta-item"><Icon name="check" />完成 {{ t.finishedAt }}</span>
              </div>
            </div>
            <div class="list-row-actions task-actions">
              <n-button v-if="t.scheduleActive || t.status === 'running' || t.status === 'pending'" size="tiny" @click="cancel(t.id)">
                {{ t.scheduleActive ? '停止计划' : '取消' }}
              </n-button>
              <n-button v-if="t.conversationId" size="tiny" @click="viewSource(t)">查看来源</n-button>
              <n-button size="tiny" quaternary type="error" @click="remove(t.id)">删除</n-button>
            </div>
          </div>
        </div>
      </section>

      <EmptyState v-if="!tasks.length" icon="target" :title="emptyTitle" :description="emptyDesc">
        <n-button v-if="!filter" size="small" type="primary" @click="openCreate">新建任务</n-button>
      </EmptyState>
    </div>

    <n-modal v-model:show="showCreate" preset="card" style="width: 560px" title="新建任务">
      <n-form label-placement="top" class="create-form">
        <n-form-item label="目标对话">
          <n-select v-model:value="form.conversationId" :options="conversationOptions" placeholder="选择对话" />
        </n-form-item>
        <n-form-item label="能力预设">
          <n-select v-model:value="form.presetId" :options="presetOptions" placeholder="选择能力预设" />
        </n-form-item>
        <n-form-item label="类型">
          <div class="type-field">
            <n-radio-group v-model:value="form.type" aria-describedby="task-type-hint">
              <n-radio-button value="cron">定时（cron）</n-radio-button>
              <n-radio-button value="once">一次性</n-radio-button>
              <n-radio-button value="idle">闲时</n-radio-button>
            </n-radio-group>
            <span id="task-type-hint" class="hint type-hint">{{ taskTypeHint }}</span>
          </div>
        </n-form-item>
        <n-form-item label="任务内容">
          <n-input v-model:value="form.prompt" type="textarea" :autosize="{ minRows: 2, maxRows: 5 }" placeholder="任务触发时，希望 walle 做什么？" />
        </n-form-item>
        <n-form-item v-if="form.type === 'cron'" label="Cron 表达式">
          <n-input v-model:value="form.cron" placeholder="如 0 9 * * *（每天 9 点）或 @every 1h" />
        </n-form-item>
        <n-form-item v-if="form.type === 'once'" label="触发时间">
          <n-date-picker v-model:value="form.runAt" type="datetime" clearable style="width: 100%" />
        </n-form-item>
      </n-form>
      <template #footer>
        <div class="create-footer">
          <n-button size="small" @click="showCreate = false">取消</n-button>
          <n-button size="small" type="primary" :loading="creating" :disabled="!canCreate" @click="create">创建</n-button>
        </div>
      </template>
    </n-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useMessage } from 'naive-ui'
import { useConversationStore } from '@/stores/conversation'
import { useTaskStore } from '@/stores/task'
import { useTaskSource } from '@/composables/useTaskSource'
import { ConfigService, type PresetDTO, type TaskDTO } from '@/api'
import Icon from '@/components/Icon.vue'
import PageHeader from '@/components/PageHeader.vue'
import EmptyState from '@/components/EmptyState.vue'

const convStore = useConversationStore()
const taskStore = useTaskStore()
const { openTaskSource } = useTaskSource()
const route = useRoute()
const message = useMessage()
const tasks = computed(() => taskStore.tasks)
const notificationTaskId = computed(() => typeof route.query.taskId === 'string' ? route.query.taskId : '')
const hasNotificationTask = computed(() => tasks.value.some((task) => task.id === notificationTaskId.value))
const presets = ref<PresetDTO[]>([])
const filter = ref('')

const showCreate = ref(false)
const creating = ref(false)
const form = ref<{ type: string; prompt: string; cron: string; runAt: number | null; conversationId: string | null; presetId: string }>({
  type: 'cron', prompt: '', cron: '0 9 * * *', runAt: null, conversationId: null, presetId: 'standard',
})
const conversationOptions = computed(() => (convStore.conversationOptions.length ? convStore.conversationOptions : convStore.conversations).map((conv) => ({ label: conv.title || '未命名对话', value: conv.id })))
const presetOptions = computed(() => presets.value
  .filter((preset) => preset.selectable)
  .sort((a, b) => a.order - b.order)
  .map((preset) => ({ label: preset.name, value: preset.id })))
const taskTypeHint = computed(() => ({
  cron: '按设定的周期执行',
  once: '在指定时间执行一次',
  idle: '系统空闲 5 分钟后执行（仅 Windows）',
} as Record<string, string>)[form.value.type] ?? '')
const canCreate = computed(() => !!form.value.conversationId && !!form.value.prompt.trim()
  && presetOptions.value.some((preset) => preset.value === form.value.presetId)
  && (form.value.type !== 'cron' || !!form.value.cron.trim())
  && (form.value.type !== 'once' || form.value.runAt != null))

// 筛选 chip：与旧 radio 同语义——切换即重载，点当前项不触发请求
const filterOptions: { label: string; value: string }[] = [
  { label: '全部', value: '' },
  { label: '后台', value: 'background' },
  { label: '定时', value: 'cron' },
  { label: '一次性', value: 'once' },
  { label: '闲时', value: 'idle' },
]

function selectFilter(value: string) {
  if (filter.value === value) return
  filter.value = value
  reload()
}

// 按状态分区：running 执行中；done/error/cancelled 已结束；其余（含 pending）待触发，
// 与 statusLabel 的映射保持一致，空分区不占位
const groups = computed(() => {
  const running: TaskDTO[] = []
  const pending: TaskDTO[] = []
  const finished: TaskDTO[] = []
  for (const t of tasks.value) {
    if (t.status === 'running') running.push(t)
    else if (t.scheduleActive || t.status === 'pending') pending.push(t)
    else finished.push(t)
  }
  return [
    { key: 'running', label: '运行中', icon: 'activity', hint: '正在执行的任务', items: running },
    { key: 'pending', label: '待触发', icon: 'clock', hint: '等待触发条件满足', items: pending },
    { key: 'finished', label: '已结束', icon: 'check', hint: '已完成 / 失败 / 已取消', items: finished },
  ]
})

// 空态文案随筛选变化：有筛选时引导切换或新建，否则介绍三类任务
const emptyTitle = computed(() => (filter.value ? '该筛选下暂无任务' : '暂无任务'))
const emptyDesc = computed(() =>
  filter.value
    ? '当前分类没有任务，试试查看全部。'
    : '支持定时、一次性和闲时触发。',
)

async function reload() {
  try {
    await taskStore.load(filter.value)
  } catch (error) {
    message.error(String(error))
  }
}

async function openCreate() {
  try {
    const [, availablePresets] = await Promise.all([convStore.loadConversationOptions(), ConfigService.ListPresets()])
    presets.value = availablePresets
    form.value.conversationId = convStore.activeId
    showCreate.value = true
  } catch (error) {
    message.error(String(error))
  }
}

async function cancel(id: string) {
  try {
    await taskStore.cancel(id)
  } catch (error) {
    message.error(String(error))
  }
}

async function remove(id: string) {
  try {
    await taskStore.remove(id)
  } catch (error) {
    message.error(String(error))
  }
}

async function viewSource(task: TaskDTO) {
  if (!task.conversationId) return
  try {
    await openTaskSource(task.conversationId, task.runId)
  } catch (cause: unknown) {
    message.error(cause instanceof Error ? cause.message : '无法打开任务来源')
  }
}

async function create() {
  const { conversationId, presetId, prompt, type, cron, runAt } = form.value
  if (!conversationId || !canCreate.value) return
  creating.value = true
  try {
    if (type === 'cron') {
      await taskStore.createCron(conversationId, prompt.trim(), cron.trim(), presetId)
    } else if (type === 'once' && runAt != null) {
      await taskStore.createOnce(conversationId, prompt.trim(), new Date(runAt).toISOString(), presetId)
    } else if (type === 'idle') {
      await taskStore.createIdle(conversationId, prompt.trim(), presetId)
    }
    showCreate.value = false
  } catch (error) {
    message.error(String(error))
  } finally {
    creating.value = false
  }
}

function typeType(t: string) {
  return t === 'cron' ? 'info' : t === 'once' ? 'warning' : t === 'idle' ? 'success' : 'default'
}
function typeLabel(t: string) {
  return t === 'cron' ? '定时' : t === 'once' ? '一次性' : t === 'idle' ? '闲时' : '后台'
}
function statusType(s: string) {
  return s === 'done' ? 'success' : s === 'error' ? 'error' : s === 'running' ? 'info' : s === 'cancelled' ? 'default' : 'warning'
}
function statusLabel(s: string) {
  return s === 'done' ? '已完成' : s === 'error' ? '失败' : s === 'running' ? '运行中' : s === 'cancelled' ? '已取消' : '待触发'
}

function scrollToNotificationTask() {
  const id = notificationTaskId.value
  if (id && hasNotificationTask.value) {
    document.getElementById(`task-${id}`)?.scrollIntoView({ block: 'nearest' })
  }
}

onMounted(() => {
  scrollToNotificationTask()
  void reload()
})

watch(notificationTaskId, (id) => {
  if (!id) return
  filter.value = ''
  void reload()
})
watch([notificationTaskId, hasNotificationTask], scrollToNotificationTask, { flush: 'post' })
</script>

<style scoped>
/* ---- 页头操作区：筛选 chip + 新建按钮，窄屏时换行右对齐 ---- */
.header-tools {
  display: flex; align-items: center; gap: var(--w-space-3);
  flex-wrap: wrap; justify-content: flex-end;
}
.filter-chips {
  display: flex; align-items: center; gap: var(--w-space-1);
  background: var(--w-color-surface-2);
  border-radius: var(--w-radius-sm);
  padding: 2px;
}
.chip {
  border: none; background: transparent; cursor: pointer;
  font-family: inherit; font-size: var(--w-font-size-sm);
  color: var(--w-color-text-2);
  padding: var(--w-space-1) var(--w-space-3);
  border-radius: var(--w-radius-sm);
  transition: background 0.15s ease, color 0.15s ease;
}
.chip:hover { color: var(--w-color-text); }
/* 激活态：surface 底 + primary 文字 + 边框内描边（纯令牌，双主题成立） */
.chip.active {
  background: var(--w-color-surface); color: var(--w-color-selected-text);
  box-shadow: inset 0 0 0 1px var(--w-color-border);
}

/* ---- 任务行：多行内容顶部对齐，操作 hover 显现（与侧栏 more 按钮同习惯） ---- */
.task-row { align-items: flex-start; }
.task-row.notification-target { background: var(--w-color-primary-soft); }
.task-main { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: var(--w-space-1); }
.task-tags { display: flex; align-items: center; gap: var(--w-space-2); flex-wrap: wrap; }
.cron { font-family: var(--w-font-mono); font-size: var(--w-font-size-sm); color: var(--w-color-text-2); }
.prompt { font-size: var(--w-font-size); }
.summary {
  font-size: var(--w-font-size-sm); color: var(--w-color-text-2);
  background: var(--w-color-surface-2); border-radius: var(--w-radius-sm);
  padding: var(--w-space-2);
}
.meta { display: flex; gap: var(--w-space-4); color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.meta-item { display: inline-flex; align-items: center; gap: var(--w-space-1); }
.meta-item .w-icon { font-size: 12px; }
.task-actions { opacity: 0; transition: opacity 0.15s ease; }
.task-row:hover .task-actions { opacity: 1; }
/* 触屏等无 hover 环境保底常显 */
@media (hover: none) { .task-actions { opacity: 1; } }

/* ---- 新建任务弹窗：仅间距走令牌，结构逻辑与原实现一致 ---- */
.create-form :deep(.n-form-item) { margin-bottom: var(--w-space-3); }
.hint { color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.type-field {
  display: flex;
  min-inline-size: 0;
  flex-direction: column;
  align-items: flex-start;
  gap: var(--w-space-1);
}
.type-hint { display: block; line-height: var(--w-line-height); }
.create-footer { display: flex; justify-content: flex-end; gap: var(--w-space-2); }
</style>
