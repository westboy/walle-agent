# 只读附加工作区验收记录

- 日期：2026-12-16
- 平台：Windows amd64，Go 1.26.0
- 分支：`feat/additional-workspace-roots`
- 基线：`1346cf6` 加本变更
- 范围：会话级只读附加工作区、右侧文件/搜索、普通聊天只读工具

## 全量检查

| 命令 | 结果 |
| --- | --- |
| `go build ./...` | 通过 |
| `go vet ./...` | 通过 |
| `WALLE_INSECURE_MEM_KEYRING=1 go test ./internal/...` | 全部包通过 |
| `cd frontend && npm run build` | 通过 |
| `cd frontend && npm test` | 41 个测试文件、202 个 Vitest 测试及 17 个 Node 测试通过 |
| `bash scripts/build.sh` | Windows GUI/CLI、Darwin amd64/arm64、Linux amd64 共 8 个产物成功 |
| `git diff --check` | 通过；仅有既有 LF→CRLF 提示 |

## Windows 原生场景

| 场景 | 结果 |
| --- | --- |
| 未添加时 Junction 路径解析 | 拒绝，未读取外部目标 |
| 显式添加 Junction | 登记真实目标路径，source=symlink |
| 添加后绝对路径读取 | 返回附加根 ID 与根内相对路径 |
| 外部目录内文件读取、目录列举、正则搜索 | 通过 |
| 附加根 `file_write` | `ErrOperationScope + ErrWorkspaceRootReadOnly`，外部文件未修改 |
| 无附加根解析器 | 同一外部路径继续拒绝 |
| 普通聊天来源 | 注入附加根解析器，模型上下文列出已授权只读路径 |
| Goal、计划、子 Run | 不注入解析器，附加根不可用 |
| 目录替换 | 标记 invalid，拒绝访问 |
| 撤销 | 标记 revoked，拒绝新读取 |
| 数据库关闭重开 | 授权与目录身份复核通过，可继续读取 |
| 跨会话 rootId | 拒绝 |
| 未绑定会话添加 | 拒绝 |
| 同路径并发添加 | 返回同一活跃根 |
| 身份变化后重新添加 | 旧授权标记 invalid，创建新 rootId |
| 撤销后重新添加 | 保留旧 revoked 记录，创建新 rootId |
| 已关闭项目 | 列出、读取和添加附加根均返回 `ErrProjectClosed` |
| 根句柄打开后替换路径 | Windows 拒绝替换；Unix 继续读取原授权句柄 |
| 非 BMP 路径 | 含 Emoji 的目录规范化与解析通过 |
| 诊断轨迹 | 附加根工具调用标记 `OmitDiagnostics`，不记录原始参数和文件内容 |
| 诊断载荷类型 | `json.RawMessage` 输入仍按 fail-closed 处理，`tool_call` 与对应 `tool_result` 均省略 |
| Run 启动采样 | 发布首个事件前初始化诊断省略状态；Run 中撤销/失效后继续单调保留 |
| 重叠根写入 | 附加根包含主工作区时，主工作区绝对路径 `file_write` 经审批后正常执行 |
| 完全访问 Run | 不注入附加根解析器，也不产生矛盾只读提示 |
| 普通符号链接 | 当前进程缺少创建权限，测试跳过；Junction 结果不替代该项 |

## 前端覆盖

- 主根与附加根目录、文件和搜索请求隔离。
- 切换根后旧响应不能覆盖当前视图。
- 只有显式调用添加服务才创建附加根。
- 符号链接显示“链接”标识，未确认时不打开确认框或读取目标。
- 附加根禁用 Git 标签入口并显示只读说明。
- 链接确认捕获会话、根、scopeKey 和绝对路径；作用域变化后拒绝旧确认。
- 根列表迟到响应、搜索旧结果、目录折叠和撤销标签状态均按作用域隔离。
- 切换或添加附加根保留完整根列表，并选中新根。
- 主工作区文件操作同步 file store 当前根，后续读取使用主根服务。
- 消息结果、Run 结果和 Goal 证据文件入口切回主根；附加根下不接受主根撤销。
- Wails 绑定由生成器产出，包含根管理、`AtRoot` 方法和 DTO 字段。
- 前端交互由 Vitest/SSR 覆盖；未执行人工 GUI 点击验收。

## 原生产物

- `bin/walle-windows-amd64.exe`：SHA-256 `54aedf3d3e417775f1edf385ecf6bc804af370a937ab27818eaa6da50a4d2ac5`
- `bin/walle-cli-windows-amd64.exe`：SHA-256 `70dbcc58078701858afc2c5617c0d2edaf61e52ed4285df7344304339035ec5d`

## 边界

- 附加根仅用于读取和预览，不提供写入、Shell、Git、撤销、Plan、Goal、子 Run、后台或远程权限。
- 项目外写入继续使用当时版本的单轮完全访问；当前实现已改为会话级授权。
- 多根写入、快照和撤销未在本变更中实现。
