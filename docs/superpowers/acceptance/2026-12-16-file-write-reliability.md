# 文件编辑可靠性验收记录

- 日期：2026-12-16
- 平台：Windows amd64，Go 1.26.0
- 工作区：`fix/file-write-reliability`
- 基线：`4a84fbb` 加本变更全部未提交修改
- 验证方式：真实 Go 测试、真实 Engine + SQLite + 工具守卫 + 审批、Windows 原生测试 EXE、全目标打包

## 全量检查

| 命令 | 结果 |
| --- | --- |
| `go build ./...` | 通过 |
| `go vet ./...` | 通过 |
| `WALLE_INSECURE_MEM_KEYRING=1 go test ./internal/...` | 全部包通过 |
| `cd frontend && npm run build` | 通过 |
| `cd frontend && npm test` | 40 个测试文件、190 个 Vitest 测试及 17 个 Node 测试通过 |
| `bash scripts/build.sh` | Windows GUI/CLI、Darwin amd64/arm64、Linux amd64 共 8 个产物成功 |
| `git diff --check` | 通过；仅有既有 LF→CRLF 提示 |

`gofmt` 已对全部修改的 Go 文件逐一检查，无输出。全仓 `gofmt -l main.go cmd internal` 仍有大量既有格式债务，未做无关全仓换行迁移。

## Windows 原生场景

| 场景 | 结果 |
| --- | --- |
| 首次 LF `oldText` 替换 CRLF | Run done、任务 completed、快照 1 条 |
| 原文错误后纠正 | 拒绝回执保留，后续同路径成功并显式替代后任务 completed |
| 误传 append 后去掉参数 | 不被错误去重，合法替代后任务 completed |
| 换行等价多处 | 写入前拒绝，纠正后完成，未发生误改 |
| 512 KiB 内容扩展超限 | 写入前拒绝，纠正后成功并保留可撤销快照 |
| CRLF/LF 重放同一插入 | 第二次 duplicate，文件只插入一次 |
| 同工作项同路径、不同路径、不同工作项替代 | 只有同工作项同路径且成功 resolution 晚于失败时才允许结算 |
| 成功先登记后完成 / 成功先完成再拒绝 | 前者允许，后者拒绝，证明替代按 resolution 顺序而非 rowid |
| 数据库关闭重开 | 新语义键和历史键均继续阻止重放 |
| 同键拒绝重试 | 复用操作 ID，resolution 保留 failed → retry_rejected → succeeded |
| CRLF 边界、混合换行、孤立 CR、多字节、重叠匹配 | 全部通过 |
| Windows Junction 越界 | `ErrOperationScope`，外部文件未修改 |
| 写冲突后 `file_read` 再写 | 仍停止，不解除冲突 |
| 缺失可信回执、Opaque、致命组合 | 不恢复；日志不误记为 Debug rejected |
| 写后证据保存失败 | 保留 `ErrOperationEvidence` 与底层原因 |
| 非 Git 工作区完成后撤销 | 通过，原文恢复 |

## 原生产物

- `bin/walle-windows-amd64.exe`  
  SHA-256：`d2ca63b9d25b9aac14451d849885826be9da401199b19c52724ffd84fea41880`
- `bin/walle-cli-windows-amd64.exe`  
  SHA-256：`08cfecbd60d88961db8fe577850747b579ef8f48cfaf4c0eff0ca4a1f4d23ad6`

## 复核

审查者首次提出 6 个 Important 问题，修复后复核提出替代顺序的剩余边界。已移除 `rowid` 限制，并增加“成功先登记后完成允许、成功先完成再拒绝拒绝”的双向测试。最终全量测试与上述原生场景均通过。
