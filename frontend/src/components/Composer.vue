/* Composer：对话输入区。单一悬浮卡片结构（对齐成熟桌面 Agent）：
 *  ┌─ 输入框（/ 触发技能浮层，锚定输入框顶部展开）
 *  └─ 底栏：「+」快捷菜单（目标/对比）→ 运行模式芯片（计划只读/必要时询问/完全自动）
 *           → 模型选择 → 发送/停止
 * 原四联快捷 chip 行收敛进「+」菜单且只保留发起动作；轨迹/产物移入 ChatView 页头；
 * 运行模式以预设语义为主语言，专用预设（极简/创造/编排）在菜单内单独分区。
 * variant：父级经 class 落下——is-center 为空态悬浮样式（无停靠边框、带投影），
 * 缺省为消息流下方的停靠样式。 */
<template>
  <div class="composer" :class="{ 'is-disabled': !canSend }">
    <div class="composer-card">
      <!-- 输入区：斜杠技能浮层以输入框为锚点顶部展开 -->
      <n-popover :show="slashOpen && filteredSlashSkills.length > 0" trigger="manual" placement="top-start" :show-arrow="false" style="padding: 0">
        <template #trigger>
          <n-input
            ref="inputRef"
            v-model:value="text"
            type="textarea"
            :autosize="{ minRows: 2, maxRows: 8 }"
            :placeholder="placeholder"
            :disabled="inputDisabled"
            :bordered="false"
            class="composer-input"
            @keydown.enter.exact.prevent="onSend"
            @blur="slashOpen = false"
          />
        </template>
        <div class="slash-menu">
          <div
            v-for="s in filteredSlashSkills"
            :key="s.name"
            class="slash-item"
            @mousedown.prevent="pickSlashSkill(s.name)"
          >
            <Icon name="zap" class="slash-icon" />
            <span class="slash-name">/{{ s.name }}</span>
            <span class="slash-desc">{{ s.description }}</span>
          </div>
          <p v-if="!filteredSlashSkills.length" class="slash-empty">无匹配技能</p>
        </div>
      </n-popover>

      <!-- 底栏：+ 菜单 / 模式 / 模型 / 发送 -->
      <div class="composer-foot">
        <ComposerMenu
          icon="plus"
          title="快捷操作"
          :disabled="!canSend"
          :items="plusItems"
          @select="onPlusSelect"
        />
        <ComposerMenu
          icon="sliders"
          :label="modeLabel"
          :title="`运行模式：${modeLabel}`"
          :disabled="sending || planLocked"
          caret
          trigger-class="mode-chip"
          :items="modeMenuItems"
          @select="onModeSelect"
        />

        <span class="foot-spacer" />

        <n-select
          v-if="!compareMode"
          v-model:value="modelRef"
          :options="modelOptions"
          size="small"
          class="model-select"
          placeholder="选择模型"
          :disabled="sending || planLocked"
        />
        <n-select
          v-else
          v-model:value="compareModels"
          :options="compareOptions"
          multiple
          filterable
          size="small"
          class="model-select compare-select"
          placeholder="选择 1-4 个对比模型"
          :disabled="sending || planLocked"
          :max-tag-count="1"
        />
        <n-popover
          v-if="!compareMode && reasoningEffortOptions.length"
          trigger="click"
          placement="top-end"
          :show-arrow="false"
        >
          <template #trigger>
            <n-button quaternary size="tiny" class="effort-chip" :disabled="sending">
              <Icon name="brain" class="effort-icon" />
              思考：{{ effectiveReasoningEffortLabel }}
            </n-button>
          </template>
          <div class="effort-menu">
            <div class="effort-title">思考强度</div>
            <div class="effort-options">
              <n-button
                v-for="option in reasoningEffortOptions"
                :key="option.value"
                :type="effectiveReasoningEffort === option.value ? 'primary' : 'tertiary'"
                size="tiny"
                @click="reasoningEffort = option.value"
              >
                {{ option.label }}
              </n-button>
            </div>
          </div>
        </n-popover>
        <span v-if="compareMode" class="compare-hint">对比 <b class="compare-count">{{ compareModels.length }}</b>/4 · 仅比较回答</span>
        <span v-else-if="planLocked" class="composer-hint"><Icon name="clock" class="hint-icon" />计划处理中，普通发送已暂停</span>
        <span v-else-if="refineTarget" class="composer-hint"><Icon name="edit" class="hint-icon" />补充计划 · 实施请从计划卡确认</span>
        <span v-else-if="planAction" class="composer-hint"><Icon name="file-text" class="hint-icon" />下一条消息先出计划，确认后实施</span>
        <span v-else-if="!canSend" class="composer-hint"><Icon name="alert" class="hint-icon" />请先创建会话</span>

        <n-button
          v-if="!sending"
          type="primary"
          circle
          class="send-btn"
          :disabled="!canSend || planLocked || !text.trim() || !sendReady"
          title="发送（Enter）"
          @click="onSend"
        >
          <template #icon><Icon name="arrow-up" /></template>
        </n-button>
        <n-button v-else type="error" circle class="send-btn" :title="stopping ? '正在停止' : '停止生成'" :loading="stopping" @click="onCancel">
          <template #icon><Icon name="square" /></template>
        </n-button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { ConfigService, SkillService, type PlanDTO, type PresetDTO } from '@/api'
import { useConfigStore } from '@/stores/config'
import { useWorkspaceStore } from '@/stores/workspace'
import { useGoalCreate } from '@/composables/useGoalCreate'
import Icon from './Icon.vue'
import ComposerMenu, { type ComposerMenuItem } from './ComposerMenu.vue'

const props = defineProps<{
  sending: boolean
  stopping: boolean
  canSend: boolean
  conversationId: string | null
  activeModelRef?: string
  activePresetId?: string
  goalRunning?: boolean
  goalPresent?: boolean
  activePlan?: PlanDTO | null
  workspaceBound?: boolean
}>()
const emit = defineEmits<{
  (e: 'send', content: string, modelRef: string, presetId: string, reasoningEffort: string): void
  (e: 'compare', content: string, modelRefs: string[], presetId: string): void
  (e: 'plan', content: string, modelRef: string, presetId: string): void
  (e: 'refine', target: { planId: string; version: number }, content: string, modelRef: string, presetId: string): void
  (e: 'choose-workspace'): void
  (e: 'cancel'): void
}>()

const configStore = useConfigStore()
const workspaceStore = useWorkspaceStore()
const { requestOpen: requestGoalCreate } = useGoalCreate()
const text = ref(workspaceStore.state.composerDraft)
const inputRef = ref<any>(null)
const planAction = ref(false)
// 从 props 初始化：组件随空态/会话态切换会重挂载，watch 不会在挂载时补同步
const modelRef = ref(props.activeModelRef || configStore.defaultModelRef)
const reasoningEffort = ref('')

// 运行模式（预设）：跟随会话绑定，用户可在发送前临时改选（按消息覆盖）
const presetId = ref(props.activePresetId || 'standard')
const presets = ref<PresetDTO[]>([])

// 常用运行模式：计划档=strict（只读分析）/ 标准档=balanced / 自动档=auto。
// 芯片与菜单以预设语义为主语言，专用预设单独分区
const PERMISSION_LEVELS: { presetId: string; icon: string; label: string; desc: string }[] = [
  { presetId: 'plan', icon: 'alert', label: '计划（只读分析）', desc: '只读分析并输出实施计划，不修改文件或执行命令' },
  { presetId: 'standard', icon: 'check', label: '标准 · 必要时询问', desc: '低风险工具直接运行，中高风险工具需要审批' },
  { presetId: 'auto', icon: 'zap', label: '自动 · 无需审批', desc: '允许可用工具直接执行，仍受工具限制和钩子约束' },
]
// 运行模式名（按 presetId 反查，用于芯片标签；不依赖预设列表加载完成）
const LEVEL_NAME_BY_PRESET: Record<string, string> = {
  plan: '计划（只读分析）',
  standard: '标准 · 必要时询问',
  auto: '自动 · 无需审批',
}
// 专用预设的一句话说明（非权限语义的 workflow 模式）
const PRESET_DESC: Record<string, string> = {
  minimal: '基础文件与命令工具',
  creator: '创建并验证工具插件',
  ptc: '用程序编排多个工具调用',
}
const PERMISSION_DESC: Record<string, string> = {
  balanced: '中高风险工具需审批',
  strict: '非低风险工具需审批',
  auto: '工具直接执行，无需审批',
}

// 芯片标签：标准/计划/自动 档显示运行模式名，专用预设显示预设名
const modeLabel = computed(
  () =>
    LEVEL_NAME_BY_PRESET[presetId.value] ??
    presets.value.find((p) => p.id === presetId.value)?.name ??
    '标准',
)

// 跟随主会话绑定预设：切换会话时同步（空值回落标准档，与后端默认一致）
watch(
  [() => props.conversationId, () => props.activePresetId],
  ([, preset]) => {
    presetId.value = preset || 'standard'
  },
)

// 对比模式比较相同提示词下的文字回答，工具在后端禁用。
const compareMode = ref(false)
const compareModels = ref<string[]>([])
const refineTarget = computed<{ planId: string; version: number } | null>(() => {
  const plan = props.activePlan
  if (!plan || !['awaiting', 'needs_update', 'interrupted'].includes(plan.status)) return null
  return { planId: plan.id, version: plan.currentVersion }
})
const planLocked = computed(() => {
  const plan = props.activePlan
  return !!plan && ['draft', 'refining', 'confirmed'].includes(plan.status)
})
const inputDisabled = computed(() => !props.canSend || planLocked.value)
const placeholder = computed(() => {
  if (planLocked.value) return '计划正在处理，请等待计划卡更新'
  if (refineTarget.value) {
    const version = refineTarget.value.version
    return version > 0 ? `补充计划 v${version}，Enter 提交` : '补充计划，Enter 提交'
  }
  if (planAction.value) return '描述要交付的结果，Enter 生成只读计划'
  return '输入消息，以 / 开头使用命令或技能'
})
watch([() => props.conversationId, () => workspaceStore.stateKey], () => {
  text.value = workspaceStore.state.composerDraft
  compareMode.value = false
  planAction.value = false
})
watch(text, (value) => workspaceStore.setComposerDraft(value))
watch(() => props.activePlan?.status, (status) => {
  if (!status || ['done', 'cancelled'].includes(status)) planAction.value = false
})

const modelOptions = computed(() =>
  configStore.availableModels().map((m) => ({ label: m.label, value: m.ref })),
)

const selectedModel = computed(() =>
  configStore.availableModels().find((m) => m.ref === modelRef.value),
)

const reasoningEffortLabels: Record<string, string> = { low: '低', medium: '中', high: '高' }
const reasoningEffortOptions = computed(() =>
  (selectedModel.value?.reasoningEfforts ?? []).map((value: string) => ({
    label: reasoningEffortLabels[value] ?? value,
    value,
  })),
)

const effectiveReasoningEffort = computed(() => {
  const override = reasoningEffort.value
  if (override && selectedModel.value?.reasoningEfforts?.includes(override)) return override
  return selectedModel.value?.reasoningEffort ?? ''
})

const effectiveReasoningEffortLabel = computed(() =>
  reasoningEffortLabels[effectiveReasoningEffort.value] ?? (effectiveReasoningEffort.value || '默认'),
)

watch(modelRef, () => {
  reasoningEffort.value = ''
})

// 达到 4 路上限后禁用未选项，与后端 MaxCompareModels 对齐
const compareOptions = computed(() =>
  configStore.availableModels().map((m) => ({
    label: m.label,
    value: m.ref,
    disabled: compareModels.value.length >= 4 && !compareModels.value.includes(m.ref),
  })),
)

// 对比模式就绪判定：至少选中 1 个模型
const sendReady = computed(() => (compareMode.value ? compareModels.value.length > 0 : !!modelRef.value))

// 跟随主会话绑定模型：切换会话或接力（AdoptComparison 改主会话 model_id）后同步选择
watch(
  [() => props.conversationId, () => props.activeModelRef],
  ([, model]) => {
    modelRef.value = model || configStore.defaultModelRef
  },
)

// 开关对比模式：开启时以当前单选模型预选，关闭时清空多选
watch(compareMode, (on) => {
  compareModels.value = on && modelRef.value ? [modelRef.value] : []
})

// 斜杠命令：输入 "/" 时展示技能列表
const slashOpen = ref(false)
const slashQuery = ref('')
const slashSkills = ref<{ name: string; description: string }[]>([])

watch(text, (v) => {
  if (v.startsWith('/') && !v.includes(' ')) {
    slashQuery.value = v.slice(1)
    if (slashSkills.value.length === 0) {
      SkillService.ListSkills()
        .then((list) => {
          slashSkills.value = list.filter((s) => s.enabled).map((s) => ({ name: s.name, description: s.description }))
        })
        .catch(() => {})
    }
    slashOpen.value = true
  } else {
    slashOpen.value = false
  }
})

const filteredSlashSkills = computed(() =>
  slashQuery.value
    ? slashSkills.value.filter((s) => s.name.includes(slashQuery.value))
    : slashSkills.value,
)

function pickSlashSkill(name: string) {
  text.value = `/${name} `
  slashOpen.value = false
}

// 「+」快捷菜单：只放「发起动作」类入口（目标 / 对比）。
// 轨迹、产物属查看面板，不放此处——移入 ChatView 页头图标按钮
const goalDisabledReason = computed(() => {
  if (compareMode.value) return '退出对比模式后可设定目标'
  if (planAction.value || refineTarget.value || props.activePlan) return '请先完成或取消当前计划'
  if (presetId.value === 'plan') return '计划模式为只读，无法启动目标'
  if (props.goalPresent) return '请先完成或终止当前目标'
  if (!modelRef.value) return '请先选择模型'
  return ''
})

const plusItems = computed<ComposerMenuItem[]>(() => [
  {
    key: 'plan',
    icon: 'file-text',
    label: '计划',
    desc: props.activePlan
      ? '当前会话已有计划，请在计划卡继续'
      : !props.workspaceBound
        ? '先为当前会话选择工作目录'
        : '下一条消息先出计划，确认后实施',
    active: planAction.value,
    disabled: !!props.activePlan || compareMode.value,
  },
  {
    key: 'goal',
    icon: 'target',
    label: '目标',
    desc: goalDisabledReason.value || '设定完成标准并持续推进',
    disabled: !!goalDisabledReason.value,
  },
  { key: 'compare', icon: 'columns', label: '对比模式', desc: '多模型并行回答同一问题，工具不可用', active: compareMode.value, disabled: planAction.value || !!refineTarget.value || !!props.activePlan },
])

// 运行模式菜单：常用模式（主）+ 专用预设（次）
const modeMenuItems = computed<ComposerMenuItem[]>(() => {
  const levels = PERMISSION_LEVELS.map((lv) => ({
    key: lv.presetId,
    icon: lv.icon,
    label: lv.label,
    desc:
      lv.presetId === 'plan' && props.goalRunning
        ? '目标进行中，请先暂停或终止目标'
        : lv.desc,
    section: '运行模式',
    active: presetId.value === lv.presetId,
    disabled: lv.presetId === 'plan' && props.goalRunning,
  }))
  const specialized = presets.value
    .filter((p) => !LEVEL_NAME_BY_PRESET[p.id])
    .map((p) => ({
      key: p.id,
      icon: 'sliders',
      label: p.name,
      desc: PRESET_DESC[p.id] ?? PERMISSION_DESC[p.permissionMode] ?? '',
      section: '专用模式',
      active: presetId.value === p.id,
    }))
  return [...levels, ...specialized]
})

function onPlusSelect(key: string) {
  if (key === 'plan') {
    if (props.activePlan || compareMode.value) return
    if (!props.workspaceBound) {
      emit('choose-workspace')
      return
    }
    planAction.value = true
    compareMode.value = false
    nextTick(() => inputRef.value?.focus())
  } else if (key === 'goal') {
    if (!props.conversationId || goalDisabledReason.value) return
    requestGoalCreate({
      conversationId: props.conversationId,
      presetId: presetId.value,
      presetLabel: modeLabel.value,
      modelRef: modelRef.value,
      modelLabel: selectedModel.value?.label ?? modelRef.value,
    })
  } else if (key === 'compare') {
    compareMode.value = !compareMode.value
  }
}

function onModeSelect(key: string) {
  presetId.value = key
}

function onSend() {
  const content = text.value.trim()
  if (!content || !sendReady.value || planLocked.value) return
  if (planAction.value) {
    emit('plan', content, modelRef.value, presetId.value)
  } else if (refineTarget.value) {
    emit('refine', refineTarget.value, content, modelRef.value, presetId.value)
  } else if (compareMode.value) {
    // 去重后交给 store 走 CompareModels（后端同样拒绝重复引用）
    emit('compare', content, [...new Set(compareModels.value)], presetId.value)
  } else {
    emit('send', content, modelRef.value, presetId.value, effectiveReasoningEffort.value)
  }
  text.value = ''
  planAction.value = false
  slashOpen.value = false
}

defineExpose({ focus: () => inputRef.value?.focus() })

function onCancel() {
  emit('cancel')
}

onMounted(() => {
  ConfigService.ListPresets()
    .then((list) => {
      presets.value = list
    })
    .catch(() => {})
})
</script>

<style scoped>
.composer {
  position: relative;
  z-index: 3;
  padding: var(--w-space-3) var(--w-space-6) var(--w-space-4);
}
/* 空态悬浮：去掉停靠感，卡片直接浮在背景上（投影替代分隔线） */
.composer.is-center { padding: 0; }
.composer-card {
  max-width: var(--w-chat-max-width);
  margin: 0 auto;
  background: var(--w-color-surface);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-lg);
  padding: var(--w-space-3) var(--w-space-3) var(--w-space-2);
  box-shadow: var(--w-shadow-pop);
  transition: border-color 0.15s ease, box-shadow 0.15s ease;
}
.composer.is-center .composer-card {
  box-shadow: var(--w-shadow-pop);
  padding: var(--w-space-3) var(--w-space-3) var(--w-space-2);
}
.composer-card:focus-within {
  border-color: var(--w-color-primary);
  box-shadow: 0 0 0 3px var(--w-color-primary-soft);
}
.composer.is-center .composer-card:focus-within {
  box-shadow: 0 0 0 3px var(--w-color-primary-soft), var(--w-shadow-pop);
}
.composer.is-disabled .composer-card { opacity: 0.7; }

.composer-card :deep(.n-input),
.composer-card :deep(.n-input .n-input-wrapper),
.composer-card :deep(.n-input textarea) {
  background-color: var(--w-color-surface) !important;
}
.composer-card :deep(.n-input .n-input-wrapper) { padding: 0; }
.composer-card :deep(.n-input textarea) { caret-color: var(--w-color-primary); }
.composer-input { font-size: var(--w-font-size); }

/* 底栏：+ 菜单 / 模式 / 模型 / 发送 */
.composer-foot {
  display: flex; align-items: center; gap: var(--w-space-1);
  margin-top: var(--w-space-1);
}
.foot-spacer { flex: 1; }
.mode-chip { font-weight: 500; color: var(--w-color-text-2); }
.mode-chip .trigger-label { max-width: 120px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.model-select { width: 200px; }
.model-select :deep(.n-base-selection) { background-color: transparent !important; }
.effort-chip { color: var(--w-color-text-2); font-weight: 500; }
.effort-icon { color: var(--w-color-thinking); font-size: 13px; }
.effort-menu { min-width: 220px; padding: var(--w-space-1); }
.effort-title { padding: var(--w-space-1) var(--w-space-2); color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.effort-options { display: flex; gap: var(--w-space-1); padding: var(--w-space-1); }
.compare-select { width: 260px; }
.compare-hint { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); white-space: nowrap; }
.compare-count { color: var(--w-color-primary); font-family: var(--w-font-mono); font-weight: 600; }
.composer-hint {
  display: inline-flex; align-items: center; gap: var(--w-space-1);
  color: var(--w-color-text-3); font-size: var(--w-font-size-sm); white-space: nowrap;
}
.hint-icon { color: var(--w-color-warning); font-size: 13px; }
.send-btn { margin-left: var(--w-space-1); flex-shrink: 0; }

/* 斜杠菜单：与 ComposerMenu 同款行结构（图标 + 名称 + 描述） */
.slash-menu { min-width: 280px; max-width: 420px; max-height: 240px; overflow-y: auto; padding: var(--w-space-1); }
.slash-item {
  display: flex; gap: var(--w-space-2); align-items: center;
  padding: var(--w-space-2); cursor: pointer;
  border-radius: var(--w-radius-sm);
}
.slash-item:hover { background: var(--w-color-surface-2); }
.slash-icon { color: var(--w-color-primary); font-size: 14px; flex-shrink: 0; }
.slash-name {
  font-family: var(--w-font-mono); color: var(--w-color-primary);
  font-size: var(--w-font-size-sm); font-weight: 600; flex-shrink: 0;
}
.slash-desc {
  color: var(--w-color-text-3); font-size: var(--w-font-size-sm);
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.slash-empty {
  padding: var(--w-space-3); text-align: center;
  color: var(--w-color-text-3); font-size: var(--w-font-size-sm);
}
</style>
