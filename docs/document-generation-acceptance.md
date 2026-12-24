# 文档生成平台验收记录

2026-12-23 · 对应实施阶段 M-1/M-2/M0/M1-1/M1-2/M2/M3/M4 文档收口与 Python 可选后端 · 配套[详细设计](document-generation-design.md)、[Python 后端设计](python-document-backends-design.md)

## 1. 构建身份

| 项目 | 值 |
|---|---|
| 基线提交 | `f4f6eb2b11c4d9c3264f7595b3ac12cf862e44d8` |
| 工作区 | 未提交的文档生成实施改动；不存在对应 commit SHA |
| 操作系统 | Windows 11 Pro x64（内部版本 26300） |
| Go | 1.26.0 |
| Wails | v3.1.0 |
| 前端 | Vue 3 + Vite 8.4.4；`frontend/dist` 已由生产构建生成 |
| 构建命令 | `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o .cache/document-generation-m4/walle.exe .` |
| CLI 构建命令 | `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o .cache/document-generation-m4/walle-cli.exe ./cmd/walle` |
| GUI SHA-256 | `B39E017E76BB75952C999A5CDF6844969277BA2B4FE142F833E492F2E65E3006` |
| GUI 大小 | 69,246,976 字节 |
| CLI SHA-256 | `5A1F31255CA28B0A19E6FC34059193E523D3430D50EDF576AE1CC24DC4A6389E` |
| CLI 大小 | 65,811,456 字节 |

上述 EXE 是原生 Windows 构建产物，不是 `wails dev`。按用户要求未运行 `scripts/build.sh`，因此未执行其搜索工具打包与安装器暂存步骤。

## 2. 自动检查结果

| 检查 | 结果 | 说明 |
|---|---|---|
| `gofmt -l .` | 通过 | 输出为空 |
| `go build ./...` | 通过 | Windows 当前平台全包构建 |
| `go vet ./...` | 通过 | 无告警 |
| `go test ./...` | 通过 | 含 docgen、tools、app、agent E2E、services、storage、workitem、rag（含附件任意文件抽取/交付/复核回归） |
| `pnpm --dir frontend build` | 通过 | `vue-tsc --noEmit` 与 Vite 生产构建 |
| `pnpm --dir frontend test` | 通过 | 85 个文件、542 个 Vitest 用例、23 个 Node 用例 |
| Wails 绑定生成 | 通过 | 二次生成幂等；语义 diff 为 `fileservice.ts` 新增 3 个方法（21 行）与 `storage/models.ts` 新增 `delivery` 字段（4 行，来自附件任意文件支持） |
| 四平台 `CGO_ENABLED=0 go build ./...` | 通过 | windows/amd64、darwin/amd64、darwin/arm64、linux/amd64；非 Windows 使用 `-tags purego` |
| FreeBSD services 编译 | 通过 | `CGO_ENABLED=0 GOOS=freebsd GOARCH=amd64 go build -tags purego ./internal/services/...` |
| Windows CLI 冒烟 | 通过 | `.cache/document-generation-m4/walle-cli.exe --help` 正常输出用法并退出 0 |
| `go test -race ./internal/docgen` | 未执行 | 本机没有 `gcc`/`clang`，无法编译 `runtime/cgo`；不计为通过 |
| Python AST 语法 | 通过 | `python -I` 解析 `reportlab_pdf.py`、`pptx_backend.py` 成功；不执行下载文件或工作区脚本 |
| Python 模块探测 | 受限 | 本机 `python` 可执行，但 `reportlab=false`、`pptx=false`；未自动安装依赖，真实渲染未验证 |
| ReportLab 图表调色板 | 通过 | dataviz light 模式校验 8 个系列色无 FAIL；低对比色通过数据表与直接标签满足 relief |
| Python fake runner/集成测试 | 通过 | 探测、`-I`、隔离布局、缓存失效、取消/超时、错误脱敏、PPTX 结构自验与工具交付链路由 Go 测试覆盖 |
| `scripts/build.sh` | 未执行 | 用户明确要求暂缓；未标记为通过 |

## 3. Windows 原生 EXE 真机验收

以下 17 项均**未验证**。当前执行环境为非交互式 Agent 会话，无法操作原生 Wails 窗口、选择系统保存对话框、启动 Word/WPS/LibreOffice/PowerPoint、切换预设与审批档位，或收集真实模型/会话/任务/Run ID。构建成功与自动化测试通过不能替代这些真机结论。

| # | 场景 | 结果 | 未验证原因 |
|---|---|---|---|
| 1 | 中文 Word 报告打开 | 未验证 | 需要原生窗口、真实模型与 Word/WPS |
| 2 | Markdown / HTML 渲染与面板预览 | 未验证 | 需要原生窗口与真实模型 |
| 3 | Excel 公式、精度与数据类型 | 未验证 | 需要 Excel/WPS 与真实模型 |
| 4 | PDF 正常路径 | 未验证 | 需要 LibreOffice、PDF 阅读器与真实模型 |
| 5 | PDF 无后端与显式降级 | 未验证 | 需要无 LibreOffice 的 Windows VM 或专用验收装配 |
| 6 | 卡片打开、另存与定位 | 未验证 | 需要系统默认程序、保存对话框与 Explorer |
| 7 | 卡片与撤销/diff 边界一致性 | 未验证 | 需要原生窗口与真实模型 |
| 8 | 覆盖保护与同名冲突 | 未验证 | 需要原生窗口、Office 占用场景与真实模型 |
| 9 | 外部篡改与交付证据恢复 | 未验证 | 需要原生窗口、外部编辑器与真实模型 |
| 10 | 先失败后重试与熔断边界 | 未验证 | 需要可控故障注入与真实模型 |
| 11 | 审批档位与“记住”一致性 | 未验证 | 需要交互式审批窗口 |
| 12 | 完全访问模式回归 | 未验证 | 需要桌面完全访问授权流程 |
| 13 | 关闭诊断轨迹与重启恢复 | 未验证 | 需要原生 EXE 重启与历史数据 |
| 14 | 计划模式与只读预设隔离 | 未验证 | 需要原生窗口切换预设 |
| 15 | 窄栏、长文件名、暗色与键盘焦点 | 未验证 | 需要窗口缩放、暗色与键盘操作 |
| 16 | ReportLab PDF 排版、中文字体与图表 | 未验证 | 本机未安装 `reportlab` 模块；需要安装后的受控环境、PDF 阅读器与视觉核对 |
| 17 | PPTX 版式、图片、字体与 PowerPoint 打开 | 未验证 | 本机未安装 `pptx` 模块；需要安装后的受控环境、PowerPoint/WPS 演示打开与视觉核对 |

每项后续实测必须补齐：构建 commit SHA、EXE SHA-256、构建命令、隔离 `WALLE_DATA_DIR`、模型/端点、会话/任务/Run ID、OS 与 Office/WPS/LibreOffice 版本、磁盘文件哈希/大小、调用日志与截图路径、执行日期、通过/未通过结果。未实测项不得标记为通过。

## 4. 平台能力边界

- Windows：打开与定位已实现，持句柄身份复核与格式白名单由自动化测试覆盖；真实 ShellExecute/Explorer 行为仍待真机验证。
- macOS/Linux：一键打开与定位明确拒绝，避免外部启动器重新解析路径时跟随并发替换的 symlink/Junction；另存导出可用。
- 文档渲染、PDF 转换、公式与 OOXML 结构已由单元测试和包级自验覆盖；Word/WPS/LibreOffice 的实际排版、字体、域更新与兼容性未验证。
- Python 可选后端的隔离执行、错误分类、缓存失效、PDF/PPTX 交付链路与 PPTX OOXML 结构自验已由 fake runner 与集成测试覆盖；ReportLab 与 python-pptx 的真实渲染、中文字体、图表视觉、进程回收与 PowerPoint/LibreOffice/PDF 阅读器打开均未验证。
- 消息交付卡片采用紧凑主行与「更多操作」菜单，长文件名显示 basename、完整路径保留在提示中；该视觉布局已通过组件测试与生产构建，原生窗口下的实际视觉效果仍待真机确认。
