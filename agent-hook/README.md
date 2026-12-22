# agent-hook（官方拦截器样板）

`manifest.id = agent`，注册到 `hook` / `dashboard` / `settings` 三个插槽（插件无 `kind` 分类）。原 `loopguard-hook` 已合并进来：

1. **思考链死循环守卫**：在归一化事件流里检测重复与空转，命中后返回 `reasoning_loop` 错误；终止事件由 core 统一发出，不伪造成功结束。
2. **工具管理主面板**（`ui.main` → `index.html`）：显示所有插件的工具开关与调用台账。本插件不再声明 `check-text` 工具或 `guard.check` 方法。
3. **设置页**（`ui.settings` → `settings.html`）：防癫开关读写 `/core/config` 的 `loop_guard`（默认禁用）；sanitize 用户覆盖规则读取 `/core/config/rules` 的默认/生效规则作差，保存到该端点后调用 `/gw/rules/reload`。不把整份生效规则当用户配置回写；清空输入恢复默认。

core 为每次对话按需拉起独立进程，插件只通过 stdio 的 `hook.stream` 双向流通信；**不依赖**任何渠道插件。UI 走 `serve` 命令（回环 HTTP，由 gateway 反代 `/ext/agent/*`）；页面资源使用相对路径，配置请求走宿主 `/core/*`、`/gw/*`。独立直连插件端口时管理 API 不可用。

## 获取与构建

**本插件源码与 gateway、core、custom-api-ext 同属[主项目仓库](https://github.com/wild-work3/wild-work3)的一个 Go module**，不是单独的插件仓。克隆主项目后，在 module 根目录运行：

```bash
bash build.sh                          # 构建主仓四个可执行文件，插件产物在 dist/agent-hook[.exe]
go build -o dist/agent-hook.exe ./agent-hook           # Windows 上只构建本插件
```

只构建本插件无需检出其他独立插件仓。`--zip` 打包由主仓 `build.sh` 完成；运行时 core 使用一次性 `call --data <dir>` 进程（`call` 是唯一运行形态，`stdio` 已于 W3-65 删除）。可通过 `dist/agent-hook.exe --help` 查看全部命令与开关，`guard --help` 查看离线判定用法；离线守卫检测不需要真实上游请求。

## 相关仓库

- [主程序 wild-work3](https://github.com/wild-work3/wild-work3)：本插件的源码仓，含 gateway/core 与构建脚本。
- [协议契约 ww3-protocol](https://github.com/wild-work3/ww3-protocol)：[拦截器流契约](https://github.com/wild-work3/ww3-protocol/blob/main/docs/HOOK_PROTOCOL.md)、[插件接口](https://github.com/wild-work3/ww3-protocol/blob/main/docs/PLUGIN_PROTOCOL.md)、[CLI 契约](https://github.com/wild-work3/ww3-protocol/blob/main/docs/PLUGIN_CLI.md)。构建本插件不依赖此仓的 Go module。
- [插件市场 ww3-ext-registry](https://github.com/wild-work3/ww3-ext-registry)：插件注册文件；手动安装亦可使用。
- [契约验证工具 ww3-conformance](https://github.com/wild-work3/ww3-conformance)：独立自检 CLI；可用 `examples/agent.json` 描述文件检查 hook 契约，构建本插件不依赖它。

## 工具总线 HTTP 面（W3-96）

本插件（作为 `agent`）同时承载通用 HTTP 路由 `/tools/*`（工具目录/详情/执行）与 `/tool_downloads/*`（产物下载），
并由 gateway 按 `manifest.http_routes` 原路径反代。工具调用在 HTTP 侧被转换成对插件**普通 CLI 命令**的调用：

- manifest `tools[]` 声明工具 `id`/`description`/`params`（紧凑参数表，非 JSON Schema）等；
- 插件实现 `tool [标准开关] --command <id> -- <参数...>`：args 进、stdout 单个 JSON、退出码结束（`PLUGIN_CLI.md §2.3`）；
- 文件输入走 multipart（固定字段 `params` + 文件字段名=参数名），agent-hook 落盘后把路径作为 `--<参数名>` 传给 CLI；
- 声明 `output_file`/`output_dir` 的工具必须在 stdout JSON 里给出 `output_files` 清单，agent-hook 校验后转下载链接；
- 工具默认关闭，在「工具管理」面板（本插件主面板）逐个开启；调用（含失败/未启用）落 `<data>/stats/tool@<DAY>.jsonl` 台账。
