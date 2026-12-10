// Command walle 是 walle 的 CLI 入口，与 GUI 共享 internal/app 装配（设计 M6 D5）：
//
//	walle [serve]                      启动 GUI（默认；资产取 ./frontend/dist）
//	walle run --prompt "…" [选项]       Headless 单次执行，流式输出后退出
//	walle update                        检查更新（占位）
//	walle --help                        显示帮助
//
// run 的退出码：0=成功，1=失败（错误信息写 stderr，stdout 只放回答正文）。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"walle-agent/internal/app"
)

// version 构建时经 -ldflags "-X main.version=x.y.z" 注入；开发构建为 dev。
var version = "dev"

const usage = `walle - 本地优先的个人智能体

用法：
  walle [serve]              启动 GUI（默认子命令）
  walle run --prompt "..."   Headless 单次执行并退出
  walle update               检查更新（占位）
  walle --help               显示本帮助

run 选项：
  --prompt string   提示词（必填）
  --model string    模型引用 providerID::modelID（缺省取第一个可用模型）
  --preset string   运行模式 ID（默认 auto。需要人工批准的操作会被拒绝）
  --workspace string 本次执行的工作目录（缺省仅使用文本能力）
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := runWithContext(ctx, os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "walle: %v\n", err)
		os.Exit(1)
	}
}

// run 解析子命令并分发；无子命令或缺省 "-" 开头参数时走 serve。
func run(args []string) error { return runWithContext(context.Background(), args) }

func runWithContext(ctx context.Context, args []string) error {
	if len(args) > 0 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help") {
		fmt.Print(usage)
		return nil
	}
	cmd := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd = args[0]
		args = args[1:]
	}
	switch cmd {
	case "serve":
		return cmdServeWithContext(ctx, args)
	case "run":
		return cmdRunWithContext(ctx, args)
	case "update":
		return cmdUpdate(args)
	default:
		return fmt.Errorf("未知子命令 %q\n\n%s", cmd, usage)
	}
}

// cmdServe 启动 GUI。CLI 二进制不内嵌前端资产：当前目录存在 frontend/dist 时
// 从磁盘加载（仓库内开发/发布目录部署），否则以无资产模式启动。
func cmdServe(args []string) error { return cmdServeWithContext(context.Background(), args) }

func cmdServeWithContext(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	flags.Usage = func() { fmt.Print(usage) }
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil // -h：flag 已自动打印 usage
		}
		return err
	}

	var assets fs.FS
	if _, err := os.Stat("frontend/dist"); err == nil {
		assets = os.DirFS("frontend/dist")
	} else {
		log.Printf("[walle] 未找到 frontend/dist，GUI 以无资产模式启动")
	}
	walleApp, err := app.New(app.Options{Assets: assets})
	if err != nil {
		app.PresentStartupError(err)
		return err
	}
	defer walleApp.Close()
	return walleApp.RunWithContext(ctx)
}

// cmdRun Headless 单次执行：装配 → 选模型 → 跑一轮 → delta 实时写 stdout。
func cmdRun(args []string) error { return cmdRunWithContext(context.Background(), args) }

func cmdRunWithContext(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	flags.Usage = func() { fmt.Print(usage) }
	prompt := flags.String("prompt", "", "提示词（必填）")
	model := flags.String("model", "", "模型引用 providerID::modelID（缺省取第一个可用模型）")
	preset := flags.String("preset", "auto", "运行模式 ID")
	workspace := flags.String("workspace", "", "本次执行的工作目录")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil // -h：flag 已自动打印 usage
		}
		return err
	}
	if strings.TrimSpace(*prompt) == "" {
		return errors.New("run 需要 --prompt 提示词")
	}

	walleApp, err := app.New(app.Options{})
	if err != nil {
		return err
	}
	defer walleApp.Close()

	modelRef := strings.TrimSpace(*model)
	if modelRef == "" {
		modelRef, err = walleApp.FirstModelRef(ctx)
		if err != nil {
			return fmt.Errorf("未指定 --model 且无法自动选择: %w", err)
		}
	}

	// delta 实时写 stdout；最终全文仅用于退出码判定，不重复打印
	if _, err := walleApp.RunOnceWithWorkspace(ctx, *prompt, modelRef, *preset, *workspace, func(delta string) {
		fmt.Print(delta)
	}); err != nil {
		return fmt.Errorf("执行失败（model=%s, preset=%s）: %w", modelRef, *preset, err)
	}
	fmt.Println()
	fmt.Fprintf(os.Stderr, "[walle] 完成：model=%s preset=%s\n", modelRef, *preset)
	return nil
}

// cmdUpdate 检查更新占位：自动更新（GitHub Releases 检查/下载/校验/替换）
// 规划于 M6 T9，落地前仅输出版本与提示。
func cmdUpdate(args []string) error {
	flags := flag.NewFlagSet("update", flag.ContinueOnError)
	flags.Usage = func() { fmt.Print(usage) }
	check := flags.Bool("check", false, "仅检查是否有新版本（占位）")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil // -h：flag 已自动打印 usage
		}
		return err
	}
	fmt.Printf("walle %s\n", version)
	fmt.Println("自动更新尚未实现（M6 T9 规划）：将支持 GitHub Releases 检查/下载/sha256 校验/原子替换。")
	if *check {
		fmt.Println("（占位）未执行实际检查。")
	}
	return nil
}
