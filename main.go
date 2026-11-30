/* walle GUI 入口（Wails 应用装配入口）。
 * 完整装配已抽取至 internal/app（启动顺序为工程契约 §7.2 固定流程），
 * 本文件保持唯一 GUI 入口职责：内嵌前端资产 → 装配 → Run。
 * CLI 形态（serve/run/update）见 cmd/walle。 */
package main

import (
	"embed"
	"log"

	"walle-agent/internal/app"
)

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	walleApp, err := app.New(app.Options{Assets: assets})
	if err != nil {
		log.Fatalf("[walle] init app: %v", err)
	}
	defer walleApp.Close()

	if err := walleApp.Run(); err != nil {
		log.Fatal(err)
	}
}
