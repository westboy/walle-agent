# 桌面分发与升级设计

> 状态：安装资源布局、运行时解析、平台 zip 打包和 GitHub Actions CI/Release 已实施；安装器、代码签名与自动升级仍为后续交付项。

## 1. 目标

walle 按正式桌面产品组织安装与升级，而不是依赖单个 EXE：

- 程序与运行资源分离，安装目录结构稳定。
- 前端资源可以独立排查和更新。
- rg/fd 等原生工具随包携带，不依赖用户 PATH。
- 平台包带版本清单和 SHA-256，为签名升级与回滚预留基础。
- 用户配置、数据库、日志、缓存和工作区始终位于安装目录之外。

## 2. 安装目录

### 2.1 Windows 便携包

```text
walle-windows-amd64/
├── walle.exe
├── walle-cli.exe                 # 仅 WALLE_BUNDLE_CLI=1 时存在
└── resources/
    ├── frontend/
    │   ├── index.html
    │   └── assets/
    ├── bin/
    │   └── windows-amd64/
    │       ├── rg.exe
    │       └── fd.exe
    └── version.json
```

### 2.2 Windows 安装目录

```text
Program Files/walle/
├── walle.exe
├── walle-cli.exe                 # 可选组件
└── resources/
    ├── frontend/
    ├── bin/windows-amd64/
    └── version.json
```

### 2.3 macOS

```text
Walle.app/Contents/
├── MacOS/
│   ├── walle
│   └── walle-cli                 # 可选组件
└── Resources/
    ├── frontend/
    ├── bin/darwin-<arch>/
    └── version.json
```

### 2.4 Linux

```text
/usr/lib/walle/
├── walle
├── walle-cli                     # 可选组件
└── resources/
    ├── frontend/
    ├── bin/linux-amd64/
    └── version.json
```

`/usr/bin/walle` 可以由系统包安装器创建链接或包装脚本。

## 3. 资源解析

### 3.1 前端

`internal/app.LoadFrontendAssets` 按以下顺序解析：

1. `WALLE_FRONTEND_DIR` 显式目录。
2. `WALLE_RESOURCES_DIR/frontend`。
3. 可执行文件旁的 `resources/frontend`。
4. macOS `Contents/Resources/frontend`。
5. Linux `/usr/lib/walle/resources/frontend` 或 `/usr/share/walle/resources/frontend`。
6. 旧版可执行文件旁的 `frontend/dist`。
7. 开发环境当前目录的 `frontend/dist`。

目录必须包含 `index.html`。正式安装包缺资源时启动失败并给出可执行提示；开发环境保留 `frontend/dist` 回退，因此 `go run .` 与 `wails3 dev` 的使用方式不变。

### 3.2 原生工具

`resolveSearchExecutable` 按以下顺序解析：

1. `WALLE_RG_PATH` / `WALLE_FD_PATH`。
2. 应用同目录。
3. `resources/bin/<os>-<arch>/`。
4. macOS `Contents/Resources/bin/<os>-<arch>/`。
5. Linux 系统资源目录下的 `resources/bin/<os>-<arch>/`。
6. 旧版 `search-tools/<os>-<arch>/` 布局。
7. PATH。

外部工具不可用或执行失败时，`grep` 和 `dir_list` 回退到纯 Go 实现。

## 4. 构建资产与打包

### 4.1 源码资产

```text
assets/bin/
├── versions.json
├── windows-amd64/
│   ├── rg.exe
│   └── fd.exe
├── darwin-amd64/
├── darwin-arm64/
└── linux-amd64/
```

`assets/bin/versions.json` 声明 rg/fd 版本。维护脚本 `scripts/fetch-search-tools.sh` 只用于更新资产，正常构建不访问 GitHub。

### 4.2 构建流程

`scripts/build.sh` 默认执行：

1. 校验环境变量和目标平台。
2. 在前端目录执行 `pnpm build`（确保 Corepack 按 `frontend/package.json` 的 `packageManager` 选择版本）；可通过 `WALLE_SKIP_FRONTEND_BUILD=1` 复用现有产物。
3. 交叉编译 GUI 与 CLI。
4. 将 `frontend/dist` 复制到 `resources/frontend`。
5. 将 `assets/bin/<os>-<arch>` 复制到 `resources/bin/<os>-<arch>`。
6. 生成 `resources/version.json`。
7. 使用保留 Unix 可执行权限的 zip 工具生成平台包。
8. 仅将本次 ZIP 和汇总 `SHA256SUMS` 写入 `dist/v<版本>/`（可用 `WALLE_OUT_DIR` 指定独立目录）。成功后清理本次 `.build/package.*`，失败保留现场；不清理 bin 或用户数据。

默认目标为 Windows、macOS、Linux 各 amd64 和 arm64。命名为 `walle-v<版本>-<windows|macos|linux>-<x64|intel|arm64>.zip`，Intel 仅用于 macOS。Release 显式开启 CLI。Windows/Linux ARM64 缺本地工具目录时 auto 警告并标记 `nativeTools.bundled=false`，使用 PATH 或内置回退；`WALLE_BUNDLE_SEARCH_TOOLS=1` 严格要求目标工具。安装器模式请使用新的输出目录。

`WALLE_PACKAGE_MODE=installer` 时不生成 zip，而是生成后续安装器可消费的暂存目录。

### 4.3 CLI 策略

CLI 继续作为开发和 Headless 入口维护，但默认不进入桌面平台包：

```bash
WALLE_BUNDLE_CLI=1 bash scripts/build.sh
```

启用后，CLI 与 GUI 共用前端资源解析和数据目录锁。

## 5. 版本清单

`resources/version.json` 示例：

```json
{
  "schemaVersion": 1,
  "appVersion": "0.1.0",
  "commit": "...",
  "builtAt": "2026-12-26T00:00:00.000Z",
  "target": "windows/amd64",
  "frontend": {
    "entry": "resources/frontend/index.html"
  },
  "nativeTools": {
    "rg": "15.0.0",
    "fd": "10.3.0",
    "bundled": true
  },
  "files": [
    {
      "path": "walle.exe",
      "sha256": "...",
      "size": 123456
    }
  ]
}
```

清单描述当前平台包内的文件与哈希，不包含清单自身。安装器暂存布局使用相对于暂存根目录的路径，例如 macOS 的 `Resources/frontend/index.html`。

## 6. 自动升级预留

后续升级器按以下流程实施：

1. 获取发布清单并比较版本。
2. 下载对应平台包。
3. 校验签名和 SHA-256。
4. 在独立暂存目录解压并复核 `version.json`。
5. 校验目标安装目录与用户数据目录边界。
6. 由安装器或独立 updater 执行替换。
7. 成功后清理旧版本；失败时保留并恢复旧版本。

升级单位是完整平台包，包括程序、`resources/frontend`、`resources/bin` 和 `version.json`。用户数据目录不得参与升级替换。

## 7. 验收

- `go run .` 在仓库 `frontend/dist` 存在时正常启动。
- 平台 zip 解压后 GUI 能从 `resources/frontend` 启动。
- rg/fd 能从 `resources/bin/<os>-<arch>` 被发现。
- 旧版 `search-tools` 布局仍可用。
- 平台包包含 `version.json` 与 `.sha256`。
- CLI 默认不入包，`WALLE_BUNDLE_CLI=1` 时入包。
- 安装目录无数据库、日志、缓存或用户工作区。
