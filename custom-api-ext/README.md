# custom-api-ext（官方渠道样板）

`manifest.id = custom-api`。将自定义 OpenAI 兼容端点作为 ww3 渠道插件，支持多 Provider 实例；每个实例由用户配置独立的渠道标识、`base_url` 和 `api_key`。插件由 core 按请求拉起，独立进程通过 stdio JSONL IPC 通信，不直接依赖其他渠道或拦截器插件。

## 获取与构建

**本插件源码与 gateway、core、loopguard-hook 同属[主项目仓库](https://github.com/wild-work3/wild-work3)的一个 Go module**，不是单独的插件仓。克隆主项目后，在 module 根目录运行：

```bash
bash build.sh                          # 构建主仓四个可执行文件，插件产物在 dist/custom-api-ext[.exe]
go build -o dist/custom-api-ext.exe ./custom-api-ext   # Windows 上只构建本插件
```

只构建本插件无需检出其他独立插件仓；`--zip` 打包由主仓 `build.sh` 完成。运行时由 core 通过 `call --data <dir>` 调用，凭据及日志留在插件数据目录，**不要**放进版本安装目录。命令选项以 `dist/custom-api-ext.exe --help` 为准；自测如 `dist/custom-api-ext.exe manifest` 和 `dist/custom-api-ext.exe ping --help` 均无需真实上游请求。

## 相关仓库

- [主程序 wild-work3](https://github.com/wild-work3/wild-work3)：本插件的源码仓，含 gateway/core 与构建脚本。
- [协议契约 ww3-protocol](https://github.com/wild-work3/ww3-protocol)：[插件接口](https://github.com/wild-work3/ww3-protocol/blob/main/docs/PLUGIN_PROTOCOL.md)、[对话流式契约](https://github.com/wild-work3/ww3-protocol/blob/main/docs/IPC_CHAT.md)、[CLI 契约](https://github.com/wild-work3/ww3-protocol/blob/main/docs/PLUGIN_CLI.md)。构建本插件不依赖此仓的 Go module。
- [插件市场 ww3-ext-registry](https://github.com/wild-work3/ww3-ext-registry)：插件注册文件；手动安装亦可使用。
- [契约验证工具 ww3-conformance](https://github.com/wild-work3/ww3-conformance)：独立自检 CLI，可选使用，构建本插件不依赖它。
