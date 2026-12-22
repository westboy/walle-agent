<template>
  <section class="settings-section">
    <header class="settings-section-head">
      <h2 class="settings-section-title">日志与诊断</h2>
      <p class="settings-section-desc">记录任务执行过程，查看日志以排查问题。</p>
    </header>
    <div class="settings-section-body">
      <div class="list-rows">
        <div class="list-row">
          <div class="list-row-main">
            <div class="list-row-title" id="trajectory-label">运行轨迹记录</div>
            <div class="list-row-sub">开启后可回放执行步骤。更改后重启 walle 生效。</div>
          </div>
          <n-button v-if="trajectoryFailed" size="small" @click="loadTrajectory">重试</n-button>
          <n-switch
            v-else :value="trajectoryEnabled" aria-labelledby="trajectory-label"
            :loading="trajectoryBusy" @update:value="saveTrajectory"
          />
        </div>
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
import { ConfigService, TrajectoryService } from '@/api'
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

const trajectoryEnabled = ref(true)
const trajectoryBusy = ref(false)
const trajectoryFailed = ref(false)

async function loadTrajectory() {
  trajectoryBusy.value = true
  trajectoryFailed.value = false
  try {
    trajectoryEnabled.value = (await ConfigService.GetSetting('trajectory.enabled')) !== '0'
  } catch {
    trajectoryFailed.value = true
    message.error('读取轨迹设置失败')
  } finally {
    trajectoryBusy.value = false
  }
}

async function saveTrajectory(enabled: boolean) {
  trajectoryBusy.value = true
  try {
    await ConfigService.SetSetting('trajectory.enabled', enabled ? '1' : '0')
    trajectoryEnabled.value = enabled
    message.info('轨迹设置已保存，重启后生效')
  } catch {
    message.error('保存轨迹设置失败')
  } finally {
    trajectoryBusy.value = false
  }
}

onMounted(loadTrajectory)
onMounted(load)
</script>

<style scoped>
.log-level-row { flex-wrap: wrap; }
.log-level-row .list-row-main { flex-basis: 200px; }
.level-select { width: 148px; }
.level-error { color: var(--w-color-danger-text); font-size: var(--w-font-size-sm); }
</style>
