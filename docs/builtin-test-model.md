# 内置真实模型

walle 随二进制提供一个真实可用的 OpenAI 兼容模型，用于开箱测试会话、流式输出、工具编排和设置页链路。该模型会发起真实网络请求并产生上游费用，不是本地模拟器。

## 配置来源

- 配置文件：`internal/provider/builtin/models.json`
- 打包方式：Go `embed`，随 GUI 与 CLI 二进制编译
- 协议：`openai-compatible`
- 默认供应商 ID：`walle`
- 默认模型 ID：`step-5`
- 默认端点：`https://api.stepfun.com/step_plan/v1`
- 模型元数据：`Step 5`，上下文/输入上限 1000000，输出上限 65536，支持 tools、vision、reasoning，默认推理强度 `max`

`models.json` 只保存非秘密的模型元数据，schema 为版本 2。解析器启用严格字段检查，文件中出现 `apiKey`、Token 或其他未知字段时会拒绝初始化。

## 密钥注入

真实 API Key 不写入 Git，也不写入 `models.json`。`scripts/build.sh` 从环境变量读取 Key，并通过 Go `-ldflags -X` 注入 `walle-agent/internal/provider.builtinAPIKey`：

```bash
WALLE_BUILTIN_API_KEY='your-test-key' bash scripts/build.sh
```

Windows PowerShell：

```powershell
$env:WALLE_BUILTIN_API_KEY = "your-test-key"
bash scripts/build.sh
```

开发构建未注入 `-ldflags` 时，也支持通过运行时环境变量 `WALLE_BUILTIN_API_KEY` 提供 Key。构建脚本拒绝包含空白字符的 Key，避免破坏 `-ldflags` 参数。

> 构建期注入只能防止 Key 进入 Git，不能防止用户从二进制中提取。该能力仅用于测试或受控内部分发；对外发行时应改为用户自带 Key 或服务端代理，并定期轮换测试 Key。

## 启动行为

1. 生产 GUI 与 CLI 入口通过 `app.Options.EnableBuiltinModels=true` 启用初始化。
2. 首次启用时读取内置 JSON，校验版本、供应商 ID、端点、协议和模型目录。
3. 供应商不存在时写入数据库，默认启用；构建或运行时未提供 Key 时跳过初始化，应用仍正常启动。
4. Key 写入系统 Keychain，不进入 SQLite、日志、轨迹或前端 DTO。
5. 已存在同 ID 的真实供应商时完全保留用户配置，不覆盖名称、端点、模型、启用状态或 Key。
6. 初始化完成后写入 `provider.builtin_models_seeded_v1` 设置标记。
7. 用户删除内置供应商后，标记仍保留，后续启动不会自动恢复；历史会话保留，但继续调用旧模型会失败。

项目不迁移或修复旧版模拟模型记录，也不修复旧版初始化标记；已有初始化标记仍按原语义阻止重复播种，当前数据库不会被启动逻辑修改。

## 调用链路

内置供应商与普通 `openai-compatible` 供应商走同一条 Registry 链路：

- `Generate` 调用 `/chat/completions` 非流式接口；
- `Stream` 调用 SSE 流式接口；
- 连接测试发送最小真实请求；
- 完全访问模型使用固定端点和凭据修订快照，不允许重定向。

## 验证

- `internal/provider/builtin_test.go` 覆盖首次播种、重复启动、用户删除、已有配置保护、内置 Step 5 元数据对齐和禁止内嵌 Key。
- `internal/provider/test_model_test.go` 使用 `httptest` OpenAI 兼容服务验证真实 HTTP 请求、Authorization、模型 ID、流式响应、连接测试和完全访问快照。
- `internal/app/builtin_model_test.go` 验证生产装配入口会初始化真实内置供应商，并可作为默认模型选择。
- 隔离数据目录真实冒烟：`walle::step-5` 返回 `OK`，数据库存在启用的 `openai-compatible` Provider，并写入 `provider.builtin_models_seeded_v1`。
