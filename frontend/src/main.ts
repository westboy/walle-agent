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

const app = createApp(App)
app.use(createPinia())
app.use(router)
app.use(NaiveUI)
app.mount('#app')
installMemoryDiagnostics()
