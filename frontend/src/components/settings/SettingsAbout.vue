<template>
  <section class="settings-section about-section">
    <header class="settings-section-head">
      <h2 class="settings-section-title">关于 walle</h2>
    </header>
    <div class="about-product">
      <WalleLogo interactive />
      <h3 class="about-name">walle</h3>
      <p class="about-version">当前版本 {{ appVersion }}</p>
      <p class="about-description">{{ appDescription }}</p>
      <n-button text type="primary" :title="helpRepositoryUrl" @click="openProject">
        项目主页
        <Icon class="about-external" name="external" />
      </n-button>
    </div>
  </section>
</template>

<script setup lang="ts">
import { useMessage } from 'naive-ui'
import { Browser } from '@/api'
import { appDescription, appVersion, helpRepositoryUrl } from '@/composables/useHelpMenu'
import Icon from '../Icon.vue'
import WalleLogo from '../WalleLogo.vue'

const message = useMessage()

async function openProject() {
  try {
    await Browser.OpenURL(helpRepositoryUrl)
  } catch {
    message.error('无法打开项目主页，请检查默认浏览器设置。')
  }
}
</script>

<style scoped>
.about-section { min-height: 100%; }
.about-product {
  --w-logo-size: 84px;
  display: flex;
  flex-direction: column;
  align-items: center;
  margin: auto 0;
  padding-bottom: var(--w-space-8);
  text-align: center;
}
.about-name {
  margin-top: var(--w-space-3);
  color: var(--w-color-text);
  font-size: 24px;
  font-weight: var(--w-font-weight-semibold);
}
.about-version {
  margin-top: var(--w-space-1);
  color: var(--w-color-text-3);
  font-size: var(--w-font-size-sm);
  font-variant-numeric: tabular-nums;
  user-select: text;
}
.about-description { margin: var(--w-space-6) 0 var(--w-space-4); color: var(--w-color-text-2); }
.about-external { margin-left: var(--w-space-1); }
</style>
