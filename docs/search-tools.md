# rg / fd 集成与分发

walle 在内置 `grep` 和 `dir_list` 中优先使用外部搜索工具，以降低大型工作区的检索与目录遍历成本。外部工具不可用、协议不兼容或执行失败时自动回退到现有 Go 实现，不改变工具名、审批级别或返回格式。

## 运行时发现顺序

| 顺序 | 位置 | 说明 |
|---|---|---|
| 1 | `WALLE_RG_PATH` / `WALLE_FD_PATH` | 显式覆盖，优先使用 |
| 2 | 应用同目录 | 兼容直接解压或旧版便携包 |
| 3 | `resources/bin/<os>-<arch>/` | 当前便携包与安装包的原生工具目录 |
| 4 | macOS `Contents/Resources/bin/<os>-<arch>/` | `.app` 安装包资源布局 |
| 5 | Linux `../lib/walle/resources/bin/<os>-<arch>/`、`../share/walle/resources/bin/<os>-<arch>/` | 系统安装布局 |
| 6 | 旧版 `search-tools/<os>-<arch>/` 及对应安装资源目录 | 兼容历史便携包和安装包 |
| 7 | PATH | 支持 `rg`、`fd`，Linux 同时兼容 `fdfind` |

开发时可直接使用系统已安装的工具；便携包和安装包都由运行时自动发现，不依赖启动时的工作目录。`go run` 的可执行文件位于临时目录，不会自动加载仓库 `assets/bin`；需要验证随包工具时，可显式设置 `WALLE_RG_PATH` / `WALLE_FD_PATH`，避免生产环境从当前目录加载不可信程序。

## 资产与打包

固定版本的 rg/fd 作为构建资产存放在：

```text
assets/bin/<os>-<arch>/rg[.exe]
assets/bin/<os>-<arch>/fd[.exe]
assets/bin/versions.json
```

`scripts/build.sh` 从本地资产复制到平台包，不再实时访问 GitHub：

```text
resources/bin/<os>-<arch>/rg[.exe]
resources/bin/<os>-<arch>/fd[.exe]
resources/bin/versions.json
```

需要更新工具版本时，使用维护脚本下载并校验资产，然后同步 `assets/bin/versions.json`：

```bash
bash scripts/fetch-search-tools.sh windows amd64 assets/bin/windows-amd64
bash scripts/fetch-search-tools.sh darwin amd64 assets/bin/darwin-amd64
bash scripts/fetch-search-tools.sh darwin arm64 assets/bin/darwin-arm64
bash scripts/fetch-search-tools.sh linux amd64 assets/bin/linux-amd64
```

## 打包模式

`scripts/build.sh` 通过 `WALLE_PACKAGE_MODE` 区分分发形态：

| 模式 | 默认行为 | 适用场景 |
|---|---|---|
| `portable` | 生成 `walle-<os>-<arch>.zip`，包含 GUI、`resources/frontend` 和 rg/fd | 解压即用 |
| `installer` | 生成 `bin/installer/<os>-<arch>/` 暂存布局，包含 GUI、前端资源和 rg/fd | 后续 NSIS、`.app`、Linux 安装包 |

两种模式默认都携带 rg/fd。`walle-cli` 默认不进入平台包，需要命令行或 Headless 能力时显式设置 `WALLE_BUNDLE_CLI=1`。

安装包暂存布局：

```text
bin/installer/windows-amd64/
├── walle.exe
└── resources/
    ├── frontend/
    ├── bin/windows-amd64/
    │   ├── rg.exe
    │   └── fd.exe
    └── version.json
```

```text
bin/installer/darwin-arm64/walle.app/Contents/
├── MacOS/walle
└── Resources/
    ├── frontend/
    ├── bin/darwin-arm64/
    │   ├── rg
    │   └── fd
    └── version.json
```

```text
bin/installer/linux-amd64/
├── bin/walle
└── lib/walle/resources/
    ├── frontend/
    ├── bin/linux-amd64/
    │   ├── rg
    │   └── fd
    └── version.json
```

## 构建开关

- `WALLE_PACKAGE_MODE=portable|installer`：默认 `portable`。
- `WALLE_TARGETS="windows/amd64 ..."`：只构建指定目标，默认完整四平台矩阵。
- `WALLE_SKIP_FRONTEND_BUILD=1`：跳过前端构建，仅使用现有 `frontend/dist`。
- `WALLE_BUNDLE_SEARCH_TOOLS=auto|0|1`：默认 `auto=1`。
- `WALLE_SKIP_SEARCH_TOOLS=1`：强制跳过 rg/fd。
- `WALLE_BUNDLE_CLI=auto|0|1`：默认 `auto=0`。
- `WALLE_RG_PATH` / `WALLE_FD_PATH`：运行时显式指定工具路径。

示例：

```bash
# 便携包：携带 rg/fd，不携带 CLI
WALLE_PACKAGE_MODE=portable bash scripts/build.sh

# 安装包暂存：携带 rg/fd，不携带 CLI
WALLE_PACKAGE_MODE=installer bash scripts/build.sh

# 安装包暂存：同时携带 CLI
WALLE_PACKAGE_MODE=installer WALLE_BUNDLE_CLI=1 bash scripts/build.sh

# 只构建 Windows 包
WALLE_TARGETS=windows/amd64 bash scripts/build.sh
```

便携包固定使用 ripgrep `15.0.0` 与 fd `10.3.0`。fd 统一使用 `10.3.0`，因为 `10.4.2` 的发布资产缺少 Intel macOS 版本，无法覆盖当前 `darwin/amd64` 构建目标。

## 安全与行为边界

- 外部进程只用于普通主工作区。规划基线观察、只读附加工作区和会话级完全访问继续使用原有 `os.Root` 实现，避免绕过基线采集或特殊根审计。
- 启动前复核已打开目录的身份，并拒绝符号链接路径；子进程使用受管进程树、超时和输出上限。
- `grep` 保留 Go regexp 校验、1 MiB 文件上限、100 条结果上限、隐藏文件与忽略目录规则；Rust regexp 不接受的 pattern 会回退。
- `dir_list` 保留深度上限、单目录 200 项截断和统一树形输出。
