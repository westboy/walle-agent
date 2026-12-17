# 任务执行风险控制与续作验收记录

> 日期：2026-12-17  
> 工作目录：`F:/developer/git/walle-agent/.worktrees/task-execution-risk-control`  
> 设计：`docs/superpowers/specs/2026-12-17-task-execution-risk-control-design.md`

## 1. 工程验证

以下命令均在该工作目录执行，退出码为 0：

- `WALLE_INSECURE_MEM_KEYRING=1 go test ./...`：全部 Go 包通过。
- `go build ./...`：通过。
- `go vet ./...`：通过。
- `pnpm --dir frontend test`：Vitest 58 个文件、284 项测试通过，Node 18 项测试通过。
- `pnpm --dir frontend build`：类型检查和生产构建通过。
- `scripts/build.sh`：Windows amd64、Darwin amd64、Darwin arm64、Linux amd64 的 GUI 与 CLI 共 8 个产物构建通过。
- 本次变更 Go 文件执行 `gofmt -l`：无输出。
- `git diff --check`：无空白错误。

Windows 密钥库相关测试使用项目已有的 `WALLE_INSECURE_MEM_KEYRING=1` 测试模式，未访问真实凭据。

## 2. Windows 原生测试程序

分别用 `go test -c` 生成并直接运行 Windows 原生测试 EXE：

- `bin/agent-task-execution.test.exe`：Shell 超时返回模型、高风险未知停止、冲突与重启恢复全部通过。
- `bin/storage-task-execution.test.exe`：0038 升级、模型驱动新尝试、高风险一次性重试全部通过。
- `bin/builtin-task-execution.test.exe`：真实命令超时、零/非零退出回执、安全执行目录全部通过。

0038 升级用例确认：普通 Shell 历史 `unknown` 不转为人工核验，扩展未决操作保留 legacy 核验，原始 Evidence 不丢失，相同操作键可登记新尝试。

## 3. Windows 桌面端到端

使用 `bin/walle-windows-amd64.exe` 和隔离的 `.task-acceptance-data` 数据目录，配置仅监听 `127.0.0.1` 的模拟模型，未访问外部模型服务。

实际执行链路：

1. 创建绑定目录的对话，模拟模型请求 `ping -n 3 127.0.0.1`，超时 1 秒。
2. 高风险审批弹窗出现，包含命令、项目、目录和工具身份，不包含 Run ID。
3. 用户点击“允许一次”，真实 Shell 超时并收尾。
4. 模拟模型随后返回“模型已处理命令超时，任务继续完成。”
5. 对话以“已结束”收尾，没有“继续执行”或“已生效 / 未生效 / 允许重试”决策卡片。
6. 最新桌面摘要显示“执行命令 · 1 次调用 · 1 项命令超时”。

首次请求因本地模拟供应商未配置占位密钥而在模型准入阶段失败，未进入 Shell；补齐测试密钥后完成上述链路。该失败与本次 Shell 行为无关。

## 4. 场景覆盖

| 场景 | 证据 | 结果 |
| --- | --- | --- |
| Shell 零退出与非零退出返回模型 | 原生工具与 Engine 测试 | 通过 |
| 普通 Shell 超时不进入任务核验 | 原生 Engine 测试与桌面端到端 | 通过 |
| 审批弹窗无 Run ID | 桌面实际窗口与 Vitest | 通过 |
| 超时后模型继续、无通用继续卡 | 桌面实际窗口 | 通过 |
| 超时摘要使用用户向文案 | 最新桌面实际窗口与 Vitest | 通过 |
| 已知命令可再次执行 | 存储与文件写入回归 | 通过 |
| 不同 `cwd` 和工具版本区分操作身份 | 操作键单元测试 | 通过 |
| 普通 `unknown` 保留审计 | Engine 与桌面执行摘要 | 通过 |
| 高风险未知保留人工决策与一次性重试 | 原生 Agent、存储测试 | 通过 |
| 用户取消与权限边界 | 既有取消、撤回及冲突回归 | 通过 |
| 重启不自动重放 | 原生冲突恢复与存储回归 | 通过 |
| 默认界面无原始 Evidence | Vitest 与桌面任务呈现 | 通过 |
| 旧库升级与历史数据保留 | 原生 0038→0039 迁移测试 | 通过 |

## 5. 未单独执行的桌面人工场景

- 在桌面窗口逐项手动执行零退出、非零退出和不同 `cwd` 命令；这些场景已由原生工具与存储测试覆盖。
- 在桌面窗口手动制造进程崩溃、外部部署和支付操作；恢复与显式高风险策略由原生测试覆盖，未连接真实生产环境。
- 浅色主题与窄窗口的视觉检查；本次审批和摘要功能在默认深色、1440×900 窗口验证，组件级测试另行通过。

这些未执行项不作为已通过事项声明。
