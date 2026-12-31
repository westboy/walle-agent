# walle 工程契约索引（条款索引 / 关键词索引）

> 本文件是工程契约的导航索引：A 段按主题定位条款，B 段按关键词检索。

## A. 条款索引（按主题）

- 依赖与版本治理：工程契约 §1（包管理器 §1.1 / 项目工具链识别 §1.3）
- 复用优先（禁止重复实现）：工程契约 §2
- 代码组织与命名：工程契约 §3（Go 命名 §3.2 / 前端命名 §3.3 / 注释 §3.4）
- 错误处理：工程契约 §4（错误链 §4.1 / 用户可见错误 §4.2 / 应用日志与故障诊断 §4.3）
- 存储：工程契约 §5（迁移 §5.1 / 参数化 §5.2 / 数据目录执行权 §5.3 / 项目与会话工作区 §5.4 / 计划与结果证据 §5.5 / 右侧审阅 §5.6 / 会话任务、单 Run 推进与失败归属 §5.7 / 对话进度与工具批次 §5.8 / 会话用量、上下文与输出速度 §5.9 / 运行环境与项目上下文 §5.10 / 宿主机 CLI 能力探针 §5.11）
- 事件契约（StreamEvent 冻结 §6.1 / 绑定生成 §6.2 / 计划变更通知 §6.3 / 会话任务变更通知 §6.4 / 对话进度通知与回查 §6.5 / 会话指标通知与回查 §6.6 / 上下文压缩临时状态通知 §6.7）：工程契约 §6
- Wails 应用（服务注册与领域边界 §7.1 / 启动顺序 §7.2 / 停机顺序 §7.3 / 绑定生成 §6.2）：工程契约 §6、§7
- 测试：工程契约 §8（分层 §8.1 / 测试价值 §8.2 / 命名 §8.3 / 会话任务与单 Run 推进验收 §8.4 / 对话进度及工具批次验收 §8.5 / 会话指标验收 §8.6 / 界面改动一致性与闭环 §8.7）
- 静态检查与完成标准：工程契约 §9（提交前检查 §9.1 / 变更完成标准 §9.2 / 验证证据 §9.3 / 桌面分发与运行资源 §9.4）
- 安全红线与会话级完全访问：工程契约 §10（通用禁令 §10.1 / 会话授权与撤回 §10.2）
- Git 提交规范：工程契约 §11
- **标准包结构：package-structure.md**

## B. 关键词索引（用于检索）

- [扩展与知识库包职责](package-structure.md#3-包职责与禁止) / plugin / ptc / mcp / rag / artifact / browser / browser/webview2poc / WebView2 主链路 / WebView2 原生表面 / 浏览器标签页 / task / trajectory
- 禁止重复实现 / eventbus / InferTool / provider.Registry
- 包结构 / internal / services / agent / tools / storage / eventbus / events
- 命名 / {Xxx}Service / {Xxx}Repo / {Xxx}DTO / {Xxx}Engine / {Xxx}Manager
- 错误 / fmt.Errorf %w / errors.Is / 哨兵错误 / ErrorPayload / 分类链与诊断链分离 / DiagnosticCause / 禁止多哨兵 Unwrap 合并 / cleanUserFacingError / 后台刷新失败静默 / 错误摘要单份呈现
- 应用日志 / Zap / run_id / observed_at / 根因错误文本 / 错误链 / 调用栈 / 完全访问终态诊断 / 文件滚动 / 日志降级 / 脱敏（§4.3、§10）
- 迁移 / migrations / schema_migrations / 只追加
- 对话输入队列 / 立即插话 / steer / SubmitChatInput / ChatQueueManager / 前台预留 / steer batch / 队列持久化 / 队列附件归属 / 重启暂停（§5.12）
- SQL / 参数化 / 事务 / repo
- StreamEvent / 冻结 / 只增不改 / 向后兼容
- 绑定 / wails3 generate bindings / frontend/bindings / 禁止手改
- Wails / main.go / 服务注册 / 启动顺序 / 崩溃恢复
- 测试 / 单元测试 / E2E / mock OpenAI / fake 模型 / WALLE_DATA_DIR / 禁止反射 private
- 会话任务 / 工作项 / workitem / TaskCreate / TaskList / TaskGet / TaskUpdate / 单 Run 分段 / 手动继续 / 检查点 / 待核验 / 旧清单迁移 / Windows 真机验收 / 写前拒绝 / 路径大小写与分隔符归一 / 自动替代 / 显式纠正 / 失败归属 / 接受失败 / 同键熔断 / 不打断不等于不展示 / MaxIterations 内部化 / 请求重试 / 安全重入 / Retry-After / Shell 同键自动结算 / 无进展熔断 / 熔断进展复位 / 最新 Run 熔断窗口 / 收尾失败码白名单 / 领域准入拒绝 / operation_evidence 分类与四必要证据边界 / operation_evidence_not_started / operation_evidence_unconfirmed / operation_finish / ErrTaskInvalidInput / 非冲突写前拒绝不阻塞完成 / 子代理与 Hook 回执隔离 / 子任务 UI 摘要与模型摘要分离 / subagent_end status 与 failureCode / provider_timeout 仅限模型超时 / provider_tls / model_route_changed / plan_read_only / context_load_failed / run_prepare_failed / 失败码文案前后端同口径
- 完成证据 / 保留临时路径 / `.walle-stage.patch` / `.walle/` / 交付指纹 / 变更卡片 / 撤销入口 / `TaskComplete` 副作用封口 / 在途副作用 / 新 Run 重新认领
- 空对话复用 / 新建对话作用域 / 当前激活对话所属项目 / 独立对话区 / CreateOrReuseEmpty / 每个作用域最多一个空对话 / 复用刷新模型与预设 / 事务内复用与创建
- 工作区恢复 / 内容漂移 / 目录身份 / scope_changed / workspace_changed / workspace_inspection_failed / evidence_stale / 基线重建 / 过期回执 / 写冲突操作级恢复 / 局部重放 / 终态统一核对 / retry_authorized / 写冲突授权重试 / RetryOf 单次消费 / unverified 仅允许 accepted_failure / OperationResolutions 与 DecideTaskOperation 不变量 / 外部格式化基线漂移 / 同路径局部重放免工作项 / 写后读取交付核验
- 对话进度 / 消息分段 / 工具批次 / 逻辑位置 / 修订 / 旧消息 / 诊断轨迹缺失或过期 / 长任务与右侧工作区验收 / 展示降级不取消执行 / ProgressConflict 降级 / 参数 JSON 前置校验 / 批次归属未核实不执行交模型
- 诊断轨迹 / 默认本地记录 / 显式事件白名单 / 不持久化 delta 与 thinking / 未知事件默认拒绝 / 完全访问工具详情 / 明确凭据脱敏 / 90 天保留期 / 每批最多 500 条 / 无用户开关 / 显式维护命令 / dry-run / 一致性备份 / keyset checkpoint / 受保护旧 Run
- 思考持久化 / 有序 thinking 单一事实来源 / raw thinking 兼容路径 / 重叠重放 / thinking_fallback / 未 seal / 异常终止边界 / 不进入模型上下文
- 会话用量 / 上下文窗口 / 请求尝试 / TTFT / TPS / 缓存 / 计量归属 / 费用覆盖
- 上下文压缩状态 / context_compression_status / running / earlyEvents / 临时 UI 提示
- 计划 / plan / PlanID / plan_versions / runs / PreparedRun / 基线 / 只读 / 确认 / 认领 / 中断恢复
- 右侧工作区 / Git diff / 当前工作区变更 / 产物版本 / 来源 Run / 跨会话归属
- 文档生成 / docgen / document_render / DocumentIR / WorkbookIR / LibreOffice / GUI 另存导出
- go build / go vet / go test / pnpm --dir frontend build / pnpm --dir frontend test / gofmt / scripts/build.sh / 跨平台编译 / resources/frontend / resources/bin / version.json / 平台 zip
- 项目工具链 / packageManager / lockfile / cwd / shell_exec / 命令前置校验 / 验证证据
- 运行环境 / 项目简报 / build info / ldflags / debug.ReadBuildInfo / project.contextEnhancements / token 预算 / dirty N+ / project_map / 截断覆盖与 offset 续查 / 主工作区与只读附加根 / 完全访问不扩大路径但按预设开放 / follow_links / 缓存新鲜度 / 目录指纹 / 计划只读观察 / 后台探索 / project.mapPersistToWorkspace / .walle/context / schema_version / workspace_key / 原子替换 / stale / project.mapExperiment / A/B / project_context_runs
- 宿主机能力 / hostprobe / CLI 探针 / exec.LookPath / 固定版本命令 / unknown / available / unavailable / degraded / 启动异步探测 / 工作区绑定补探 / Shell 执行前检查 / GetHostCapabilities / RefreshHostCapabilities
- 界面一致性 / 整体复核 / 多轮迭代 / 已验证基线 / 不变约束 / 根因修正 / 真实环境验收 / 禁止局部打补丁 / 禁止反复切换
- 安全 / Keychain / 日志脱敏 / 根因诊断 / ResolvePath / workspace / 审批链 / Hook 超时
- 只读附加工作区 / rootId / 目录身份 / Junction / 符号链接 / 普通聊天只读工具
- 完全访问权限 / 三档审批 / 首次确认 / 会话复用 / 无固定到期 / 全部有效工具免逐次审批 / 六类宿主 grant / 动态工具交集 / 稳定身份版本 / 执行型 Hook 快照 / 子智能体派生 grant / 可信读取 / 递归撤回 / 进程树 / 无定时轮询
- Git / Conventional Commits / type / scope / 原子提交 / 禁止 --no-verify / 禁止 force push
