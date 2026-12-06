/* walle GUI 入口（Wails 应用装配入口）。
 * 完整装配已抽取至 internal/app（启动顺序为工程契约 §7.2 固定流程），
 * 本文件保持唯一 GUI 入口职责：内嵌前端资产 → 装配 → Run。
 * CLI 形态（serve/run/update）见 cmd/walle。 */
package main

import (
	"context"
	"embed"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"walle-agent/internal/app"
)

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		app.PresentStartupError(err)
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	walleApp, err := app.New(app.Options{Assets: assets})
	if err != nil {
		return fmt.Errorf("[walle] init app: %w", err)
	}
	defer func() {
		if err := walleApp.Close(); err != nil {
			log.Printf("[walle] close app: %v", err)
		}
	}()

	return walleApp.RunWithContext(ctx)
}
