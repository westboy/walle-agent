# 计划状态卡验收记录

## 实现范围

- 输入区上方新增紧凑计划状态卡，覆盖确认中、待启动、实施中、实施未启动和已中断状态。
- 确认与 Run 认领后发布 `plan_changed`，认领事务同步递增计划修订号。
- `confirmed + pending` 期间每秒兜底刷新，页面隐藏时暂停。
- Git 基线采集改为批量查询并增加统一超时，保留确认前与启动前两次安全复核。
- 增加确认复核、认领事务和 Engine 启动的安全耗时日志。

## 自动化验证

- `go build ./...`、`go vet ./...`、`WALLE_INSECURE_MEM_KEYRING=1 go test ./...` 通过。
- 前端生产构建、64 个 Vitest 文件/322 个测试及 18 个 Node 测试通过。
- `gofmt -l`、`git diff --check` 通过。
- `scripts/build.sh` 生成 8 个跨平台产物。

## 原生 Windows 验收

- 暗色 `1600×1000`、`960×600` 窄窗及右侧工作区展开场景通过截图 OCR 核对。
- 浅色主题下状态卡可见，背景、文本和边框令牌正确生效。
- 真实模型链路观测：确认中 `13ms` → 待启动 `420ms` → 实施中 `715ms`。
- “查看计划”按钮可通过 Tab 到达，Enter 后焦点落到原计划卡。
- `prefers-reduced-motion: reduce` 下旋转图标 `animation-name: none`。
- 真实模型实施完成并自动收起状态卡，验收文件内容正确。

验收证据位于 `.cache/plan-status-native-20261218/`。
