/* SettingsBehavior：Agent 行为设置节（上下文压缩 + 故障转移）。
 * 键名与 internal/agent/context_compress.go、failover.go 的读取方一致；
 * 空值写 ""，读取方解析失败即回落缺省（等价"自动"）。 */
<template>
  <section class="settings-section">
    <header class="settings-section-head">
      <h2 class="settings-section-title">Agent 行为</h2>
      <p class="settings-section-desc">上下文压缩与故障转移，保存后对新对话生效</p>
    </header>
    <div class="settings-section-body">
      <div class="list-rows">
        <div class="list-row">
          <div class="list-row-main">
            <div class="list-row-title">上下文压缩</div>
            <div class="list-row-sub">长任务先精简较早的工具结果，必要时摘要历史对话</div>
          </div>
          <n-switch v-model:value="compressEnabled" />
        </div>
        <div v-if="compressEnabled" class="list-row">
          <div class="list-row-main">
            <div class="list-row-title">保留最近轮数</div>
            <div class="list-row-sub">压缩时保留的原始对话轮数，缺省 4</div>
          </div>
          <n-input-number v-model:value="keepTurns" size="small" :min="1" :max="20" style="width: 110px" />
        </div>
        <div v-if="compressEnabled" class="list-row">
          <div class="list-row-main">
            <div class="list-row-title">估算 token 上限</div>
            <div class="list-row-sub">留空按模型上下文窗口 80% 自动估算</div>
          </div>
          <n-input-number v-model:value="maxTokens" size="small" :min="1000" :step="1000" placeholder="自动" style="width: 140px" />
        </div>
        <div v-if="compressEnabled" class="list-row">
          <div class="list-row-main">
            <div class="list-row-title">摘要模型</div>
            <div class="list-row-sub">默认使用当前模型。目标与计划始终使用已选定的模型</div>
          </div>
          <n-select v-model:value="summarizeModel" :options="modelOptions" size="small" clearable placeholder="默认（第一个可用）" style="width: 220px" />
        </div>
        <div class="list-row">
          <div class="list-row-main">
            <div class="list-row-title">故障转移</div>
            <div class="list-row-sub">模型调用失败时按链路自动切换备用模型</div>
          </div>
          <n-switch v-model:value="failoverEnabled" />
        </div>
        <div v-if="failoverEnabled" class="list-row">
          <div class="list-row-main">
            <div class="list-row-title">转移链路</div>
            <div class="list-row-sub">按选择顺序依次尝试，可多选</div>
          </div>
          <n-select v-model:value="failoverChain" multiple :options="modelOptions" size="small" placeholder="选择备用模型" style="width: 260px" />
        </div>
        <div v-if="failoverEnabled" class="list-row">
          <div class="list-row-main">
            <div class="list-row-title">最大转移次数</div>
            <div class="list-row-sub">留空 = 链路长度 - 1</div>
          </div>
          <n-input-number v-model:value="failoverRetries" size="small" :min="0" :max="10" placeholder="自动" style="width: 140px" />
        </div>
      </div>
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
const summarizeModel = ref('')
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
  summarizeModel.value = sm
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
    ConfigService.SetSetting('context.summarizeModel', summarizeModel.value),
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
