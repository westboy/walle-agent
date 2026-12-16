/* SettingsBehavior：上下文压缩与模型故障转移。
 * 键名与 internal/agent/context_compress.go、failover.go 的读取方一致；
 * 空值写 ""，读取方解析失败即回落缺省（等价"自动"）。 */
<template>
  <section class="settings-section">
    <header class="settings-section-head">
      <h2 class="settings-section-title">模型偏好</h2>
      <p class="settings-section-desc">选择如何精简长对话，以及模型不可用时是否自动切换。</p>
    </header>
    <div class="settings-section-body">
      <section class="model-preference" aria-labelledby="compression-label">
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
      <section class="model-preference" aria-labelledby="fallback-label">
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

const compressEnabled = ref(true)
const keepTurns = ref(4)
const maxTokens = ref<number | null>(null)
const summarizeModel = ref<string | null>(null)
const failoverEnabled = ref(true)
const failoverChain = ref<string[]>([])
const failoverRetries = ref<number | null>(null)
// 加载完成前不触发回写，避免把缺省值写进 settings 表
const behaviorLoaded = ref(false)

async function loadBehavior() {
  const [c, kt, mt, sm, fe, fc, fr] = await Promise.all([
    ConfigService.GetSetting('context.compressEnabled'),
    ConfigService.GetSetting('context.keepTurns'),
    ConfigService.GetSetting('context.maxTokens'),
    ConfigService.GetSetting('context.summarizeModel'),
    ConfigService.GetSetting('failover.enabled'),
    ConfigService.GetSetting('failover.chain'),
    ConfigService.GetSetting('failover.maxRetries'),
  ])
  compressEnabled.value = c !== '0'
  const ktNum = Number(kt)
  keepTurns.value = Number.isFinite(ktNum) && ktNum > 0 ? ktNum : 4
  const mtNum = Number(mt)
  maxTokens.value = Number.isFinite(mtNum) && mtNum > 0 ? mtNum : null
  summarizeModel.value = sm || null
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
  behaviorLoaded.value = true
}

async function saveBehavior() {
  await Promise.all([
    ConfigService.SetSetting('context.compressEnabled', compressEnabled.value ? '1' : '0'),
    ConfigService.SetSetting('context.keepTurns', String(keepTurns.value)),
    ConfigService.SetSetting('context.maxTokens', maxTokens.value ? String(maxTokens.value) : ''),
    ConfigService.SetSetting('context.summarizeModel', summarizeModel.value ?? ''),
    ConfigService.SetSetting('failover.enabled', failoverEnabled.value ? '1' : '0'),
    ConfigService.SetSetting('failover.chain', JSON.stringify(failoverChain.value)),
    ConfigService.SetSetting('failover.maxRetries', failoverRetries.value != null ? String(failoverRetries.value) : ''),
  ])
}

watch(
  [compressEnabled, keepTurns, maxTokens, summarizeModel, failoverEnabled, failoverChain, failoverRetries],
  async () => {
    if (behaviorLoaded.value) await saveBehavior()
  },
)

onMounted(() => {
  configStore.load()
  void loadBehavior()
})
</script>

<style scoped>
.model-preference {
  padding: 0 var(--w-space-4);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-md);
  background: var(--w-color-surface);
}
.model-preference .list-row {
  padding: var(--w-space-2) 0;
  border: 0;
  border-radius: 0;
}
.model-preference .list-row + .list-row { border-top: 1px solid var(--w-color-border); }
.model-preference h3 { font-size: inherit; font-weight: var(--w-font-weight-semibold); }
</style>
