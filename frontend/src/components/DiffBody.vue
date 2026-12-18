<template>
  <p v-if="error" class="hint" role="alert">{{ error }}
    <button type="button" @click="load()">重新读取</button>
  </p>
  <p v-else-if="loading && !diff" class="hint" aria-busy="true">正在读取差异…</p>
  <p v-else-if="diff?.message" class="hint">{{ diff.message }}</p>
  <template v-else-if="diff">
    <div class="code" :class="{ wrap }" :aria-label="file.path + ' 的差异'">
      <div v-for="(row, index) in rows" :key="index" class="line" :class="row.kind">
        <span v-if="row.kind === 'hunk' || row.kind === 'note'">{{ row.text }}</span>
        <template v-else>
          <span class="num">{{ row.old }}</span><span class="num">{{ row.next }}</span>
          <span class="sign">{{ row.kind === 'add' ? '+' : row.kind === 'del' ? '−' : ' ' }}</span>
          <span class="source-line" v-html="row.html"></span>
        </template>
      </div>
      <pre v-if="!rows.length">{{ diff.content }}</pre>
    </div>
    <button v-if="diff.truncated" type="button" class="more" :disabled="loading" @click="load(true)">加载更多</button>
  </template>
</template>

<script setup lang="ts">
import { computed, onMounted, onBeforeUnmount } from 'vue'
import { useDiffPage } from '@/stores/gitdiff'
import { parseDiff, type ReviewFile } from '@/composables/reviewDiff'
import { highlightDiffLine } from '@/composables/useMarkdown'

const props = defineProps<{ conversationId: string; file: ReviewFile; runId?: string; wrap?: boolean }>()
const emit = defineEmits<{ ready: [] }>()
const { diff, loading, error, readPage, reset } = useDiffPage(props.conversationId, props.file, props.runId)
const rows = computed(() => parseDiff(diff.value?.content ?? '').map(row => ({
  ...row, html: row.kind === 'hunk' || row.kind === 'note' ? '' : highlightDiffLine(row.text, props.file.path),
})))
async function load(append = false) {
  await readPage(append)
  if (!append) emit('ready')
}
onMounted(() => load())
onBeforeUnmount(reset)
</script>

<style scoped>
.more, .hint button { background: transparent; border: 0; font: inherit; color: var(--w-color-link); cursor: pointer; }
.hint { color: var(--w-color-text-2); font-size: var(--w-font-size-xs); }
.hint { padding: 12px; margin: 0; overflow-wrap: anywhere; }
.more { display: block; margin: 8px auto; }
.code { overflow-x: auto; font: 13px/21px var(--w-font-mono); border-bottom: 1px solid var(--w-color-border); }
.code.wrap { overflow-x: hidden; }
.code pre { margin: 0; padding: 8px; font: inherit; }
.line { display: grid; grid-template-columns: 5ch 5ch 3ch auto; width: max-content; min-width: 100%; border-left: 3px solid transparent; }
.code.wrap .line { grid-template-columns: 5ch 5ch 3ch minmax(0, 1fr); width: auto; }
.source-line { white-space: pre; tab-size: 4; padding-right: 12px; }
.code.wrap .source-line { min-width: 0; white-space: pre-wrap; overflow-wrap: anywhere; }
.code.wrap pre, .code.wrap .hunk, .code.wrap .note { white-space: pre-wrap; overflow-wrap: anywhere; }
.sign, .num { color: var(--w-color-text-3); text-align: right; user-select: none; }
.sign { text-align: center; }
.add { border-color: var(--w-color-success); background: color-mix(in srgb, var(--w-color-success) 12%, transparent); }
.del { border-color: var(--w-color-danger); background: color-mix(in srgb, var(--w-color-danger) 11%, transparent); }
.add .sign { color: var(--w-color-success-text); }
.del .sign { color: var(--w-color-danger-text); }
.hunk, .note { display: block; padding: 2px 12px; background: var(--w-color-surface-2); color: var(--w-color-text-2); font-size: 11px; }
</style>
