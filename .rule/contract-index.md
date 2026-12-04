# walle 工程契约索引（条款索引 / 关键词索引）

> 本文件是工程契约的导航索引：A 段按主题定位条款，B 段按关键词检索。

## A. 条款索引（按主题）

- 依赖与版本治理：工程契约 §1
- 复用优先（禁止重复实现）：工程契约 §2
- 代码组织与命名：工程契约 §3（Go 命名 §3.2 / 前端命名 §3.3 / 注释 §3.4）
- 错误处理：工程契约 §4（错误链 §4.1 / 用户可见错误 §4.2）
- 存储：工程契约 §5（迁移 §5.1 / 参数化 §5.2）
- 事件契约（StreamEvent 冻结）：工程契约 §6
- Wails 应用（服务注册/启动顺序/绑定生成）：工程契约 §7
- 测试：工程契约 §8（分层 §8.1 / 测试价值 §8.2 / 命名 §8.3）
- 静态检查与完成标准：工程契约 §9
- 安全红线：工程契约 §10
- Git 提交规范：工程契约 §11
- **标准包结构：package-structure.md**

## B. 关键词索引（用于检索）

- 禁止重复实现 / eventbus / InferTool / provider.Registry
- 包结构 / internal / services / agent / tools / storage / eventbus / events
- 命名 / {Xxx}Service / {Xxx}Repo / {Xxx}DTO / {Xxx}Engine / {Xxx}Manager
- 错误 / fmt.Errorf %w / errors.Is / 哨兵错误 / ErrorPayload
- 迁移 / migrations / schema_migrations / 只追加
- SQL / 参数化 / 事务 / repo
- StreamEvent / 冻结 / 只增不改 / 向后兼容
- 绑定 / wails3 generate bindings / frontend/bindings / 禁止手改
- Wails / main.go / 服务注册 / 启动顺序 / 崩溃恢复
- 测试 / 单元测试 / E2E / mock OpenAI / fake 模型 / WALLE_DATA_DIR / 禁止反射 private
- 工作项 / workitem / TaskCreate / TaskList / TaskGet / TaskUpdate
- go build / go vet / go test / npm run build / gofmt
- 安全 / Keychain / 日志脱敏 / ResolvePath / workspace / 审批链 / Hook 超时
- Git / Conventional Commits / type / scope / 原子提交 / 禁止 --no-verify / 禁止 force push
