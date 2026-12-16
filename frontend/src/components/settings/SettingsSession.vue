<template>
  <section class="settings-section">
    <header class="settings-section-head">
      <h2 class="settings-section-title">会话设置</h2>
      <p class="settings-section-desc">设置长对话的压缩时机、保留的原文和生成摘要的模型。</p>
    </header>
    <div class="settings-section-body">
      <section class="settings-option-group" aria-labelledby="compression-label">
        <div class="list-row">
          <div class="list-row-main">
            <h3 class="list-row-title" id="compression-label">自动压缩长对话</h3>
            <div class="list-row-sub">先精简较早的工具结果，必要时将早期对话整理成摘要。</div>
          </div>
          <n-switch v-model:value="compressEnabled" aria-labelledby="compression-label" />
        </div>
        <div v-if="compressEnabled" class="list-row">
          <div class="list-row-main">
            <div class="list-row-title">保留原文的轮数</div>
            <div class="list-row-sub">默认保留最近 4 轮完整对话。</div>
          </div>
          <n-input-number v-model:value="keepTurns" size="small" :min="1" :max="20" style="width: 110px" />
        </div>
        <div v-if="compressEnabled" class="list-row">
          <div class="list-row-main">
            <div class="list-row-title">开始压缩的 Token 数</div>
            <div class="list-row-sub">默认在对话占用模型上下文窗口的 80% 时开始压缩。</div>
          </div>
          <n-input-number v-model:value="maxTokens" size="small" :min="1000" :step="1000" placeholder="自动" style="width: 140px" />
        </div>
        <div v-if="compressEnabled" class="list-row">
          <div class="list-row-main">
            <div class="list-row-title">生成摘要的模型</div>
            <div class="list-row-sub">默认沿用当前模型。目标和计划始终使用已选模型。</div>
          </div>
          <n-select v-model:value="summarizeModel" :options="modelOptions" size="small" clearable placeholder="使用当前模型" style="width: 220px" />
        </div>
      </section>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { ConfigService } from '@/api'
import { useConfigStore } from '@/stores/config'

const configStore = useConfigStore()
const modelOptions = computed(() =>
  configStore.availableModels().map((m) => ({ label: m.label, value: m.ref })),
)

const compressEnabled = ref(true)
const keepTurns = ref(4)
const maxTokens = ref<number | null>(null)
const summarizeModel = ref<string | null>(null)

// 仅响应用户修改，读取已保存的配置时不回写默认值。
let loaded = false
onMounted(async () => {
  if (!configStore.loaded) void configStore.load()
  const [c, kt, mt, sm] = await Promise.all([
    ConfigService.GetSetting('context.compressEnabled'),
    ConfigService.GetSetting('context.keepTurns'),
    ConfigService.GetSetting('context.maxTokens'),
    ConfigService.GetSetting('context.summarizeModel'),
  ])
  compressEnabled.value = c !== '0'
  const ktNum = Number(kt)
  keepTurns.value = Number.isFinite(ktNum) && ktNum > 0 ? ktNum : 4
  const mtNum = Number(mt)
  maxTokens.value = Number.isFinite(mtNum) && mtNum > 0 ? mtNum : null
  summarizeModel.value = sm || null
  loaded = true
})

watch([compressEnabled, keepTurns, maxTokens, summarizeModel], async () => {
  if (!loaded) return
  await Promise.all([
    ConfigService.SetSetting('context.compressEnabled', compressEnabled.value ? '1' : '0'),
    ConfigService.SetSetting('context.keepTurns', String(keepTurns.value)),
    ConfigService.SetSetting('context.maxTokens', maxTokens.value ? String(maxTokens.value) : ''),
    ConfigService.SetSetting('context.summarizeModel', summarizeModel.value ?? ''),
  ])
}, { flush: 'sync' })
</script>
