/* IMView：消息与远程控制设置节（设置弹窗内嵌）。原「渠道」分区标签已由弹窗左侧分类导航承担，
 * 内容平铺进 settings-section-body：渠道 list-row（平台图标 / 方向 / 状态 / 启停开关）
 * + 入站渠道的配对码与绑定关系区 + 添加渠道弹窗，逻辑与交互保持不变。
 * 字段按平台显隐：飞书 inbound 用 App ID + App Secret；outbound 用群机器人 Webhook。 */
<template>
  <section class="settings-section">
    <header class="settings-section-head">
      <div class="section-head-row">
        <h2 class="settings-section-title">飞书与企业微信</h2>
        <n-button type="primary" size="small" @click="openAdd">
          <template #icon><Icon name="plus" /></template>
          添加渠道
        </n-button>
      </div>
      <p class="settings-section-desc">用飞书远程控制 walle，或将任务结果推送到飞书群和企业微信群。</p>
    </header>

    <div class="settings-section-body">
      <p v-if="imStore.loading && !imStore.channels.length" class="loading-hint">正在加载渠道…</p>

      <EmptyState
        v-else-if="!imStore.channels.length"
        icon="radio"
        title="尚未添加消息渠道"
        description="飞书支持接收指令和推送结果，企业微信仅支持推送结果。"
      >
        <n-button type="primary" size="small" @click="openAdd">添加渠道</n-button>
      </EmptyState>

      <div v-else class="list-rows">
        <p class="settings-section-desc">密钥保存在系统安全存储中。停用渠道会停止收发消息，保留配置和密钥。</p>
        <div v-for="c in imStore.channels" :key="c.id" class="list-row channel-row">
          <span class="channel-icon" :class="{ off: !c.enabled }" :title="platformLabel(c.platform)">
            <Icon :name="platformIcon(c.platform)" />
          </span>

          <div class="list-row-main">
            <div class="channel-head">
              <span class="status-dot" :class="c.enabled ? 'on' : 'off'" :title="c.enabled ? '已启用' : '已停用'" />
              <span class="list-row-title channel-name" :title="c.name">{{ c.name }}</span>
              <n-tag size="small" :bordered="false" type="info">{{ platformLabel(c.platform) }}</n-tag>
              <n-tag
                size="small"
                :bordered="false"
                class="dir-tag"
                :type="c.direction === 'inbound' ? 'success' : 'warning'"
              >
                <Icon :name="c.direction === 'inbound' ? 'download' : 'send'" />
                {{ c.direction === 'inbound' ? '接收指令' : '推送结果' }}
              </n-tag>
            </div>

            <div class="list-row-sub channel-meta">
              <span v-if="c.direction === 'inbound'" class="meta-item" :title="c.appId">
                App ID：{{ c.appId || '—' }}
              </span>
              <span v-else class="meta-item" :title="c.webhookUrl">Webhook：{{ c.webhookUrl || '—' }}</span>
              <span class="meta-item" :class="{ 'meta-warn': !c.hasSecret }">
                {{ c.hasSecret ? '密钥已配置' : '未配置密钥' }}
              </span>
              <span class="meta-item">创建于 {{ c.createdAt }}</span>
            </div>

            <!-- 绑定关系区：仅入站渠道需要配对码把 IM 用户映射为受控设备 -->
            <div v-if="c.direction === 'inbound'" class="bind-block">
              <div class="bind-code-row">
                <span class="bind-label">配对码</span>
                <code class="bind-code">{{ c.bindCode || '—' }}</code>
                <n-button size="tiny" quaternary :loading="resetting === c.id" @click="resetCode(c)">重置</n-button>
                <span class="bind-hint">在飞书中向机器人发送配对码，完成绑定。</span>
              </div>
              <div class="bindings">
                <div class="bindings-head">
                  <span class="bind-label">已绑定设备（{{ (imStore.bindings[c.id] ?? []).length }}）</span>
                  <n-button size="tiny" quaternary @click="toggleBindings(c.id)">
                    {{ bindingsOpen[c.id] ? '收起' : '管理' }}
                  </n-button>
                </div>
                <div v-if="bindingsOpen[c.id]" class="bindings-list">
                  <p v-if="!(imStore.bindings[c.id] ?? []).length" class="bind-empty">还没有设备绑定。</p>
                  <div v-for="b in imStore.bindings[c.id] ?? []" :key="b.openId" class="binding-item">
                    <Icon name="server" class="b-icon" />
                    <span class="b-openid" :title="b.openId">{{ b.openId }}</span>
                    <span class="b-time">{{ b.boundAt }}</span>
                    <n-button size="tiny" quaternary type="error" @click="unbind(c.id, b.openId)">解绑</n-button>
                  </div>
                </div>
              </div>
            </div>
          </div>

          <div class="list-row-actions">
            <n-switch
              :value="c.enabled"
              size="small"
              @update:value="(v) => toggle(c, v)"
            />
            <n-button size="tiny" quaternary type="error" @click="remove(c)">
              <template #icon><Icon name="trash" /></template>
            </n-button>
          </div>
        </div>
      </div>
    </div>

    <!-- 添加渠道 -->
    <n-modal v-model:show="showAdd" preset="card" style="width: 560px" title="添加消息渠道">
      <n-form label-placement="left" label-width="80px">
        <n-form-item label="平台">
          <n-radio-group v-model:value="form.platform">
            <n-radio-button value="feishu">飞书</n-radio-button>
            <n-radio-button value="wecom">企业微信</n-radio-button>
          </n-radio-group>
        </n-form-item>
        <n-form-item label="用途">
          <n-radio-group v-model:value="form.direction">
            <n-radio-button value="inbound">接收指令</n-radio-button>
            <n-radio-button value="outbound">推送结果</n-radio-button>
          </n-radio-group>
          <span v-if="form.platform === 'wecom' && form.direction === 'inbound'" class="field-warn">
            企业微信仅支持推送结果，请选择「推送结果」。
          </span>
        </n-form-item>
        <n-form-item label="名称">
          <n-input v-model:value="form.name" placeholder="如：飞书手机端 / 值班群" />
        </n-form-item>
        <template v-if="form.direction === 'inbound'">
          <n-form-item label="App ID">
            <n-input v-model:value="form.appId" placeholder="cli_ 开头的飞书应用 ID" />
          </n-form-item>
          <n-form-item label="App Secret">
            <n-input
              v-model:value="form.secret"
              type="password"
              show-password-on="click"
              placeholder="飞书应用密钥，存入系统 Keychain"
            />
          </n-form-item>
        </template>
        <template v-else>
          <n-form-item label="Webhook">
            <n-input
              v-model:value="form.webhookUrl"
              :placeholder="form.platform === 'feishu' ? 'https://open.feishu.cn/open-apis/bot/v2/hook/...' : 'https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=...'"
            />
          </n-form-item>
          <n-form-item label="密钥">
            <n-input
              v-model:value="form.secret"
              type="password"
              show-password-on="click"
              placeholder="可选（飞书签名校验用），存入系统 Keychain"
            />
          </n-form-item>
        </template>
        <n-form-item label="启用">
          <n-switch v-model:value="form.enabled" />
        </n-form-item>
      </n-form>
      <template #footer>
        <div class="modal-footer">
          <n-button size="small" @click="showAdd = false">取消</n-button>
          <n-button size="small" type="primary" :loading="saving" :disabled="!canSave" @click="add">添加</n-button>
        </div>
      </template>
    </n-modal>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useMessage } from 'naive-ui'
import { useIMStore, type IMChannel } from '@/stores/im'
import EmptyState from '@/components/EmptyState.vue'
import Icon from '@/components/Icon.vue'

const message = useMessage()
const imStore = useIMStore()

const showAdd = ref(false)
const saving = ref(false)
const resetting = ref('')
const bindingsOpen = reactive<Record<string, boolean>>({})

const form = reactive({
  platform: 'feishu',
  direction: 'inbound',
  name: '',
  appId: '',
  webhookUrl: '',
  secret: '',
  enabled: true,
})

// 企微仅 outbound：切到企微时自动纠正方向
watch(
  () => form.platform,
  (p) => {
    if (p === 'wecom' && form.direction === 'inbound') form.direction = 'outbound'
  },
)

const canSave = computed(() => {
  if (!form.name.trim()) return false
  if (form.platform === 'wecom' && form.direction === 'inbound') return false
  if (form.direction === 'inbound' && !form.appId.trim()) return false
  if (form.direction === 'outbound' && !form.webhookUrl.trim()) return false
  return true
})

function platformLabel(platform: string) {
  return platform === 'feishu' ? '飞书' : platform === 'wecom' ? '企业微信' : platform
}

// 渠道图标按平台取：飞书取对话气泡，企业微信取企业服务端
function platformIcon(platform: string) {
  return platform === 'wecom' ? 'server' : 'chat'
}

async function toggle(c: IMChannel, enabled: boolean) {
  try {
    await imStore.setEnabled(c.id, enabled)
  } catch (e: any) {
    message.error(`操作失败：${e?.message ?? e}`)
    await imStore.load()
  }
}

async function remove(c: IMChannel) {
  if (!window.confirm(`删除渠道「${c.name}」？删除后将停止收发消息，解除设备绑定并清除密钥。`)) return
  try {
    await imStore.remove(c.id)
  } catch (e: any) {
    message.error(`删除失败：${e?.message ?? e}`)
  }
}

async function resetCode(c: IMChannel) {
  resetting.value = c.id
  try {
    const code = await imStore.resetBindCode(c.id)
    message.success(`新配对码：${code}`)
  } catch (e: any) {
    message.error(`重置失败：${e?.message ?? e}`)
  } finally {
    resetting.value = ''
  }
}

async function toggleBindings(channelId: string) {
  const next = !bindingsOpen[channelId]
  bindingsOpen[channelId] = next
  if (next && !imStore.bindings[channelId]) {
    try {
      await imStore.loadBindings(channelId)
    } catch (e: any) {
      message.error(`加载绑定失败：${e?.message ?? e}`)
    }
  }
}

async function unbind(channelId: string, openId: string) {
  if (!window.confirm(`解绑设备 ${openId}？`)) return
  try {
    await imStore.unbind(channelId, openId)
  } catch (e: any) {
    message.error(`解绑失败：${e?.message ?? e}`)
  }
}

function openAdd() {
  form.platform = 'feishu'
  form.direction = 'inbound'
  form.name = ''
  form.appId = ''
  form.webhookUrl = ''
  form.secret = ''
  form.enabled = true
  showAdd.value = true
}

async function add() {
  if (!canSave.value) return
  saving.value = true
  try {
    await imStore.save({ ...form })
    showAdd.value = false
    message.success('渠道已添加')
  } catch (e: any) {
    message.error(`添加失败：${e?.message ?? e}`)
  } finally {
    saving.value = false
  }
}

onMounted(() => imStore.load())
</script>

<style scoped>
/* 标题行：标题居左，添加渠道按钮居右 */
.section-head-row { display: flex; align-items: center; justify-content: space-between; gap: var(--w-space-3); }

/* 渠道行：list-row 顶栏对齐，绑定关系区展开后右侧操作仍贴顶 */
.channel-row { align-items: flex-start; }
.channel-icon {
  width: 32px; height: 32px; border-radius: var(--w-radius-sm);
  background: var(--w-color-primary-soft); color: var(--w-color-primary);
  display: grid; place-items: center; font-size: 16px; flex-shrink: 0;
}
.channel-icon.off { background: var(--w-color-surface-2); color: var(--w-color-text-3); }

.channel-head { display: flex; align-items: center; gap: var(--w-space-2); min-width: 0; }
.channel-name { font-weight: 600; }
.status-dot { width: 8px; height: 8px; border-radius: 50%; flex-shrink: 0; }
.status-dot.on { background: var(--w-color-success); }
.status-dot.off { background: var(--w-color-text-3); }
.dir-tag .w-icon { font-size: 12px; }

.channel-meta { display: flex; flex-wrap: wrap; gap: var(--w-space-4); }
.meta-item { font-family: var(--w-font-mono); color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.meta-warn { color: var(--w-color-warning-text); }

.loading-hint { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); padding: var(--w-space-4); }

/* ---- 绑定关系区（仅入站）：配对码 + 设备列表，与渠道主信息分层 ---- */
.bind-block {
  margin-top: var(--w-space-3); padding-top: var(--w-space-3);
  border-top: 1px solid var(--w-color-border);
  display: flex; flex-direction: column; gap: var(--w-space-2);
}
.bind-label {
  font-size: var(--w-font-size-sm); font-weight: var(--w-font-weight-semibold); letter-spacing: 0.06em;
  color: var(--w-color-text-3); text-transform: uppercase; flex-shrink: 0;
}
.bind-code-row { display: flex; align-items: center; gap: var(--w-space-2); flex-wrap: wrap; }
.bind-code {
  font-family: var(--w-font-mono); font-size: var(--w-font-size-lg); font-weight: 600;
  letter-spacing: 0.15em; color: var(--w-color-primary);
  background: var(--w-color-primary-soft); padding: 2px var(--w-space-3);
  border-radius: var(--w-radius-sm);
}
.bind-hint { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }
.bindings { display: flex; flex-direction: column; gap: var(--w-space-1); }
.bindings-head { display: flex; align-items: center; gap: var(--w-space-2); }
.bindings-list { display: flex; flex-direction: column; margin-top: var(--w-space-1); }
.binding-item {
  display: flex; align-items: center; gap: var(--w-space-2);
  padding: var(--w-space-1) 0; border-bottom: 1px solid var(--w-color-border);
}
.binding-item:last-child { border-bottom: none; }
.b-icon { font-size: 14px; color: var(--w-color-text-3); flex-shrink: 0; }
.b-openid { font-family: var(--w-font-mono); font-size: var(--w-font-size-sm); flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.b-time { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); flex-shrink: 0; }
.bind-empty { color: var(--w-color-text-3); font-size: var(--w-font-size-sm); }

.field-warn { color: var(--w-color-warning-text); font-size: var(--w-font-size-sm); margin-left: var(--w-space-2); }
.modal-footer { display: flex; justify-content: flex-end; gap: var(--w-space-2); }
</style>
