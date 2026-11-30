/* SettingsTrajectory：数据与轨迹设置节。
 * 轨迹开关在启动时由 internal/app 读取，故标注重启后生效。 */
<template>
  <section class="settings-section">
    <header class="settings-section-head">
      <h2 class="settings-section-title">数据与轨迹</h2>
      <p class="settings-section-desc">轨迹记录在下次启动时生效</p>
    </header>
    <div class="settings-section-body">
      <div class="list-rows">
        <div class="list-row">
          <div class="list-row-main">
            <div class="list-row-title">运行轨迹记录</div>
            <div class="list-row-sub">记录每次运行的完整事件流，便于回放与审计</div>
          </div>
          <n-switch v-model:value="trajectoryEnabled" />
        </div>
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { onMounted, ref, watch } from 'vue'
import { useMessage } from 'naive-ui'
import { ConfigService } from '@/api'

const message = useMessage()
const trajectoryEnabled = ref(true)
// 加载完成前不触发回写
const trajLoaded = ref(false)

async function loadTrajectory() {
  const v = await ConfigService.GetSetting('trajectory.enabled')
  trajectoryEnabled.value = v !== '0'
  trajLoaded.value = true
}

watch(trajectoryEnabled, async (v) => {
  if (!trajLoaded.value) return
  await ConfigService.SetSetting('trajectory.enabled', v ? '1' : '0')
  message.info('轨迹设置已保存，重启后生效')
})

onMounted(() => {
  void loadTrajectory()
})
</script>
