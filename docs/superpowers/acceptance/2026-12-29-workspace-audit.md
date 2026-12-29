# 2026-12-29 工作区代码审计与提交记录

## 范围与结论

- 起始基线：`9923da878e08`，审阅当时工作区的已跟踪改动与功能性未跟踪源码。
- 范围：Codex OAuth/Responses、凭据分块、订阅计量、应用启动与 MCP 生命周期、托盘图标、伙伴动效、聊天文件链接、滚动跟随、文件写入参数兼容及配套文档。
- 结论：本轮发现的代码提交阻塞项已修复并补充回归；相关源码与文档按模块完成本地原子提交，不推送远端。
- 原有 `.tmp-*`、补丁、异常命名文件等未跟踪内容不属于本轮交付，保留原状，不加入提交，也不批量删除。
- 本记录是代码审计及自动化验证证据，不等同于真实 ChatGPT 账号或各平台 GUI 发布验收。

## 已修复问题

| 问题 | 修复与回归 |
| --- | --- |
| 退出与迟到的刷新/登录提交互相覆盖 | 刷新网络请求与本地认证提交分离；登录、目录提交和撤销共享 Provider 认证门控；撤销准入即取消在途登录并推进代次；迟到成功/永久失败均复核原代次 |
| 异步账户切换/退出未及时复核授权 | 登录提交、撤销准入和永久失效更新后立即刷新注册表并调用应用注入的授权复核回调 |
| 启动恢复重新启用停用账户 | 保留原启用状态；已有 ready 账户刷新目录同样保留停用选择；revoking/revoked 优先清理凭据，不恢复为登录态 |
| 首次登录失败后无重试入口 | 登录失败/取消终态释放面板状态并刷新账号列表；迟到轮询按 attempt 归属校验；临时轮询失败静默重试 |
| 账户页泄露原始后端错误 | 主动操作使用统一中文错误清洗；补充 SQL、TLS、网络、URL 和 Windows 路径清洗断言 |
| 同值凭据重写复用仍在使用的分块 | 每次写入独立随机代次；清单与完整分块读写/轮换/删除串行化；覆盖同值轮换与并发读取 |
| ToolCall done 事件重复发送 ID/name | 只补齐未公布的元数据和未分片参数，防止 Eino 汇总得到重复调用标识 |
| 删除账户失败时回滚到撤销前 ready 状态 | 撤销后重新取得安全快照，删除回滚只能恢复已撤销状态；加入真实仓储测试 |

主要新增回归位于：

- `internal/provider/codex_auth_lifecycle_test.go`
- `internal/provider/codex_responses_test.go`
- `internal/secret/keychain_test.go`
- `internal/services/config_service_test.go`
- `frontend/src/components/settings/CodexAccountPanel.test.ts`
- `frontend/src/composables/taskPresentation.test.ts`

## 最终自动化验证

下表命令均在仓库根目录实际执行，除特别注明外退出码均为 0。

| 命令 | 结果 |
| --- | --- |
| `go build ./...` | 通过 |
| `go vet ./...` | 通过 |
| `go test ./...` | 所有包通过；部分未受影响包使用 Go 测试缓存 |
| `pnpm --dir frontend build` | 类型检查与生产构建通过 |
| `pnpm --dir frontend test` | 134 个 Vitest 文件、961 项测试通过；另 23 项 Node 测试通过 |
| 变更 Go 文件 `gofmt -l` | 48 个变更 Go 文件检查无输出 |
| `git diff 9923da878e08 HEAD --check` | 已提交差异无空白错误；暂存前也逐批检查 |
| `wails3 generate bindings -ts -d .walle/audit-bindings` | Wails 3.1.0 生成 32 个文件，与现有 `frontend/bindings` 按换行规范化比较无差异；临时输出随后清理 |
| `F:\soft\Git\bin\bash.exe scripts/build.sh` | 四目标打包通过，包含本地 rg/fd 资源、清单与 zip 校验文件 |
| `F:\soft\Git\bin\bash.exe -c "WALLE_SKIP_FRONTEND_BUILD=1 bash scripts/build.sh"` | 最终源码修改后再次完成四目标 GUI/CLI 打包，复用已验证的生产前端 |
| `bin\walle-cli-windows-amd64.exe --help` | Windows CLI 帮助入口冒烟通过 |

四目标为 `windows/amd64`、`darwin/amd64`、`darwin/arm64`、`linux/amd64`，共 8 个 GUI/CLI 可执行产物，位于被忽略的 `bin/`；CLI 默认不进入 zip。

最终 Windows 产物 SHA-256：

- GUI `bin/walle-windows-amd64.exe`：`a762e8f2e63b626df713a200665fc8e3ee12f988c7c999691ed835050a080a11`
- CLI `bin/walle-cli-windows-amd64.exe`：`b7feff22f29a95fce4ec297b880bda0053149abb668c66b19e3ef61ba5fbe542`

产物是在提交前构建的，因此构建信息仍记录当时的 Git 基线；不能据此冒充最终提交版本的正式发行包。

执行过程中的无效命令没有计为通过：首次 `bash scripts/build.sh` 因 bash 不在 PATH 启动失败，之后根据 `where.exe git` 定位同一 Git 安装的 Bash 成功执行；最初带单引号的 `-run 'TestCodex'` 在 Windows 下未选中测试，已改用不带引号的命令及后续完整包测试。未跟踪文档首次暂存检查发现行尾空白，修正后检查通过。暂存分拆先检查并纠正了零上下文补丁位置，不曾提交错位版本。

## 本地提交

| 提交 | 内容 |
| --- | --- |
| `2b6ad3b5` | 明确 provider 包职责，规则独立提交 |
| `642eae04` | 安全分块保存大凭据与测试密钥环隔离 |
| `a6b15976` | Codex 账户认证、Responses、订阅计量及审计修复 |
| `05d7e1b7` | MCP 与轨迹维护后台启动及生命周期隔离 |
| `fb8b5cc8` | 系统托盘预缩放与 Windows HICON 轮廓测试 |
| `330cf86b` | 伙伴状态动效与隐藏窗口暂停 |
| `4164bc47` | 聊天相对文件链接在工作区打开 |
| `f86cfd39` | 流式换行时同步底部跟随 |
| `3c1d6a8e` | 空 oldText 占位兼容 |
| `99c087da` | README 精简与启动指引 |

本审计记录另以文档提交保存。

## 保留的验证边界

- 前端构建仍有大分包、循环依赖与无效动态导入警告；测试中出现本地 3000 端口连接拒绝日志，但测试命令返回 0。这些不应被描述为已经消除。
- 本轮未进行真实 ChatGPT 账户授权、官方端点兼容性或真实 Windows Credential Manager 集成测试；认证与并发回归使用本地 mock、真实 SQLite 和隔离内存凭据存储。
- Windows HICON 自动测试通过不等于各 DPI/溢出面板的视觉验收；伙伴动效帧率、真实 WebView 交互、macOS/Linux 原生运行及启动 P95 基准尚未验证。
- 未运行竞态检测器，不以普通并发回归冒充 `go test -race` 结果。
- 未推送远端；未创建发布版本；不把交叉编译成功表述为跨平台真机验收通过。
