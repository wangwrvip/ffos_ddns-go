# ffos_ddns-go 详细设计总览

更新日期：2026-12-23

## 模块索引

| 模块 | 文档 | 核心职责 |
| --- | --- | --- |
| Web服务与接口 | [README](Web服务与接口/README.md) | ffos 监听、HTTP 路由、JSON API、静态页面托管、优雅退出 |
| 配置与存储 | [README](配置与存储/README.md) | 配置结构、校验、密钥脱敏/合并、原子持久化 |
| IP检测 | [README](IP检测/README.md) | 网卡与 URL 两种方式获取 IPv4/IPv6 并校验 |
| DNS同步与调度 | [README](DNS同步与调度/README.md) | 定时调度、变化判断、4 家服务商适配、日志与状态 |
| 前端页面 | [README](前端页面/README.md) | ffos 子路径内的原生页面与交互 |

## 共享约定

- **语言与依赖**：Go 1.22+，仅使用标准库；前端为原生 HTML/CSS/JS，不依赖外部 CDN。
- **环境变量**：
  - `FFOS_APP_SOCKET`：Unix socket 路径，优先级最高；
  - `FFOS_APP_PORT`：未设置 socket 时监听 `127.0.0.1:<PORT>`，默认 `18090`；
  - `FFOS_APP_CONFIG_DIR`：配置目录，配置保存为 `config.json`；未设置时本地回退到 `./.ffos-dev/config`；
  - `FFOS_APP_DATA_DIR`：预留给后续持久化运行数据，首期不写文件。
- **监听约束**：只能监听 Unix socket 或 `127.0.0.1`，不得绑定公网地址。
- **路径约束**：页面资源与 API 请求全部使用相对路径，适配 ffos 的 `/apps/<id>/` 子路径与 `X-Forwarded-Prefix`。
- **鉴权**：不做应用内登录；复用 ffos 网关注入的 `X-Ffos-User` / `X-Ffos-User-Id` 做日志记录。
- **错误模型**：HTTP API 统一返回 `{"error":{"code":"...","message":"..."}}`；内部函数以 `error` 返回并携带可读原因，调用链按边界记录日志。
- **密钥处理**：`config.json` 中明文保存（权限 0600）；API 响应统一脱敏；日志与错误信息不得出现密钥。
- **符号状态**：本文档中的函数、类型与文件路径均为设计约定，尚未实现（待实现）；实现落地后需同步更新本文档与「修改日志」。
