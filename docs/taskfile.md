# Taskfile 使用与维护

[根 Taskfile.yml](../Taskfile.yml) 是从 Wails v3 模板保留的任务入口，负责把构建、打包、运行和开发命令分发到 `build/` 下的公共任务与平台任务。当前仓库真正可用的跨平台构建入口是 [scripts/build.sh](../scripts/build.sh)，不是 `task build` 或 `task package`。

## 当前可用性

仓库当前只包含 [build/config.yml](../build/config.yml)，Taskfile 引用的以下文件尚未入库：

```text
build/Taskfile.yml
build/windows/Taskfile.yml
build/darwin/Taskfile.yml
build/linux/Taskfile.yml
build/ios/Taskfile.yml
build/android/Taskfile.yml
```

Task 会在解析阶段加载全部 `includes`。只要其中一个文件缺失，`task --list`、`task dev`、`task build` 等命令都会在执行业务命令前失败；即使某个根任务不调用对应平台任务，也不会例外。

补齐这些文件之前，请使用以下入口：

| 用途 | 当前可用命令 |
|---|---|
| 安装前端依赖 | `pnpm --dir frontend install` |
| 构建前端资产 | `pnpm --dir frontend build` |
| 启动桌面应用 | `go run .` |
| Wails 热重载开发 | `wails3 dev -config ./build/config.yml -port 9245` |
| 构建当前平台 GUI | `go build -o bin/walle.exe .` |
| 构建当前平台 CLI | `go build -o bin/walle-cli.exe ./cmd/walle` |
| 交叉编译 GUI 与 CLI | `bash scripts/build.sh` |

`scripts/build.sh` 默认先在前端目录执行 `pnpm build`（确保 Corepack 按 `frontend/package.json` 的 `packageManager` 选择版本），再将 `frontend/dist` 作为 `resources/frontend` 复制到平台包；需要复用已有前端产物时可设置 `WALLE_SKIP_FRONTEND_BUILD=1`。脚本当前生成 Windows amd64、macOS amd64/arm64、Linux amd64 的 GUI 和 CLI 二进制，并生成对应平台 zip。CLI 默认不进入平台包，可通过 `WALLE_BUNDLE_CLI=1` 显式携带。

CLI 与 GUI 的资产方式统一：均优先读取安装目录的 `resources/frontend`，开发环境回退到仓库 `frontend/dist`；`walle-cli run` 是无窗口的单次执行入口，不加载前端资源。

## 环境要求

- Go **1.26+**、Node.js **24+**。
- 直接使用 Wails 开发命令时，需要 `wails3` CLI；版本应与 [go.mod](../go.mod) 中的 Wails 依赖保持一致。
- 只有补齐 `build/` 下的任务文件后，才需要安装 [Task v3](https://taskfile.dev/docs/installation)。

可选的安装命令：

```bash
go install github.com/go-task/task/v3/cmd/task@latest
go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0
```

Wails 的平台依赖和 CLI 安装说明见[官方文档](https://v3.wails.io/getting-started/installation/)。Windows 还需要 WebView2 Runtime；Linux 需要 GTK4 与 WebKitGTK 6.0。

## 根任务说明

以下任务均在根 Taskfile 中声明，但当前都受缺失 include 文件影响。

| 任务 | 用途 | 当前状态 |
|---|---|---|
| `build` | 按目标平台构建应用 | 等待平台 `build` 任务 |
| `package` | 按目标平台生成发行包 | 等待平台 `package` 任务；安装包、签名和公证尚未交付 |
| `run` | 按目标平台运行应用 | 等待平台 `run` 任务 |
| `dev` | 启动 Wails 热重载开发 | 根命令已定义；Task 解析仍被缺失 include 阻断，可直接运行上面的 `wails3 dev` |
| `install:msix:tools` | 安装 Windows MSIX 打包工具 | 等待 `windows` 任务文件 |
| `setup:docker` | 准备跨编译 Docker 环境 | 等待 `common` 任务文件 |
| `build:server` | 构建无 GUI 的 HTTP 服务 | 模板预留；当前代码没有 `server` build tag 或 HTTP 服务实现 |
| `run:server` | 运行 HTTP 服务 | 模板预留；当前不可用 |
| `build:docker` | 构建服务模式 Docker 镜像 | 模板预留；当前没有对应 Dockerfile 或服务实现 |
| `run:docker` | 构建并运行 Docker 镜像 | 模板预留；当前不可用 |

`build:server`、`run:server`、`build:docker` 和 `run:docker` 不能替代现有的 `walle-cli run`。前者来自 Wails 模板，后者是仓库已经实现的 Headless 单次执行入口。

## 变量

| 变量 | 默认值 | 说明 |
|---|---|---|
| `APP_NAME` | `walle` | 平台任务使用的应用名 |
| `BIN_DIR` | `bin` | 二进制输出目录 |
| `PACKAGE_MANAGER` | `pnpm` | 前端包管理器；由 `frontend/package.json` 的 `packageManager` 固定 |
| `VITE_PORT` | `9245` | `task dev` 传给 Wails 的 Vite 端口，可通过 `WAILS_VITE_PORT` 覆盖 |
| `GOOS` | 宿主系统 | `build`、`package`、`run` 分发的目标平台 |

补齐 include 文件后，常见调用方式为：

```bash
task --list
task build
task package
task run
task build GOOS=windows
task dev WAILS_VITE_PORT=9245
```

这些命令在当前仓库会因缺失 include 文件而失败，不应写进当前版本的快速开始流程。

## 后续补齐约定

恢复 Taskfile 构建入口时，至少应满足以下条件：

1. 补齐根 Taskfile 引用的全部文件，或同步删除不再支持的平台 include，确保 `task --list` 可以解析。
2. 跨平台二进制构建复用 [scripts/build.sh](../scripts/build.sh)，避免在 Taskfile 中复制一套目标矩阵和编译参数。
3. 平台 `package` 任务只声明实际支持的产物格式；安装包、签名、公证和校验和应与 [M6 T10](m6-advanced.md#39-三平台打包签名t10) 的交付状态一致。
4. 只有在 HTTP 服务、Dockerfile 和运行入口真实存在后，才启用 `build:server`、`run:server`、`build:docker`、`run:docker`。
5. 同步更新 [README](../README.md)、本文和 M6 路线图，明确哪些命令当前可用、哪些仍是模板预留。

## 相关文档

- [项目 README](../README.md)
- [跨平台构建脚本](../scripts/build.sh)
- [桌面分发与升级设计](desktop-distribution-design.md)
- [Wails 开发配置](../build/config.yml)
- [M6 三平台打包签名规划](m6-advanced.md#39-三平台打包签名t10)
