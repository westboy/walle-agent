/* useSettingsDialog：设置弹窗的模块级共享状态。
 * 侧栏齿轮、空态引导等处均可 open(category) 唤起；弹窗挂在 App.vue 根下，
 * 保证任何路由/页面都能打开（与 useTheme 同一模式）。 */
import { ref } from 'vue'

// 设置导航和命令面板共享显示顺序与名称，保留各处直接跳转使用的分类键。
export const settingsGroups = [
  {
    label: '应用',
    items: [
      { key: 'general', label: '通用', icon: 'gear', keywords: '主题与字号 外观与对话 浅色 暗色 对话字号 执行过程 折叠 对话标题' },
      { key: 'companion', label: '桌面伙伴', icon: 'sun', keywords: '小瓦 卡通伙伴 悬浮窗 透明窗口 伙伴大小 缩放 静音 休息 安静时段 任务状态 安抚' },
      { key: 'storage', label: '附件存储', icon: 'database', keywords: '附件 目录 本地存储 S3 云存储 文件' },
      { key: 'trajectory', label: '日志与诊断', icon: 'activity', keywords: '运行记录与日志 数据与诊断 排查 日志目录' },
    ],
  },
  {
    label: '模型',
    items: [
      { key: 'provider', label: '模型供应商', icon: 'server', keywords: '模型与密钥 账号 API 密钥 API Key 接口地址' },
      { key: 'behavior', label: '模型偏好', icon: 'sliders', keywords: '备用模型 故障转移 自动切换' },
      { key: 'usage', label: '用量与费用', icon: 'chart', keywords: 'Token 消耗 统计 用量报表' },
    ],
  },
  {
    label: '智能体',
    items: [
      { key: 'presets', label: '能力预设', icon: 'layers', keywords: '当前对话 能力预设 预设' },
      { key: 'session', label: '会话设置', icon: 'chat', keywords: '自动压缩长对话 对话压缩 上下文压缩 保留原文 轮数 摘要模型 Token 智能体行为' },
      { key: 'memory', label: '跨对话记忆', icon: 'brain', keywords: '个人偏好 长期记忆' },
      { key: 'knowledge', label: '知识库', icon: 'book', keywords: '导入文件 PDF 嵌入模型 检索' },
    ],
  },
  {
    label: '扩展',
    items: [
      { key: 'skills', label: '技能', icon: 'zap', keywords: 'Skills 操作指南' },
      { key: 'plugins', label: '插件', icon: 'package', keywords: 'Plugins 脚本' },
      { key: 'mcp', label: '外部工具（MCP）', icon: 'plug', keywords: 'MCP 服务器' },
    ],
  },
  {
    label: '连接',
    items: [{ key: 'im', label: '外部连接', icon: 'radio', keywords: '飞书与企业微信 企微 消息与远程控制 推送 通知 群机器人' }],
  },
] as const

export const aboutEntry = { key: 'about', label: '关于 walle', icon: 'info', keywords: '当前版本 项目主页' } as const

export const settingsEntries = [
  ...settingsGroups.flatMap(group => group.items.map(item => ({ ...item, group: group.label }))),
  { ...aboutEntry, group: '' },
]

export type SettingsCategory = (typeof settingsEntries)[number]['key']

const visible = ref(false)
const category = ref<SettingsCategory>('general')

function open(cat: SettingsCategory = 'general') {
  category.value = cat
  visible.value = true
}

function close() {
  visible.value = false
}

export function useSettingsDialog() {
  return { visible, category, open, close }
}
