# M7：Agent 内部任务清单

## 1. 目标

为 walle Agent 增加 Run 内持久化的任务清单，用于拆解多步骤工作和跟踪状态。同一 Run 在上下文压缩后可用 `TaskList` 重新读取进度。

Agent 通过工具维护工作项，对话界面按来源 Run 只读展示。计划、Goal 和后台任务分别沿用各自的业务记录，不另设 `Work` 聚合。任务中心继续管理后台任务和调度。统一运行归属设计以来源 `PlanID`（含版本）、`GoalID` 或 `TaskID` 关联各次 Run，工作项按本次 Run 归属。

## 2. 数据模型

迁移 `0013_work_items.sql` 新增 `work_items`：

- `id`：工作项 ID。
- `conversation_id`：父级会话 ID，仅用于归属和级联删除。
- `run_id`：任务清单作用域，每个 Run 一份独立清单。
- `subject`：主题。
- `description`：详细描述。
- `active_form`：进行中时向用户展示的文本。
- `status`：`pending / in_progress / completed`。
- `created_at / updated_at`：创建与更新时间。

工作项是业务记录，在 Run 结束或应用重启后保留，并随会话删除。工作项和诊断轨迹分别存储，关闭轨迹落盘时仍可保存工作项。旧工作项保留在原 Run，新执行使用新的 Run ID 和独立清单。

## 3. Agent 工具

标准模式注册以下工具：

- `TaskCreate`：在当前 Run 创建工作项，返回 `task.id`。
- `TaskList`：返回当前 Run 工作项摘要。
- `TaskGet`：返回当前 Run 指定工作项完整详情。
- `TaskUpdate`：更新状态、主题、描述或进行中显示文本；`status=deleted` 删除工作项。

工具通过 `tools.RunContext.RunID` 隔离清单，跨 Run 访问返回不存在。子智能体使用独立 Run，因此其预设移除任务清单工具，避免产生父 Run 不可见的工作项。

## 4. 验收

- 重新打开数据库后，原 Run 的工作项仍保存在原 Run ID 下，新 Run 的工具只能读取自己的清单。
- 使用另一 Run 的工作项 ID 查询、更新或删除时返回不存在，旧数据保持原样。
- Agent 可在多步骤工作中创建、查询和更新任务清单。
- 对话按有权读取的来源 Run 查询工作项，以创建时间及 ID 稳定排序。历史 Run 可从原对话查阅。
- 关闭诊断轨迹后，工作项的 `completed` 状态仍能持久化并在重启后查到。
