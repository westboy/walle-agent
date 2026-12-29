<template>
  <section class="companion-input" aria-label="伙伴对话输入">
    <textarea
      ref="textarea"
      :value="modelValue"
      rows="1"
      maxlength="4000"
      :disabled="sending"
      placeholder="和小瓦说一句…"
      @input="onInput"
      @keydown="onKeydown"
      @compositionstart="composing = true"
      @compositionend="composing = false"
    />
    <div class="companion-input-footer">
      <span>{{ generating ? '正在执行' : 'Enter 发送 · Shift+Enter 换行' }}</span>
      <button type="button" :disabled="!modelValue.trim() || sending || generating" @click="submit">
        {{ sending ? '发送中' : generating ? '正在执行' : '发送' }}
      </button>
    </div>
  </section>
</template>

<script setup lang="ts">
import { nextTick, onMounted, ref, watch } from 'vue'

const props = withDefaults(defineProps<{ modelValue: string; sending?: boolean; generating?: boolean }>(), {
  sending: false,
  generating: false,
})
const emit = defineEmits<{
  'update:modelValue': [value: string]
  submit: []
  cancel: []
}>()

const textarea = ref<HTMLTextAreaElement>()
const composing = ref(false)

function resize(): void {
  const element = textarea.value
  if (!element) return
  element.style.height = 'auto'
  element.style.height = `${Math.min(element.scrollHeight, 72)}px`
}

function onInput(event: Event): void {
  emit('update:modelValue', (event.target as HTMLTextAreaElement).value)
}

function onKeydown(event: KeyboardEvent): void {
  if (event.key === 'Escape') {
    event.preventDefault()
    emit('cancel')
    return
  }
  if (event.key === 'Enter' && !event.shiftKey && !composing.value && !event.isComposing) {
    event.preventDefault()
    if (!props.sending && !props.generating && props.modelValue.trim()) emit('submit')
  }
}

function submit(): void {
  if (!props.sending && !props.generating && props.modelValue.trim()) emit('submit')
}

watch(() => props.modelValue, async () => {
  await nextTick()
  resize()
})

onMounted(async () => {
  await nextTick()
  resize()
  textarea.value?.focus()
})
</script>

<style scoped>
.companion-input {
  width: 100%;
  padding: 8px;
  border: 1px solid color-mix(in srgb, var(--w-color-primary) 24%, var(--w-color-border));
  border-radius: 14px;
  background: color-mix(in srgb, var(--w-color-surface) 96%, transparent);
  box-shadow: var(--w-shadow-composer);
  backdrop-filter: blur(10px);
  -webkit-app-region: no-drag;
}
.companion-input textarea {
  display: block;
  width: 100%;
  min-height: 28px;
  max-height: 72px;
  padding: 4px 5px;
  resize: none;
  border: 0;
  outline: 0;
  background: transparent;
  color: var(--w-color-text);
  font: inherit;
  font-size: var(--w-font-size-sm);
  line-height: 1.45;
}
.companion-input textarea::placeholder { color: var(--w-color-text-3); }
.companion-input-footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 4px 2px 0;
}
.companion-input-footer span {
  color: var(--w-color-text-3);
  font-size: 10px;
  line-height: 1.3;
}
.companion-input-footer button {
  flex: none;
  padding: 4px 10px;
  border: 0;
  border-radius: 8px;
  background: var(--w-color-primary);
  color: var(--w-color-on-primary);
  font-size: var(--w-font-size-xs);
  cursor: pointer;
}
.companion-input-footer button:disabled { opacity: 0.45; cursor: default; }
</style>
