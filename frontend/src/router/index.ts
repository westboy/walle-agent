/* 路由表：单布局（MainLayout）+ 对话 / 任务中心两个页面。
 * 技能/插件/MCP/知识库/用量/IM/设置已收纳进设置弹窗（SettingsDialog），不再占路由。
 * 使用 hash 模式，适配 Wails 本地资源加载。 */
import { createRouter, createWebHashHistory } from 'vue-router'
import MainLayout from '@/layouts/MainLayout.vue'

const router = createRouter({
  history: createWebHashHistory(),
  routes: [
    {
      path: '/',
      component: MainLayout,
      children: [
        { path: '', name: 'chat', component: () => import('@/views/ChatView.vue') },
        { path: 'tasks', name: 'tasks', component: () => import('@/views/TasksView.vue') },
      ],
    },
  ],
})

export default router
