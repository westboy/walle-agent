# 桌面原生运行时与辅助资源集成设计

> 2026-12-23 · 设计提案，尚未实施
> 规则依据：[项目宪章](../.rule/project-charter.md)、[工程契约](../.rule/engineering-contract.md)、[包结构](../.rule/package-structure.md)
> 关联设计：[搜索工具](search-tools.md)、[聊天附件](chat-attachments-design.md)、[完全访问](full-access-design.md)、[项目工具链](project-toolchain-design.md)、[总体架构](architecture-design.md)

## 1. 摘要

本文整理对以下第三方桌面应用资源的分析，并给出 walle 的参考设计：

- `F:\soft\kimi-code\Kimi Code\resources`
- `F:\soft\ZCode\resources`
- 其中重点资源：Kimi 的 `windows-bash`、浏览器控制/覆盖层、截图与贴图窗口；ZCode 的 `ugrep`、`ripgrep`、`cua-helper` 和 `app.asar.unpacked\node_modules`。

结论不是“全部集成”，而是**参考架构和协议，按 walle 现有安全链选择性落地**：

| 资源 | 结论 | 优先级 |
|---|---|---|
| Kimi `windows-bash` | 作为可选 Windows POSIX 命令运行时参考；默认仍使用 `cmd.exe` | P0 |
| Kimi 截图 → 标注 → 附件 | 复用 walle 已有 `StageAttachment` 链路，新增用户主动截图入口 | P0 |
| Kimi 浏览器控制与覆盖层 | 参考多窗口、目标锚点和人工接管设计；不照搬 Electron 私有桥接 | P1 |
| Kimi/ZCode 供应链清单 | 统一运行时版本、架构、SHA-256、许可证和能力探测 | P0 |
| ZCode `ripgrep` | 不新增。walle 已分发 ripgrep 15.0.0，ZCode 为 14.1.1 | 已完成 |
| ZCode `ugrep` | 作为显式可选高级搜索后端，不替换默认 `grep` | P1 |
| ZCode `cua-helper` | 重点参考独立 helper、状态/帧身份、`action_sent`、控制器租约和急停；不能直接加载 Node addon | P0 设计、P1 只读落地 |
| `node-pty` | 仅在建设内嵌终端时评估，作为独立高风险会话 | P2 |
| `sharp` | 暂不集成，walle 已有 `x/image` 与图片校验链路 | 暂缓 |
| Node `keyring` | 不集成，walle 已使用 `zalando/go-keyring` | 不添加 |
| `ssh2` | 暂不集成；未来远程工作区优先 Go `x/crypto/ssh` | 暂缓 |
| `elevate.exe` | 只参考显式提权交互，不捆绑、不默认调用 | 暂缓 |

## 2. 证据范围与边界

### 2.1 已核验事实

- Kimi `resources` 是 Electron 桌面应用资源布局，包含 `app.asar`、`desktop-dist`、`windows-bash`、`elevate.exe`、截图窗口资源和更新配置。
- Kimi `windows-bash/source-manifest.json` 声明 27 个 MSYS2 包，架构为 `x86_64`，二进制包体积合计 17,152,369 字节，约 16.36 MiB；清单包含版本、源码地址、源码与二进制 SHA-256、许可证。
- ZCode `tools/ripgrep/.bundle-meta.json` 声明 Windows x64 ripgrep 14.1.1；`tools/ugrep/.bundle-meta.json` 声明 Windows x64 ugrep 7.8.4。
- ZCode `tools/cua-helper/runtime-manifest.json` 声明版本 0.6.6、平台 `win32/x64`、Electron 44.7.0、入口 `dist/windows-helper.js` 和原生 addon `build/Release/ax_native.node`。
- ZCode CUA 插件文档和 SDK 脚本描述了 `state_id`、`frame_id`、`action_sent`、`CONTROLLER_BUSY`、控制器租约、急停、可访问性优先和动作后重新观察等语义。
- ZCode `app.asar.unpacked/node_modules` 可见 `sharp`、`keyring`、`node-pty`、`ssh2` 的原生二进制或运行时补丁。

### 2.2 未核验内容

- Kimi 与 ZCode 的 `app.asar` 均超过当前单文件读取上限，本轮未解包，主进程如何调用 Bash、CUA、截图和更新器尚未核验。
- 未执行第三方 EXE、Node addon 或 Docker/虚拟机镜像；版本能力以清单和公开文档为证据，具体命令行开关仍需适配阶段实测。
- `elevate.exe` 的文件名、位置和“通常用于 UAC 提权”的行为可以确认，但第三方应用具体在哪些流程调用它尚未确认。
- 更新配置只能证明使用了 generic updater 布局，不能证明其签名校验、原子替换和回滚已经完整实现。

因此，本文把内容分为“已核验事实”“参考设计”“实施建议”三类，不把未解包推断写成确定结论。

## 3. walle 当前基线

### 3.1 已有能力

| 领域 | 当前实现 | 可复用接入点 |
|---|---|---|
| Shell | `shell_exec` 高风险工具；Windows 使用系统 `cmd.exe`，其他平台使用 `sh -c` | `internal/tools/builtin/shell_exec.go`、`shell_managed_windows.go`、`shell_managed_other.go` |
| 命令安全 | 工作区解析、包管理器冲突校验、Hook、审批、超时、输出上限、受管进程树；Windows 完全访问使用 Job Object | `internal/tools/guard.go`、`internal/tools/process.go`、`internal/workspace/shell_command.go` |
| 搜索 | 内置 `grep`/`dir_list` 优先使用外部 rg/fd，失败回退 Go；便携包固定 ripgrep 15.0.0、fd 10.3.0 | `internal/tools/builtin/grep.go`、`external_search.go`、`scripts/fetch-search-tools.sh` |
| 附件 | 用户粘贴、拖放或选择文件后本地暂存；内容寻址、SHA-256、格式与尺寸校验、有序附件 ID、模型视觉能力判断 | `internal/services/chat_attachments.go`、`internal/storage/attachment_store.go`、`frontend/src/composables/attachments.ts` |
| 前端展示 | 已有 `Composer`、`AttachmentCard`、`ProgressToolGroup`、`ExecutionTimeline`、`ModelPicker` | `frontend/src/components/` |
| 密钥 | OS Keychain，数据库只保存引用 | `internal/secret/keychain.go` |
| 更新 | `walle update` 目前为占位入口 | `cmd/walle/main.go` |

### 3.2 必须保持不变约束

1. 所有执行型能力必须经过 `ExecuteGuarded` 或等价守卫链，不得新增旁路工具。
2. 文件和命令必须经过工作区、会话授权和实际目录身份校验；Bash、CUA、终端都不能把路径转换或 IPC 当作沙箱。
3. 高风险动作必须执行前审批；结果未知时不得自动重放非幂等动作。
4. 新事件只能通过 `internal/events` 与 `eventbus` 兼容新增，前端访问统一经生成绑定和 `frontend/src/api/index.ts`。
5. 计划、目标、后台、自动化、远程、子 Run 不得继承新的桌面控制能力，除非工程契约明确新增授权语义。
6. 新增依赖或原生运行时前必须先证明 Wails、Eino、eino-ext 和现有内部包没有同等能力。

## 4. Kimi Code resources 分析

### 4.1 资源地图

Kimi 的 `resources` 不是普通安装目录，而是一套 Electron 桌面运行时：

- `app.asar`：主进程与大部分 JS 业务代码，本轮未解包。
- `desktop-dist`：渲染层资产，包含 `browser-control.html`、`browser-overlay.html`、`screenshot/index.html`、`pin/index.html`、`capture-host/index.html` 及对应 JS/CSS。
- `windows-bash`：MSYS2 Bash 与 POSIX 工具集。
- `elevate.exe`：独立提权辅助程序。
- `screenshot-window-list/screenshot-window-list.exe`：窗口枚举辅助程序。
- `app-update.yml`：generic updater 配置。
- `third-party-notices`：第三方许可证材料。

### 4.2 浏览器控制层、覆盖层与人工接管

Kimi 将浏览器相关能力拆成独立窗口/页面：

- Browser Control：浏览器控制界面。
- Browser Overlay：覆盖在目标页面上的交互层。
- Capture Host：截图/媒体采集宿主。
- Screenshot：区域截图与标注。
- Pin：贴图窗口。

值得参考的是**控制面与覆盖面分离**：

1. 主界面负责发起任务、展示状态和接收结果。
2. 覆盖层只负责当前目标的高亮、确认、输入和关闭原因。
3. 人工接管是一等状态，不是错误分支。
4. 每个请求有稳定身份，迟到回包不能覆盖新请求。
5. 坐标点击只是兜底，优先使用可访问性树、元素句柄或页面语义。

walle 可参考为通用覆盖层协议，服务于：

- 工具审批；
- 计划问答；
- Goal 验收；
- 浏览器确认；
- CUA 目标确认。

但 walle 不应照搬 `window.kimi*` 私有桥接。覆盖层窗口必须通过 Wails Service、生成绑定和 `StreamEvent` 与后端通信。

### 4.3 截图、标注、评论与附件

Kimi 的截图资源表明其产品流程不是“保存一张图片”这么简单，而是：

```text
用户主动截图
  → 选择屏幕/窗口/区域
  → 矩形、箭头、画笔、文字、编号、马赛克等标注
  → 添加评论
  → 添加到当前对话或保存
  → 可选贴图
```

walle 已有更完整的附件存储和模型输入链路，因此应采用“原生捕获 + 现有附件管线”的组合：

- 新增截图入口复用 `Composer` 的草稿状态。
- 截图字节通过 `ChatService.StageAttachment` 暂存。
- 发送时仍使用有序附件 ID、模型能力判断和 Run 准备事务。
- 标注和评论在本地完成，未发送前不进入日志、轨迹或模型。
- 贴图是可选的独立窗口，不阻塞聊天附件链路。

### 4.4 `windows-bash`

#### 资源事实

- 27 个 MSYS2 包，架构 `x86_64`。
- 包含 Bash、coreutils、findutils、gawk、grep、sed、tar/gzip/xz、less/readline/ncurses 等。
- 包含 `cygpath`、MSYS2 runtime、DLL 和配置文件。
- 清单记录源码与二进制 SHA-256、许可证和包页面。
- 二进制包体积合计约 16.36 MiB，实际解压后体积更大。

#### 对 walle 的价值

walle 当前 Windows 默认使用 `cmd.exe`。这适合 Windows 原生构建，但处理 POSIX 脚本、管道、`find`、`sed`、`awk`、归档和跨平台项目时语义不一致。

建议增加**可选 Bash 后端**，而不是替换 `cmd.exe`：

```json
{
  "command": "find src -name '*.go' -print0 | xargs -0 grep -n 'TODO'",
  "cwd": ".",
  "backend": "bash"
}
```

约束：

- 默认 `backend=auto`，Windows 仍选择 `cmd.exe`。
- 只有用户或配置显式选择 `bash` 时才启动 MSYS2 运行时。
- Bash 调用仍使用 `shell_exec` 工具身份，不新增绕过完全访问白名单的平行工具。
- 所有 Bash 调用必须经过审批、Hook、工作区校验、受管进程树和结果证据。
- 不自动 source 项目 `.bashrc`、`.profile` 或用户启动脚本。
- 不捆绑 `elevate.exe`，不以管理员权限运行 Bash。
- 路径转换不是安全边界；`/cygdrive/c/...`、UNC、符号链接和 Junction 仍按 walle 目录身份规则处理。

#### 操作键与验证项

当前 `shell_exec` 的操作键只包含工具身份、版本、cwd 和 command。引入 Bash 后必须扩展为：

```text
shell_exec
  + backend
  + runtime manifest digest
  + normalized cwd
  + command
```

原因：相同命令在 `cmd.exe` 与 Bash 下语义不同；同一 Bash 运行时升级后也不能误判为旧操作。历史操作键保留旧格式，新格式使用新的 key version，禁止改写历史记录。

计划验证项也必须绑定 backend 和运行时摘要。未明确确认的非默认后端不得匹配旧验证命令。

### 4.5 `elevate.exe`

`elevate.exe` 通常是通过 Windows UAC 以管理员权限启动目标程序的辅助器，不属于 Bash 或 MSYS2 工具集。Kimi 将其放在 `resources` 根目录，且未收录在 `windows-bash/source-manifest.json` 中。

对 walle 的建议：

- 不直接捆绑或默认调用。
- 普通 Shell、Bash、终端以当前应用进程权限运行，不主动请求提权；CUA 继续遵循其独立安全边界。
- 若未来确需提权，必须使用独立高风险入口，展示目标程序、参数、原因和 UAC 边界，并校验签名。
- 完全访问模式允许提升权限的应用实例，Shell 与子进程继承当前进程权限；完全访问本身不主动请求提权。

### 4.6 供应链与更新配置

Kimi 的 `windows-bash/source-manifest.json` 和 ZCode 的 `.bundle-meta.json`、`runtime-manifest.json` 都体现了一个重要方向：**原生运行时不能只是复制二进制，必须带清单**。

walle 应统一运行时清单：

```json
{
  "schemaVersion": 1,
  "runtimeId": "windows-bash",
  "version": "...",
  "platform": "win32-x64",
  "entry": "usr/bin/bash.exe",
  "files": {
    "usr/bin/bash.exe": { "size": 0, "sha256": "..." }
  },
  "licenses": ["..."],
  "sourceUrls": ["..."],
  "capabilities": ["posix-shell", "cygpath"]
}
```

更新方面，walle 当前 `update` 仍是占位。未来自动更新至少需要：

- 签名 manifest；
- 产物 SHA-256；
- 版本与平台匹配；
- 下载到临时目录并校验；
- 原子替换；
- 失败回滚；
- 默认不提权；
- 更新前停止或明确处理在途 Run。

generic updater 配置本身不足以证明这些能力，不能照搬。

## 5. ZCode resources 分析

### 5.1 资源地图

ZCode 的资源分为四层：

1. 原生命令行工具：`tools/ripgrep`、`tools/ugrep`。
2. 桌面自动化 helper：`tools/cua-helper`。
3. Electron 原生依赖补丁：`app.asar.unpacked/node_modules`。
4. 插件与技能：`glm/packages/*`、`chrome-extension`、运行时宿主和更新辅助程序。

这些层不是同质插件包，不能整体复制进 walle。

### 5.2 `ripgrep`

ZCode 分发 Windows x64 ripgrep 14.1.1；walle 已分发 15.0.0，并保留：

- `WALLE_RG_PATH` 显式覆盖；
- 应用同目录、便携目录、安装资源目录和 PATH 发现；
- Go regexp 预校验；
- 1 MiB 文件上限、100 条结果上限；
- 普通主工作区才启用外部进程；
- 规划观察者、只读附加工作区和完全访问继续使用 `os.Root` 实现。

结论：**不新增、不降级**。ZCode 的 rg 只作为供应链清单和分发布局参考。

### 5.3 `ugrep`

ugrep 的增量价值在于高级检索语义，例如 PCRE2、压缩/归档文件搜索等。具体开关和输出格式需在适配层实测，不能假设与 ripgrep 兼容。

建议作为显式可选后端：

- 默认 `grep` 仍使用 Go regexp 语义和现有 ripgrep 路径。
- 只有用户显式选择 `engine=ugrep` 或使用独立高级搜索入口时才启用。
- PCRE2 模式必须显式声明，不能静默改变普通 `grep` 的正则语义。
- 压缩/归档搜索必须限制：文件数、解压后总字节、单文件字节、压缩比、超时和输出上限。
- 不默认搜索工作区外路径，不自动跟随链接。
- 外部进程仍使用 `tools.NewManagedCommand`，并保留普通主工作区限制。
- 协议解析失败时回退现有实现，不能把“无匹配”和“解析失败”混为一谈。

### 5.4 `cua-helper`

#### 资源事实

- 版本 0.6.6。
- 绑定 Electron 44.7.0。
- 入口为 `dist/windows-helper.js`，原生 addon 为 `ax_native.node`。
- 插件许可证为 Apache-2.0。
- 文档和 SDK 脚本描述了独立 broker/helper、宿主 bridge、控制器租约、急停、状态与帧身份。

#### 不能直接集成的原因

`ax_native.node` 是 Node/Electron 原生 addon，依赖 Electron ABI 和宿主 bridge。Wails/Go 进程不能直接加载它，复制 `.node` 文件也不会自动获得 SDK、broker 或权限代理。

#### 值得参考的协议语义

1. **可访问性优先**：先读 AX 树，按元素索引和语义动作操作；坐标点击是最后兜底。
2. **窗口绑定**：动作必须绑定 app/window，避免 modal 打开后误操作其他窗口。
3. **状态身份**：`state_id` 标识一次观察；元素索引只对最近一次观察有效。
4. **帧身份**：`frame_id` 标识精确截图栅格；窗口移动、缩放或替换后旧坐标失效。
5. **动作可能已发送**：`action_sent=true` 或 `possibly_sent` 时先重新观察，禁止盲目重试非幂等动作。
6. **单一控制器**：`CONTROLLER_BUSY` 表示已有会话占用输入，不可重试。
7. **急停**：用户停止、权限拒绝或 kill switch 后立即停止，不切换其他自动化技术绕过。
8. **主智能体专用**：CUA 不委派给子智能体，避免并发输入和权限扩散。
9. **动作后观察**：API 接受动作不等于 UI 已改变，必须重新读取状态确认。
10. **剪贴板保护**：paste 后恢复用户剪贴板，并确认目标应用确实读取内容。

#### walle 的落地方式

建议采用独立 helper 进程，而不是把 Node addon 塞进 Go：

```text
Agent / 工具守卫
  → CUA 控制器（walle Go 领域层）
  → 受限本地 IPC（认证 + 单次请求身份）
  → 原生 helper（普通用户权限）
  → Windows UIA / macOS AX / Linux AT-SPI 与各平台窗口捕获、输入适配
```

helper 只实现协议，不持有模型密钥，不自行决定动作。所有 click/type/key/paste/drag 必须由 walle 工具守卫逐次审批。

跨平台能力矩阵、小瓦协作与专项验收见[跨平台电脑使用设计](computer-use-design.md)。先开放只读观察与分步指导，再逐项开放受审批动作。系统选窗不要求提供全局窗口列表；控件树、单窗口截图、桌面高亮与输入分别探测，不支持某项时不扩大采集或控制范围。CUA 默认关闭，不加入完全访问白名单。

### 5.5 `app.asar.unpacked/node_modules`

| 模块 | 可见内容 | walle 决策 |
|---|---|---|
| `sharp` | `sharp-win32-x64.node`、libvips DLL | 暂不集成。walle 已有 `x/image`，引入 libvips 会增加体积和攻击面 |
| `keyring` | Windows keyring addon | 不集成。walle 已使用 `zalando/go-keyring`，不需要第二套凭据后端 |
| `node-pty` | ConPTY/WinPTY addon、DLL、agent EXE | 仅在未来做内嵌终端时评估；持久 Shell 必须独立高风险授权 |
| `ssh2` | 协议 crypto 补丁、`pagent.exe` | 暂不集成。未来远程工作区优先 Go `x/crypto/ssh`，单独设计 known_hosts、主机密钥和凭据策略 |

这些模块是 Electron 原生依赖补丁，不是可直接复用的 walle 插件。直接复制通常只能得到无法加载的 `.node`/DLL，并引入 ABI、签名、更新和许可证维护成本。

### 5.6 插件与技能材料

ZCode 的 CUA 插件包含 `SKILL.md`、API 文档和 SDK 脚本，值得参考的是“把复杂协议封装成模型可理解的技能”这一方式。

walle 已有 Skills 体系，未来 CUA 技能应遵循：

- 只描述当前平台真实可用的工具面。
- 明确 observe → act → observe 循环。
- 明确禁止子智能体、Shell 或其他自动化技术绕过。
- 错误码使用枚举，不依赖模型解析英文错误字符串。
- 不把第三方 SDK 代码直接复制进仓库；如需复用，先做许可证和依赖审查。

## 6. walle 目标架构

### 6.1 总体原则

1. **参考协议，不复制运行时。** 学习第三方产品的分层、清单、状态机和交互，不直接搬运 Electron/ASAR/Node addon。
2. **默认能力不变。** 不引入 Bash、ugrep、CUA 或终端时，现有 cmd、rg、Go 搜索和附件行为保持不变。
3. **显式选择。** 新后端必须由用户或配置显式启用，不能因为发现二进制就自动切换。
4. **守卫统一。** 新能力只能扩展现有工具和审批链，不能建立平行执行入口。
5. **失败可判定。** 未启动、失败、超时、取消、结果未知和权限拒绝必须分别建模。
6. **隐私最小化。** 截图、AX 树、剪贴板和窗口标题可能包含用户数据，不自动进入日志、轨迹或模型。

### 6.2 运行时清单与能力注册

建议新增统一的运行时描述与探测层。该能力可以落在现有 `internal/app` 装配和 `internal/tools/builtin` 适配器中；如果实现范围扩大，需要新增 `internal/runtime` 包，并按包结构规则先更新 `.rule/package-structure.md`。

运行时注册至少包含：

- `runtimeId`、版本、平台、架构；
- 入口和文件清单；
- SHA-256、大小、许可证、来源；
- 能力标签；
- 默认启用状态；
- 权限要求；
- 探测结果与固定原因码；
- 与工具身份、审批快照和操作键的关联。

能力探测必须区分：

- `available`；
- `missing`；
- `version_mismatch`；
- `integrity_failed`；
- `unsupported_platform`；
- `permission_denied`；
- `probe_failed`。

探测失败时禁止静默使用未校验二进制。

### 6.3 Shell 后端扩展

建议扩展 `shell_exec`，而不是新增 `bash_exec`：

```json
{
  "command": "...",
  "cwd": ".",
  "timeout": 60,
  "backend": "auto|cmd|bash"
}
```

Windows 默认值保持 `auto=cmd`。Bash 启动建议使用非交互、不读取启动脚本的方式，并固定受控环境变量：

- `MSYSTEM=MSYS`；
- `CHERE_INVOKING=1`；
- 受控 `HOME`、`TMPDIR`、`TMP`、`TEMP`；
- 不继承项目级 shell 初始化；
- 明确 Windows PATH 与 MSYS2 PATH 的优先顺序；
- 明确 `cygpath` 和参数转换策略；
- UNC 工作目录默认拒绝，直到有独立验收。

Bash 运行时只提供命令语义，不提供安全隔离。工作区边界、审批、Hook、Job Object、超时和输出限制继续由 walle 负责。

### 6.4 搜索后端扩展

将外部搜索抽象为“后端适配器”，但保持现有 `grep` 工具契约：

```text
grep(pattern, path, glob, engine=auto|rg|ugrep)
```

约束：

- `auto` 保持当前 rg 优先和 Go 回退。
- ugrep 只在显式选择时启用。
- 普通模式继续使用 Go regexp 校验。
- PCRE2、压缩和归档搜索使用独立能力标签与资源限制。
- 输出统一为 `文件:行号:内容`，并保留截断和失败说明。
- 外部搜索仍只用于普通主工作区。

### 6.5 截图附件链路

建议流程：

```text
Composer「添加截图」
  → 原生截图/窗口枚举
  → 区域选择与标注窗口
  → 本地预览 + 评论
  → StageAttachment
  → 附件草稿
  → 正常发送
```

实现要点：

- 截图必须由用户主动触发。
- 捕获前说明将截取的范围；多显示器时明确 monitor/window。
- 标注在本地完成，支持矩形、箭头、画笔、文字、编号、马赛克、撤销和颜色选择。
- 发送前显示原图预览和最终标注结果。
- 复用附件大小、数量、格式、SHA-256 和模型视觉能力校验。
- 取消截图不创建附件；关闭会话或丢弃草稿按现有附件回收规则处理。
- 不把截图 Base64、窗口标题或评论写入日志和轨迹。
- 贴图窗口独立实现，不阻塞附件发送。

### 6.6 CUA helper 协议

建议最小协议：

```text
observe_apps
observe_windows(app_ref)
observe_state(app_ref, window_id, include_screenshot)
screenshot(app_ref, window_id, frame_id?)
perform(action, target, app_ref, window_id, state_id, frame_id?)
stop(reason)
```

业务请求和回执按操作携带以下字段。先完成版本与能力协商；选窗/列表不要求已有目标，纯预览可仅有单窗口流引用，执行动作则必须复核应用与窗口。`stop` 只依赖已认证的控制会话与租约代次，不等待工具调用或要求有效画面。

- `requestId`；
- `conversationId`、`runId`、工具调用 ID；
- `appRef`、`windowId`；
- `stateId`、`frameId`；
- `actionId`；
- `actionSent` / `dispatchStatus`；
- `stateSyncStatus`；
- 固定错误码；
- `retry: reobserve|retry|never`。

安全要求：

- IPC 认证和单次请求身份；
- 同一时刻只允许一个控制器租约；
- helper 以普通用户权限运行；
- 用户停止、权限撤回和应用退出时终止 helper；
- 坐标目标必须绑定当前帧；
- 元素目标必须绑定当前状态；
- 动作结果未知时先观察；
- 禁止子智能体、后台任务和远程入口调用；
- 禁止在权限拒绝后切换 Shell、AppleScript、PowerShell 等技术绕过。

### 6.7 通用覆盖层协议

Kimi 的浏览器覆盖层可抽象为 walle 通用覆盖层。建议请求结构：

```text
OverlayRequest
  requestId
  conversationId / runId
  kind: approval | question | goal_review | browser_confirm | cua_confirm
  anchor: workspace root + path/range，或 monitor/window bounds
  title / description
  actions[{ id, label, style, requiresConfirm }]
  fields[{ id, type, label, required }]
  preview / target identity
  closeOn
```

回执包含：

```text
OverlayReceipt
  requestId
  actionId
  values
  renderedAt
  closedAt
  closeReason: submitted | cancelled | escaped | superseded | target_lost
```

约束：

- 请求身份由服务端签发，前端不能伪造权限。
- 锚点失效、目标窗口关闭或会话切换时关闭覆盖层并返回固定原因。
- 迟到回执不得覆盖新请求。
- 覆盖层只收集用户输入，不直接执行工具。CUA 的 `cua_confirm` 仅用于指示目标和引导用户返回主窗口，回执不能批准桌面动作。
- 所有状态通过生成绑定和 `StreamEvent` 同步，不使用私有全局桥接。

### 6.8 供应链与更新

将现有 rg/fd 清单升级为统一运行时清单，逐步覆盖：

- ripgrep/fd；
- 可选 ugrep；
- 可选 Windows Bash；
- CUA helper；
- 未来终端和 SSH 组件。

发布流程必须输出：

- 版本与平台矩阵；
- 文件级 SHA-256；
- 来源 URL；
- 许可证与 NOTICE；
- 构建脚本输入摘要；
- 签名 manifest；
- 更新与回滚说明。

## 7. 安全与隐私边界

### 7.1 不可突破的红线

- Bash、ugrep、CUA、终端不得绕过 `ExecuteGuarded`、审批、Hook、工作区和操作证据。
- 不得将截图、AX 树、剪贴板、窗口标题或用户评论写入应用日志和 `run_events`。
- 不得把 Node addon、DLL 或第三方 EXE 放进 Go 进程加载。
- 不得默认以管理员权限运行任何 helper。
- 不得在完全访问模式中自动开放 CUA、持久终端或桌面动作。
- 不得把路径转换、IPC 命名空间或 helper 进程当作操作系统沙箱。

### 7.2 风险分级建议

| 能力 | 建议风险 |
|---|---|
| 截图捕获与本地标注 | 中；用户主动触发，发送前预览 |
| Bash 非交互命令 | 高；与 `shell_exec` 同级 |
| ugrep 普通文本搜索 | 低，但仅普通主工作区 |
| ugrep 压缩/归档搜索 | 中；限制解压资源 |
| CUA 列表、AX 树、窗口截图 | 中；可能读取敏感 UI |
| CUA click/type/key/paste/drag | 高；逐次审批 |
| 持久终端 | 高；独立会话授权和急停 |
| 提权 | 独立高风险入口，默认不提供 |

### 7.3 失败与结果未知

- 命令未启动、非零退出、超时、取消和结果未知必须区分。
- CUA `actionSent=true` 时不得自动重放非幂等动作。
- 截图失败、窗口丢失、帧过期和权限拒绝必须有固定错误码。
- helper 崩溃或 IPC 断开时停止当前动作，不切换到其他自动化技术。
- 结果未知的高风险动作按工程契约进入相应核验流程，不伪装成功。

## 8. 分阶段实施建议

### P0：基础运行时与截图链路

1. 建立统一运行时清单、完整性校验和能力探测。
2. 为 `shell_exec` 增加可选 Bash 后端，默认保持 cmd。
3. 扩展 Shell 操作键和计划验证项，绑定 backend 与运行时摘要。
4. 实现用户主动截图、区域标注、预览和 `StageAttachment` 接入。
5. 完成 CUA helper 技术验证：统一能力协议、IPC 认证、普通权限与停止边界；Windows 先验证 UIA，macOS 验证辅助功能与录屏授权，Linux 分别验证 X11、Wayland 选窗边界。

### P1：高级搜索、只读 CUA 与覆盖层

1. 增加显式 ugrep 后端和资源限制。
2. 按平台开放 CUA 选窗、只读控件或窗口画面；提供小瓦状态、停止入口与不发送输入的分步指导（专项 P1–P2）。
3. 实现通用覆盖层协议，先用于审批和计划问答。
4. 增强 `ProgressToolGroup`、`ExecutionTimeline` 和 `ModelPicker` 的能力/运行时状态展示。

### P2：受审批桌面动作、浏览器与终端

1. 通过目标复核、接管与急停验收后，分项开放 CUA 单步动作和多步协作，每步重新审批与核验（专项 P3–P4）。
2. 实现浏览器控制与覆盖层，支持人工接管。此处指受审批的通用操作，区别于现有的 [WebView2 用户浏览](browser-control-design.md)和拟议的[隔离页面验收](browser-automation-design.md)；本地测试授权不能用于操作用户网页。
3. 评估 ConPTY 内嵌终端，独立高风险授权。
4. 评估 SSH 远程工作区，使用 Go 实现并补齐主机密钥策略。

### P3：发布与自动更新

1. 完成签名 manifest、哈希校验、原子替换和回滚。
2. 将 Bash、ugrep、CUA helper 纳入发布矩阵。
3. 完成 Windows 真机验收和其他平台编译/运行边界验证。

## 9. 验收标准

### 9.1 Bash 后端

- [ ] 未选择 Bash 时，Windows 命令仍由 `cmd.exe` 执行，行为不变。
- [ ] Bash 运行时缺失、摘要不符或架构不匹配时拒绝启动，不回退到未校验 PATH 二进制。
- [ ] Bash 不读取项目或用户启动脚本。
- [ ] Bash 经过审批、Hook、工作区校验、Job Object、超时和输出限制。
- [ ] `cmd` 与 Bash 的同名命令不会合并为同一操作键。
- [ ] 计划验证项绑定 backend 和运行时摘要。
- [ ] UNC、符号链接、Junction 和路径转换有明确测试。
- [ ] 停止 Run 可终止 Bash 进程树。

### 9.2 截图附件

- [ ] 截图由用户主动触发，支持区域、窗口和多显示器选择。
- [ ] 标注、评论、撤销和预览在本地完成。
- [ ] 取消截图不产生附件。
- [ ] 截图通过 `StageAttachment` 进入现有草稿和发送事务。
- [ ] 附件大小、数量、格式和模型视觉能力校验不变。
- [ ] 日志、轨迹和事件不包含截图字节、窗口标题或评论。
- [ ] 贴图窗口关闭不影响聊天附件。

### 9.3 CUA

- [ ] 按[专项设计](computer-use-design.md) §7.2 分别验收 Windows、macOS 双架构、Linux X11 与 Wayland；未通过的能力不开放，交叉编译不代表原生行为已验证。
- [ ] 观察和分步指导不发送输入；小瓦不直接审批或持有 CUA 权限。
- [ ] 动作绑定 app/window/state/frame 身份。
- [ ] 帧过期、窗口替换或状态失效时失败关闭。
- [ ] `actionSent=true` 时先观察，不自动重放。
- [ ] 同一时刻只有一个控制器租约。
- [ ] 用户停止、权限撤回或应用退出可终止 helper。
- [ ] 子智能体、后台、计划、目标和远程入口无法调用 CUA。
- [ ] 权限拒绝后不切换其他自动化技术。
- [ ] 不读取或记录与当前任务无关的窗口内容。

### 9.4 搜索

- [ ] 默认搜索仍使用现有 rg/Go 路径。
- [ ] ugrep 只有显式选择时启用。
- [ ] 普通 `grep` 仍使用 Go regexp 语义。
- [ ] PCRE2 和归档搜索有独立开关与资源上限。
- [ ] 解析失败、无匹配和超时可区分。
- [ ] 外部进程仍只用于普通主工作区。

### 9.5 供应链与更新

- [ ] 每个原生运行时都有版本、架构、文件哈希、来源和许可证。
- [ ] 启动时校验完整性，损坏时拒绝执行。
- [ ] 更新 manifest 有签名，产物哈希匹配。
- [ ] 更新失败可回滚，默认不提权。
- [ ] 第三方 NOTICE 与源码义务得到满足。

## 10. 明确不做的事

- 不复制 Kimi/ZCode 的 Electron、ASAR 或 Node addon 到 walle。
- 不直接捆绑 `elevate.exe`。
- 不用 ZCode ripgrep 14.1.1 替换 walle 的 15.0.0。
- 不用 ugrep 替换默认 `grep`。
- 不引入第二套 Node keyring。
- 不为图片处理引入 libvips，除非现有 Go 能力被证明不足。
- 不把 `node-pty` 或 `ssh2` 直接当作 walle 插件。
- 不把 generic updater 配置当作完整签名更新方案。
- 不让 CUA、Bash 或终端绕过现有 Guard、Approval、Hook 和结果证据。

## 11. 待决策项

1. 是否在 Windows 便携包中默认携带约 16.36 MiB 压缩体积的 Bash 运行时，还是仅作为可选下载/用户配置。
2. 独立 CUA helper 的实现语言与各平台原生桥接方式待 P0 验证；需同时考虑现有跨平台构建、macOS 签名与权限归属、Linux 桌面后端差异和随包更新。
3. 截图捕获使用 Wails 能力、Windows API 还是跨平台库；需要明确多显示器和权限边界。
4. 通用覆盖层是否新增 Wails 多窗口 Service，以及现有事件契约需要哪些兼容新增。
5. 是否需要新增 `internal/runtime` 包；若新增，先更新包结构细则。
6. 自动更新的签名密钥、发布渠道和回滚策略由谁维护。

## 12. 参考文件

### 第三方资源

- Kimi：`F:\soft\kimi-code\Kimi Code\resources\windows-bash\source-manifest.json`
- Kimi：`F:\soft\kimi-code\Kimi Code\resources\desktop-dist\browser-control.html`
- Kimi：`F:\soft\kimi-code\Kimi Code\resources\desktop-dist\browser-overlay.html`
- Kimi：`F:\soft\kimi-code\Kimi Code\resources\desktop-dist\screenshot\index.html`
- Kimi：`F:\soft\kimi-code\Kimi Code\resources\desktop-dist\pin\index.html`
- Kimi：`F:\soft\kimi-code\Kimi Code\resources\desktop-dist\capture-host\index.html`
- ZCode：`F:\soft\ZCode\resources\tools\ripgrep\.bundle-meta.json`
- ZCode：`F:\soft\ZCode\resources\tools\ugrep\.bundle-meta.json`
- ZCode：`F:\soft\ZCode\resources\tools\cua-helper\runtime-manifest.json`
- ZCode：`F:\soft\ZCode\resources\glm\packages\zcode-cua-plugin\docs\computer-use.md`
- ZCode：`F:\soft\ZCode\resources\glm\packages\zcode-cua-plugin\scripts\computer-use-client.mjs`

### walle 实现

- [Shell 工具](../internal/tools/builtin/shell_exec.go)
- [Windows 受管 Shell](../internal/tools/builtin/shell_managed_windows.go)
- [受管进程](../internal/tools/process.go)
- [工具守卫](../internal/tools/guard.go)
- [外部搜索](../internal/tools/builtin/external_search.go)
- [Grep 工具](../internal/tools/builtin/grep.go)
- [附件 Service](../internal/services/chat_attachments.go)
- [附件存储](../internal/storage/attachment_store.go)
- [搜索工具设计](search-tools.md)
- [聊天附件设计](chat-attachments-design.md)
- [完全访问设计](full-access-design.md)
