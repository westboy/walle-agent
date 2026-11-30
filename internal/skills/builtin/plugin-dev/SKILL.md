---
name: plugin-dev
description: 插件开发规范：create_tool/test_tool/register_tool 协议、参数 schema 写法、各 runtime 注意事项。在创造模式下创建任何工具插件前必须先加载本技能。
triggers:
  - 创建工具
  - 做个工具
  - 插件
  - create_tool
---

# 插件开发规范

在创造模式下，按以下流程创建工具插件：

## 三步流程（缺一不可）

1. **create_tool**：生成 `plugin.json` + 入口脚本（staging 状态，仅当前会话）
2. **test_tool**：用样例参数试运行。失败时阅读错误输出，修复脚本后重新 create
3. **register_tool**：用户审批后固化到用户插件目录，所有会话可用

## 插件协议

- 脚本从 **stdin** 读取参数 JSON（`json.load(sys.stdin)` / `JSON.parse` 等）
- 向 **stdout** 写一行结果 JSON：`{"output": "..."}` 或 `{"error": "..."}`
- 不要在 stdout 打印调试信息（会被当作结果）；调试写 stderr
- 脚本必须可重复执行、无副作用假设；文件操作限定用户工作区

## 参数 schema

- `parameters` 是 JSON Schema object：每个参数写 `type` + `description`
- 必填参数列进 `required`；可选参数给 `default` 并在脚本内处理缺省

## runtime 选择

- 数据处理/文本转换优先 `python3`（用户机通常是 Anaconda Python）
- 需要 npm 生态时用 `node`
- 简单命令用 `sh`（Windows 上退化为 cmd，避免使用）

## 命名

- 插件名：小写字母/数字/下划线，表达功能（如 `csv_to_json`、`word_count`）
- description 写清楚"做什么 + 何时用"——模型据此决定调用时机

## 安全红线

- 不生成访问网络下载未知代码、删除文件、修改系统配置的脚本
- 不生成读取密钥/凭据的脚本
- 生成的插件默认 high 风险级：test_tool 与 register_tool 都会触发用户审批，这是正常流程，向用户说明即可
