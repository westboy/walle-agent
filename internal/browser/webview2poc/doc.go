// Package webview2poc 承载 walle 的 WebView2 多标签原生核心，负责共享 Environment、独立 Controller、安全导航与只读页面能力。
// 窗口表面和 Wails 服务编排由应用层负责；包内实现不开放远程调试端口，也不注入 Wails 宿主绑定。
package webview2poc
