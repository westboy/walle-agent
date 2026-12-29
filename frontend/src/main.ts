/* 应用入口：创建 Vue 实例，挂载 Pinia / Router / Naive UI / UnoCSS 与主题令牌。 */
import { createApp } from 'vue'
import { createPinia } from 'pinia'
import NaiveUI from 'naive-ui'
import App from './App.vue'
import router from './router'
import { installMemoryDiagnostics } from './composables/memoryDiagnostics'
import 'uno.css'
import './theme/tokens.css'
import './style.css'

// 在 Vue 挂载前标记窗口类型，避免伙伴窗口首帧先绘制主窗口底色。
document.documentElement.dataset.window = window.location.hash.startsWith('#/companion') ? 'companion' : 'main'

const app = createApp(App)
app.use(createPinia())
app.use(router)
app.use(NaiveUI)
app.mount('#app')
installMemoryDiagnostics()
