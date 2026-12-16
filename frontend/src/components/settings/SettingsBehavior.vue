<template>
  <section class="settings-section">
    <header class="settings-section-head">
      <h2 class="settings-section-title">模型偏好</h2>
      <p class="settings-section-desc">设置模型暂时不可用时的切换顺序和次数上限。</p>
    </header>
    <div class="settings-section-body">
      <section class="settings-option-group" aria-labelledby="fallback-label">
        <div class="list-row">
          <div class="list-row-main">
            <h3 class="list-row-title" id="fallback-label">自动切换备用模型</h3>
            <div class="list-row-sub">遇到网络错误或请求限流时，按顺序尝试其他模型。</div>
          </div>
          <n-switch v-model:value="failoverEnabled" aria-labelledby="fallback-label" />
        </div>
        <div v-if="failoverEnabled" class="list-row">
          <div class="list-row-main">
            <div class="list-row-title">模型切换顺序</div>
            <div class="list-row-sub">先选常用模型，再依次选择备用模型。</div>
          </div>
          <n-select v-model:value="failoverChain" multiple :options="modelOptions" size="small" placeholder="按顺序选择模型" style="width: 260px" />
        </div>
        <div v-if="failoverEnabled" class="list-row">
          <div class="list-row-main">
            <div class="list-row-title">最多切换次数</div>
            <div class="list-row-sub">默认比所选模型数量少 1 次，留空或填 0 使用默认值。</div>
          </div>
          <n-input-number v-model:value="failoverRetries" size="small" :min="0" :max="10" placeholder="自动" style="width: 140px" />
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

const failoverEnabled = ref(true)
const failoverChain = ref<string[]>([])
const failoverRetries = ref<number | null>(null)

// 仅响应用户修改，读取已保存的配置时不回写默认值。
let loaded = false
onMounted(async () => {
  if (!configStore.loaded) void configStore.load()
  const [fe, fc, fr] = await Promise.all([
    ConfigService.GetSetting('failover.enabled'),
    ConfigService.GetSetting('failover.chain'),
    ConfigService.GetSetting('failover.maxRetries'),
  ])
  failoverEnabled.value = fe !== '0'
  try {
    const parsed = fc ? JSON.parse(fc) : []
    failoverChain.value = Array.isArray(parsed) ? parsed.filter((x) => typeof x === 'string') : []
  } catch {
    failoverChain.value = []
  }
  // 注意 Number('') === 0：空串必须先判空，否则"自动"会被解析成 0
  const frNum = fr.trim() === '' ? NaN : Number(fr)
  failoverRetries.value = Number.isFinite(frNum) && frNum >= 0 ? frNum : null
  loaded = true
})

watch([failoverEnabled, failoverChain, failoverRetries], async () => {
  if (!loaded) return
  await Promise.all([
    ConfigService.SetSetting('failover.enabled', failoverEnabled.value ? '1' : '0'),
    ConfigService.SetSetting('failover.chain', JSON.stringify(failoverChain.value)),
    ConfigService.SetSetting('failover.maxRetries', failoverRetries.value != null ? String(failoverRetries.value) : ''),
  ])
}, { flush: 'sync' })
</script>
