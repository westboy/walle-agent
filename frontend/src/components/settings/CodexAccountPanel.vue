<template>
  <section class="codex-accounts" aria-labelledby="codex-account-title">
    <header class="account-header">
      <div>
        <div class="account-title-row">
          <h3 id="codex-account-title">Codex 账户</h3>
          <n-tag size="small" :bordered="false" type="warning">实验性</n-tag>
        </div>
        <p class="account-desc">使用 ChatGPT 订阅额度，无需 API Key。</p>
      </div>
      <n-button v-if="!login" size="small" type="primary" :loading="starting !== null" @click="startLogin()">
        {{ accounts.length ? '登录其他账户' : '登录 ChatGPT' }}
      </n-button>
    </header>

    <p v-if="error" class="account-error" role="alert">{{ error }}</p>
    <p v-if="notice" class="account-notice" role="status">{{ notice }}</p>

    <div v-if="login" class="login-panel">
      <div>
        <strong>{{ loginStatusLabel(login.status) }}</strong>
        <p v-if="login.message" class="account-desc">{{ login.message }}</p>
      </div>
      <div class="account-actions">
        <n-button v-if="login.authUrl" size="tiny" @click="openAuthURL">打开浏览器</n-button>
        <n-button v-if="login.authUrl" size="tiny" @click="copyAuthURL">复制链接</n-button>
        <n-button v-if="isLoginActive(login.status)" size="tiny" quaternary @click="cancelLogin">取消</n-button>
      </div>
      <n-input v-if="login.authUrl" class="auth-url" :value="login.authUrl" readonly size="small" aria-label="授权链接" />
    </div>

    <div v-for="account in accounts" :key="account.id" class="account-row">
      <div class="account-main">
        <div class="account-title-row">
          <strong class="account-name">{{ account.accountLabel || account.name }}</strong>
          <n-tag size="small" :bordered="false" :type="account.authStatus === 'ready' ? 'success' : 'warning'">
            {{ authStatusLabel(account.authStatus) }}
          </n-tag>
          <n-tag v-if="account.planType" size="small" :bordered="false">{{ planLabel(account.planType) }}</n-tag>
        </div>
        <p class="account-desc">{{ account.models.length }} 个模型<span v-if="account.authExpiresAt"> · 有效期至 {{ formatExpiry(account.authExpiresAt) }}</span></p>
      </div>
      <div class="account-actions">
        <n-button size="tiny" :loading="refreshing === account.id" @click="refreshModels(account)">刷新模型</n-button>
        <n-button size="tiny" :loading="starting === account.id" @click="startLogin(account.id)">重新登录</n-button>
        <n-button size="tiny" type="error" quaternary :loading="revoking === account.id" @click="logout(account)">退出登录</n-button>
        <n-button size="tiny" type="error" quaternary :loading="deleting === account.id" @click="removeAccount(account)">删除记录</n-button>
      </div>
    </div>

    <div v-if="!accounts.length && !login" class="account-empty">
      <p>登录后管理账号和模型。非官方客户端，协议可能变化。</p>
    </div>
  </section>
</template>

<script setup lang="ts">
import { onBeforeUnmount, ref } from 'vue'
import { ProviderAuthService, ConfigService, type CodexLoginDTO, type ProviderDTO } from '@/api'
import { cleanUserFacingError as errorMessage } from '@/composables/taskPresentation'

defineProps<{ accounts: ProviderDTO[] }>()
const emit = defineEmits<{ changed: [] }>()

const starting = ref<string | null>(null)
const refreshing = ref('')
const revoking = ref('')
const deleting = ref('')
const login = ref<CodexLoginDTO | null>(null)
const error = ref('')
const notice = ref('')
let pollTimer: ReturnType<typeof setInterval> | null = null
let mounted = true
let polling = false

function isLoginActive(status: string) {
  return ['authenticating', 'exchanging_token', 'syncing_models'].includes(status)
}

function loginStatusLabel(status: string) {
  switch (status) {
    case 'authenticating': return '等待浏览器授权'
    case 'exchanging_token': return '正在交换授权'
    case 'syncing_models': return '正在同步模型'
    case 'ready': return '登录成功'
    case 'failed': return '登录失败'
    case 'cancelled': return '登录已取消'
    default: return '正在登录'
  }
}

function authStatusLabel(status?: string) {
  switch (status) {
    case 'ready': return '已登录'
    case 'pending': return '待登录'
    case 'catalog_required': return '模型列表待同步'
    case 'reauth_required': return '需要重新授权'
    case 'revoking': return '正在退出'
    case 'logged_out': return '未登录'
    case 'revoked': return '已退出'
    default: return status || '未知状态'
  }
}

function planLabel(plan: string) {
  switch (plan.toLowerCase()) {
    case 'plus': return 'Plus'
    case 'pro': return 'Pro'
    case 'team': return 'Team'
    case 'enterprise': return 'Enterprise'
    case 'free': return 'Free'
    default: return plan
  }
}

function formatExpiry(value: string) {
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString()
}

function stopPolling() {
  if (pollTimer !== null) {
    clearInterval(pollTimer)
    pollTimer = null
  }
}

async function pollLogin() {
  if (!login.value || polling) return
  const attemptID = login.value.attemptId
  polling = true
  try {
    const current = await ProviderAuthService.GetCodexLogin(attemptID)
    if (!mounted || login.value?.attemptId !== attemptID || !current) return
    login.value = current
    if (current.status === 'ready') {
      stopPolling()
      login.value = null
      notice.value = '登录成功，模型已同步。'
      emit('changed')
      return
    }
    if (current.status === 'failed' || current.status === 'cancelled') {
      stopPolling()
      login.value = null
      error.value = errorMessage(current.message, '登录未完成，请重试。')
      emit('changed')
    }
  } catch {
    // 后台状态读取失败不替换用户操作提示，也不终止轮询，下一次继续收读登录终态。
  } finally {
    polling = false
  }
}

async function startLogin(providerID = '') {
  if (starting.value !== null) return
  starting.value = providerID
  error.value = ''
  notice.value = ''
  stopPolling()
  try {
    const current = await ProviderAuthService.BeginCodexLogin(providerID)
    if (!current) throw new Error('登录服务未返回登录状态')
    if (!mounted) {
      await ProviderAuthService.CancelCodexLogin(current.attemptId)
      return
    }
    login.value = current
    if (isLoginActive(current.status)) {
      pollTimer = setInterval(() => void pollLogin(), 500)
      void pollLogin()
    }
  } catch (cause) {
    error.value = errorMessage(cause, '无法开始 Codex 登录，请稍后重试。')
  } finally {
    starting.value = null
  }
}

async function cancelLogin() {
  const attemptID = login.value?.attemptId
  stopPolling()
  login.value = null
  if (!attemptID) return
  try {
    await ProviderAuthService.CancelCodexLogin(attemptID)
    emit('changed')
  } catch (cause) {
    error.value = errorMessage(cause, '取消失败，请稍后重试。')
  }
}

function openAuthURL() {
  if (!login.value?.authUrl) return
  window.open(login.value.authUrl, '_blank', 'noopener,noreferrer')
}

async function copyAuthURL() {
  if (!login.value?.authUrl) return
  try {
    await navigator.clipboard.writeText(login.value.authUrl)
    notice.value = '授权链接已复制。'
  } catch {
    error.value = '复制失败，请在上方输入框中手动复制链接。'
  }
}

async function refreshModels(account: ProviderDTO) {
  if (refreshing.value) return
  refreshing.value = account.id
  error.value = ''
  notice.value = ''
  try {
    await ProviderAuthService.RefreshCodexModels(account.id)
    notice.value = '模型列表已更新。'
    emit('changed')
  } catch (cause) {
    error.value = errorMessage(cause, '模型列表同步失败，请稍后重试。')
  } finally {
    refreshing.value = ''
  }
}

async function logout(account: ProviderDTO) {
  if (!window.confirm(`退出 Codex 账户「${account.accountLabel || account.name}」？本地凭据会被删除。`)) return
  revoking.value = account.id
  error.value = ''
  notice.value = ''
  try {
    await ProviderAuthService.RevokeCodexLogin(account.id)
    notice.value = '已退出 Codex 账户。'
    emit('changed')
  } catch (cause) {
    error.value = errorMessage(cause, '退出登录失败，请稍后重试。')
  } finally {
    revoking.value = ''
  }
}

async function removeAccount(account: ProviderDTO) {
  if (!window.confirm(`删除 Codex 账户记录「${account.accountLabel || account.name}」？登录凭据会同时移除。`)) return
  deleting.value = account.id
  error.value = ''
  notice.value = ''
  try {
    await ConfigService.DeleteProvider(account.id)
    notice.value = 'Codex 账户记录已删除。'
    emit('changed')
  } catch (cause) {
    error.value = errorMessage(cause, '删除账户记录失败，请稍后重试。')
  } finally {
    deleting.value = ''
  }
}

onBeforeUnmount(() => {
  mounted = false
  stopPolling()
  const attemptID = login.value?.attemptId
  if (attemptID && login.value && isLoginActive(login.value.status)) {
    void ProviderAuthService.CancelCodexLogin(attemptID).catch(() => undefined)
  }
})
</script>

<style scoped>
.codex-accounts { display: grid; gap: var(--w-space-3); border: 1px solid var(--w-color-border); border-radius: var(--w-radius-md); padding: var(--w-space-4); background: var(--w-color-surface); }
.account-header, .account-row, .login-panel { display: flex; align-items: flex-start; justify-content: space-between; gap: var(--w-space-3); flex-wrap: wrap; }
.account-header > div:first-child, .account-main { min-width: 0; flex: 1 1 260px; }
.account-title-row { display: flex; align-items: center; gap: var(--w-space-2); flex-wrap: wrap; }
.account-title-row h3 { margin: 0; font-size: var(--w-font-size-md); }
.account-name { overflow-wrap: anywhere; }
.account-desc { margin: var(--w-space-1) 0 0; color: var(--w-color-text-2); font-size: var(--w-font-size-sm); }
.account-actions { display: flex; align-items: center; gap: var(--w-space-1); flex-wrap: wrap; }
.account-empty { color: var(--w-color-text-2); font-size: var(--w-font-size-sm); background: var(--w-color-surface-2); border-radius: var(--w-radius-sm); padding: var(--w-space-3); }
.account-error { margin: 0; color: var(--w-color-danger-text); font-size: var(--w-font-size-sm); }
.account-notice { margin: 0; color: var(--w-color-success-text); font-size: var(--w-font-size-sm); }
.login-panel { border-top: 1px solid var(--w-color-border); padding-top: var(--w-space-3); }
.auth-url { flex-basis: 100%; }
</style>
