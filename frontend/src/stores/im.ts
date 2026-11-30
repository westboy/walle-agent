/* IM 远程控制 Store：渠道 CRUD / 启停 / 配对码重置 / 绑定列表与解绑。
 * 平台与方向取值（feishu/wecom、inbound/outbound）由后端 storage 常量强校验，
 * 前端表单按平台动态显隐字段：inbound 仅飞书（App ID + App Secret），
 * outbound 为群机器人 Webhook（企微仅 outbound）。 */
import { defineStore } from 'pinia'
import { ref } from 'vue'
import { IMService } from '@/api'

/** 渠道（与 IMService.ListChannels 返回元素同构，经 @/api 推导）。 */
export type IMChannel = Awaited<ReturnType<typeof IMService.ListChannels>>[number]
/** 渠道绑定（与 IMService.ListBindings 返回元素同构）。 */
export type IMBinding = Awaited<ReturnType<typeof IMService.ListBindings>>[number]

export const useIMStore = defineStore('im', () => {
  const channels = ref<IMChannel[]>([])
  const bindings = ref<Record<string, IMBinding[]>>({})
  const loading = ref(false)

  async function load() {
    loading.value = true
    try {
      channels.value = await IMService.ListChannels()
    } finally {
      loading.value = false
    }
  }

  async function save(input: {
    id?: string
    platform: string
    name: string
    direction: string
    appId: string
    webhookUrl: string
    secret: string
    enabled: boolean
  }) {
    await IMService.SaveChannel({
      id: input.id ?? '',
      platform: input.platform,
      name: input.name,
      direction: input.direction,
      appId: input.appId,
      webhookUrl: input.webhookUrl,
      secret: input.secret,
      enabled: input.enabled,
    })
    await load()
  }

  async function remove(id: string) {
    await IMService.DeleteChannel(id)
    delete bindings.value[id]
    await load()
  }

  async function setEnabled(id: string, enabled: boolean) {
    await IMService.SetChannelEnabled(id, enabled)
    await load()
  }

  /** 重置 inbound 配对码，返回新码（调用方展示给用户）。 */
  async function resetBindCode(id: string) {
    const code = await IMService.ResetBindCode(id)
    await load()
    return code
  }

  async function loadBindings(channelId: string) {
    bindings.value[channelId] = await IMService.ListBindings(channelId)
  }

  async function unbind(channelId: string, openId: string) {
    await IMService.Unbind(channelId, openId)
    await loadBindings(channelId)
  }

  return { channels, bindings, loading, load, save, remove, setEnabled, resetBindCode, loadBindings, unbind }
})
