/* walle GUI 入口（Wails 应用装配入口）。
 * 完整装配已抽取至 internal/app（启动顺序为工程契约 §7.2 固定流程），
 * 本文件保持唯一 GUI 入口职责：加载前端资源 → 装配 → Run。
 * CLI 形态（serve/run/update）见 cmd/walle。 */
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"walle-agent/internal/app"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		app.PresentStartupError(err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	assets, err := app.LoadFrontendAssets()
	if err != nil {
		return fmt.Errorf("[walle] load frontend assets: %w", err)
	}
	walleApp, err := app.New(app.Options{Assets: assets, EnableBuiltinModels: true})
	if err != nil {
		return fmt.Errorf("[walle] init app: %w", err)
	}
	// RunWithContext 在所有返回路径统一等待停机。
	return walleApp.RunWithContext(ctx)
}
