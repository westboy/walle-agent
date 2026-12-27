<template>
  <section class="settings-section">
    <header class="settings-section-head">
      <h2 class="settings-section-title">日志与诊断</h2>
      <p class="settings-section-desc">查看本机日志以排查问题。执行详情默认保存在本地，明确凭据会自动脱敏。</p>
    </header>
    <div class="settings-section-body">
      <div class="list-rows">
        <div class="list-row log-level-row">
          <div class="list-row-main">
            <div id="log-level-label" class="list-row-title">应用日志级别</div>
            <div id="log-level-info" class="list-row-sub">默认 DEBUG，即时生效，仅限本次运行。可降低级别减少日志量。</div>
            <div v-if="error" class="level-error" role="alert">{{ error }}</div>
          </div>
          <n-button v-if="!level && error" size="small" @click="load">重试</n-button>
          <n-select
            v-else class="level-select" size="small" aria-labelledby="log-level-label"
            aria-describedby="log-level-info" placeholder="读取中…" :options="levelOptions"
            :value="level" :loading="busy" :disabled="busy || !level" @update:value="change"
          />
        </div>
        <div class="list-row">
          <div class="list-row-main">
            <div class="list-row-title">日志文件</div>
            <div class="list-row-sub">使用诊断编号在 walle.log 或历史归档中查找记录。</div>
          </div>
          <n-button size="small" secondary :loading="openingLogs" @click="openLogDirectory">打开日志目录</n-button>
        </div>
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useMessage } from 'naive-ui'
import { TrajectoryService } from '@/api'
import { useSessionLogLevel } from '@/composables/useSessionLogLevel'

const message = useMessage()
const openingLogs = ref(false)

async function openLogDirectory() {
  openingLogs.value = true
  try {
    await TrajectoryService.OpenLogDirectory()
  } catch {
    message.error('无法打开日志目录，请确认目录存在且可访问。')
  } finally {
    openingLogs.value = false
  }
}

const { level, busy, error, load, change } = useSessionLogLevel()
const levelOptions = [
  { label: 'DEBUG · 调试', value: 'debug' },
  { label: 'INFO · 信息', value: 'info' },
  { label: 'WARN · 警告', value: 'warn' },
  { label: 'ERROR · 错误', value: 'error' },
]

onMounted(load)
</script>

<style scoped>
.log-level-row { flex-wrap: wrap; }
.log-level-row .list-row-main { flex-basis: 200px; }
.level-select { width: 148px; }
.level-error { color: var(--w-color-danger-text); font-size: var(--w-font-size-sm); }
</style>
