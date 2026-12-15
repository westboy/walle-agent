<template>
  <n-popover v-model:show="open" trigger="click" placement="top-end" :show-arrow="false" :disabled="disabled"
    style="padding: 0">
    <template #trigger>
      <button ref="trigger" type="button" class="model-picker" :disabled="disabled" :aria-expanded="open"
        :aria-label="selected ? '选择模型，' + selected.label : '选择模型'" :title="selected?.label">
        <span class="current">{{ selected?.modelName || '选择模型' }}</span>
        <span v-if="levels.length" class="effort">{{ effortLabel(effort) }}</span>
        <Icon name="chevron-down" />
      </button>
    </template>
    <section class="picker" aria-label="选择模型" @keydown.esc.stop.prevent="close" @keydown.down.prevent="move(1)" @keydown.up.prevent="move(-1)">
      <div class="search">
        <Icon name="search" />
        <input ref="search" v-model="query" type="search" placeholder="搜索模型或供应商" aria-label="搜索模型或供应商"
          @keydown.enter.prevent="selectFirst" />
      </div>
      <div ref="list" class="list">
        <div v-for="group in groups" :key="group.id" class="group">
          <h4>{{ group.name }}</h4>
          <button v-for="model in group.models" :key="model.ref" type="button" class="choice"
            :title="model.id" :disabled="requireImage && model.imageSupport !== 'supported'"
            :aria-pressed="model.ref === selected?.ref" @click="choose(model.ref)">
            <span>{{ model.modelName }}</span>
            <small v-if="requireImage && model.imageSupport !== 'supported'">{{ model.imageSupport === 'unsupported' ? '不支持图片' : '图片能力未知' }}</small>
            <template v-else>
              <Icon v-if="model.imageSupport === 'supported'" name="file-image" aria-label="支持图片" />
              <small v-if="model.contextWindow">{{ tokenLabel(model.contextWindow) }}</small>
            </template>
            <Icon v-if="model.ref === selected?.ref" name="check" />
          </button>
        </div>
        <p v-if="!groups.length" class="empty">{{ query ? '没有匹配的模型' : '请在设置中添加或启用模型' }}</p>
      </div>
      <div v-if="levels.length" class="reasoning">
        <div class="level-head">
          <span>推理等级</span>
          <strong>{{ effortLabel(effort) }}</strong>
          <button type="button" class="reset" title="恢复模型默认等级" aria-label="恢复模型默认等级" @click="emit('effort', '')">
            <Icon name="refresh" />
          </button>
        </div>
        <input v-if="levels.length > 1" type="range" min="0" :max="levels.length - 1" step="1"
          :value="levels.indexOf(effort)" aria-label="推理等级" :aria-valuetext="effortLabel(effort)"
          @keydown.up.stop @keydown.down.stop @input="setLevel" />
        <div class="labels">
          <button v-for="level in levels" :key="level" type="button" :aria-pressed="level === effort"
            @click="emit('effort', level)">{{ effortLabel(level) }}</button>
        </div>
      </div>
    </section>
  </n-popover>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { effortLabel, groupModels, tokenLabel, type AccountModel } from '@/composables/modelCatalog'
import Icon from './Icon.vue'

const props = defineProps<{ models: AccountModel[]; selected?: AccountModel; effort: string; allowEffort: boolean; disabled?: boolean; requireImage?: boolean }>()
const emit = defineEmits<{ select: [value: string]; effort: [value: string] }>()
const open = ref(false)
const query = ref('')
const trigger = ref<HTMLButtonElement>()
const search = ref<HTMLInputElement>()
const list = ref<HTMLElement>()
const groups = computed(() => {
  const models = props.requireImage
    ? [...props.models].sort((a,b) => Number(b.imageSupport === 'supported') - Number(a.imageSupport === 'supported'))
    : props.models
  return groupModels(models, query.value)
})
defineExpose({ show: () => { if (!props.disabled) open.value = true } })
const levels = computed(() => {
  if (!props.allowEffort || !props.selected?.reasoningEfforts.length) return []
  const { reasoningEfforts, reasoningEffort } = props.selected
  return reasoningEffort ? reasoningEfforts : ['', ...reasoningEfforts]
})

watch(open, visible => { if (!visible) query.value = '' })
watch(search, input => input?.focus(), { flush: 'post' })
watch(() => props.disabled, disabled => { if (disabled) open.value = false })

function close() {
  open.value = false
  trigger.value?.focus()
}

function choose(value: string) {
  emit('select', value)
  close()
}

function selectFirst(event: KeyboardEvent) {
  const first = groups.value[0]?.models[0]
  if (first && !event.isComposing && (!props.requireImage || first.imageSupport === 'supported')) choose(first.ref)
}

function move(direction: number) {
  const buttons = Array.from(list.value?.querySelectorAll<HTMLButtonElement>('button:not(:disabled)') ?? [])
  const index = buttons.findIndex(button => button === document.activeElement)
  const next = index < 0 && direction < 0 ? buttons.at(-1) : buttons[index + direction]
  const target = next ?? search.value
  target?.focus()
}

function setLevel(event: Event) {
  emit('effort', levels.value[(event.target as HTMLInputElement).valueAsNumber])
}
</script>

<style scoped>
button, input { font: inherit; color: inherit; background: transparent; border: 0; }
button { cursor: pointer; border-radius: var(--w-radius-sm); }
button:focus-visible, input[type=range]:focus-visible { outline: 2px solid var(--w-color-primary); outline-offset: -2px; }
.model-picker {
  display: inline-flex; align-items: center; gap: var(--w-space-2); min-width: 0; max-width: min(100%, 250px);
  margin-left: auto; padding: 6px var(--w-space-2); color: var(--w-color-text-2); font-size: var(--w-font-size-sm);
}
.model-picker:disabled { opacity: .55; cursor: default; }
.model-picker:hover:not(:disabled), .model-picker[aria-expanded=true], .choice:hover, .reset:hover { background: var(--w-color-surface-2); }
.current, .choice span, h4 { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.w-icon, .effort { flex: none; }
.effort, .choice small, h4, .empty, .labels, .search, .reset { color: var(--w-color-text-3); font-size: var(--w-font-size-xs); }
.picker { width: min(310px, calc(100vw - 36px)); font-size: var(--w-font-size-sm); color: var(--w-color-text); }
.search, .level-head, .choice, .labels { display: flex; align-items: center; gap: var(--w-space-2); }
.search { margin: 0 var(--w-space-3); padding-block: var(--w-space-3); border-bottom: 1px solid var(--w-color-border); }
.search input { outline: none; flex: 1; min-width: 0; color: var(--w-color-text); font-size: var(--w-font-size-sm); }
.list { overflow-y: auto; max-height: min(298px, 37vh); padding: 6px; overscroll-behavior: contain; }
h4 { padding: var(--w-space-2); font-weight: var(--w-font-weight-medium); }
.choice { width: 100%; text-align: left; padding: var(--w-space-2); }
.choice span { flex: 1; }
.choice:disabled { opacity: .6; cursor: not-allowed; }
.choice[aria-pressed=true] { background: var(--w-color-primary-soft); color: var(--w-color-selected-text); }
.empty { text-align: center; padding: var(--w-space-4); }
.reasoning { padding: var(--w-space-3) var(--w-space-4); border-top: 1px solid var(--w-color-border); }
.level-head strong { margin-left: auto; color: var(--w-color-selected-text); }
.reset { display: grid; place-items: center; padding: 4px; }
input[type=range] { width: 100%; accent-color: var(--w-color-primary); cursor: pointer; margin: var(--w-space-2) 0 0; }
.labels { justify-content: space-between; margin-inline: -6px; }
.labels button { min-width: 28px; padding: 4px 0; }
.labels button[aria-pressed=true], .labels button:hover { color: var(--w-color-selected-text); }
</style>
