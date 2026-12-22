# rg / fd 集成与分发

walle 在内置 `grep` 和 `dir_list` 中优先使用外部搜索工具，以降低大型工作区的检索与目录遍历成本。外部工具不可用、协议不兼容或执行失败时自动回退到现有 Go 实现，不改变工具名、审批级别或返回格式。

## 运行时发现顺序

| 顺序 | 位置 | 说明 |
|---|---|---|
| 1 | `WALLE_RG_PATH` / `WALLE_FD_PATH` | 显式覆盖，优先使用 |
| 2 | 应用同目录 | 兼容直接解压或旧版便携包 |
| 3 | `search-tools/<os>-<arch>/` | 当前便携包的旁路工具目录 |
| 4 | macOS `Contents/Resources/search-tools/<os>-<arch>/` | `.app` 安装包资源布局 |
| 5 | Linux `../lib/walle/search-tools/<os>-<arch>/`、`../share/walle/search-tools/<os>-<arch>/` | 系统安装布局 |
| 6 | PATH | 支持 `rg`、`fd`，Linux 同时兼容 `fdfind` |

开发时可直接使用系统已安装的工具；便携包和安装包都可以由运行时自动发现，不依赖启动时的工作目录。

## 打包模式

`scripts/build.sh` 通过 `WALLE_PACKAGE_MODE` 区分分发形态：

| 模式 | 默认行为 | 适用场景 |
|---|---|---|
| `portable` | 下载固定版本 rg/fd 到 `bin/search-tools/<os>-<arch>/` | 解压即用的便携包，默认保持现有行为 |
| `installer` | 只生成应用产物和安装包暂存目录，不默认携带 rg/fd | 后续 NSIS、`.app`、Linux 安装包由安装器声明系统依赖或自行放置资源 |

安装包暂存布局如下，实际安装器可以直接消费或继续转换：

```text
bin/installer/windows-amd64/
├── walle.exe
├── walle-cli.exe
└── search-tools/windows-amd64/          # 仅显式要求携带时存在

bin/installer/darwin-arm64/walle.app/Contents/
├── MacOS/
│   ├── walle
│   └── walle-cli
└── Resources/search-tools/darwin-arm64/ # 仅显式要求携带时存在

bin/installer/linux-amd64/
├── bin/
│   ├── walle
│   └── walle-cli
└── lib/walle/search-tools/linux-amd64/  # 仅显式要求携带时存在
```

安装包默认使用系统依赖时，Linux 常见包名为 `ripgrep` 和 `fd-find`，macOS 可通过 Homebrew 安装 `ripgrep` 与 `fd`。如果安装包需要离线开箱即用，可显式设置 `WALLE_BUNDLE_SEARCH_TOOLS=1`，工具会按上述安装资源布局放置，而不是复制便携包的目录结构。

## 构建开关

- `WALLE_PACKAGE_MODE=portable|installer`：默认 `portable`。
- `WALLE_BUNDLE_SEARCH_TOOLS=auto|0|1`：默认 `auto`；便携包默认携带，安装包默认不携带。
- `WALLE_SKIP_SEARCH_TOOLS=1`：强制跳过下载，优先于其他开关。
- `WALLE_RG_PATH` / `WALLE_FD_PATH`：运行时显式指定工具路径。

示例：

```bash
# 便携包：携带 rg/fd
WALLE_PACKAGE_MODE=portable bash scripts/build.sh

# 安装包：不携带 rg/fd，由安装器声明系统依赖
WALLE_PACKAGE_MODE=installer bash scripts/build.sh

# 安装包：按平台资源布局携带 rg/fd
WALLE_PACKAGE_MODE=installer WALLE_BUNDLE_SEARCH_TOOLS=1 bash scripts/build.sh
```

便携包固定使用 ripgrep `15.0.0` 与 fd `10.3.0`。fd 统一使用 `10.3.0`，因为 `10.4.2` 的发布资产缺少 Intel macOS 版本，无法覆盖当前 `darwin/amd64` 构建目标。

## 安全与行为边界

- 外部进程只用于普通主工作区。规划基线观察、只读附加工作区和会话级完全访问继续使用原有 `os.Root` 实现，避免绕过基线采集或特殊根审计。
- 启动前复核已打开目录的身份，并拒绝符号链接路径；子进程使用受管进程树、超时和输出上限。
- `grep` 保留 Go regexp 校验、1 MiB 文件上限、100 条结果上限、隐藏文件与忽略目录规则；Rust regexp 不接受的 pattern 会回退。
- `dir_list` 保留深度上限、单目录 200 项截断和统一树形输出。
