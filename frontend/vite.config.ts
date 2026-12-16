import { readFileSync } from 'node:fs'
import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import UnoCSS from 'unocss/vite'

// Wails 顶层 version 是配置格式，桌面应用版本只取 info 下的字段。
const config = readFileSync(new URL('../build/config.yml', import.meta.url), 'utf8')
const info = config.split(/^info:\s*$/m)[1]?.split(/^\S/m)[0]
const appVersion = info?.match(/^[ \t]+version:[ \t]*["']?([\w.+-]+)/m)?.[1]
if (!appVersion) throw new Error('未找到 build/config.yml 中的 info.version')

export default defineConfig({
  define: { 'import.meta.env.WALLE_APP_VERSION': JSON.stringify(appVersion) },
  plugins: [vue(), UnoCSS()],
  server: {
    host: '127.0.0.1',
    port: Number(process.env.WAILS_VITE_PORT ?? 9245),
    strictPort: true,
  },
  resolve: {
    alias: { '@': '/src' },
  },
})
