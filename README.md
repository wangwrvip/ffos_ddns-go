# ffos_ddns-go

运行在 ffos 上的独立 DDNS 应用：自动检测本机公网 IPv4 / IPv6 地址，并在地址变化时同步到域名 DNS 解析。配置与日志页面通过 ffos 应用窗口（`/apps/<id>/` 子路径）访问。

## 功能

- 支持服务商：阿里云 DNS、腾讯云 DNSPod、Cloudflare、华为云 DNS。
- 公网地址获取：网卡（自动或指定网卡）与 URL 列表（按顺序回退）；IPv6 可选匹配正则，未命中时回退首个可用地址。
- 支持 IPv4（A 记录）与 IPv6（AAAA 记录）、多服务商、多域名、可选 TTL。
- 定时同步（默认 300 秒，可配置 1–65535 秒）；保存配置后立即同步；支持手动「立即同步」。
- 地址未变化时跳过服务商 API 调用；更新失败后下一轮自动重试；单个服务商失败不影响其他服务商。
- 页面提供配置表单、网卡选择、最近同步状态、最近 100 条日志与清空日志。
- 复用 ffos 网关注入身份（`X-Ffos-User` / `X-Ffos-User-Id`），不做应用内用户名密码登录。
- 仅使用 Go 标准库与原生前端，不依赖外部 CDN 或第三方模块。

## 目录结构

```text
.
├─ manifest.json           # ffos 应用清单（id: com.ffos.ddnsgo）
├─ go.mod                  # 独立 Go module（仅标准库）
├─ icon.svg                # 应用图标
├─ Makefile                # build / test / pack / clean
├─ scripts/pack-app.sh     # 打包为 .opkg
├─ server/
│  ├─ main.go              # 启动、ffos socket/端口监听、优雅退出
│  ├─ http.go              # /api/* 路由与静态页面托管
│  ├─ config.go            # 配置结构、校验、脱敏与原子持久化
│  ├─ ip.go                # 网卡 / URL 获取 IPv4/IPv6
│  ├─ ddns.go              # 调度器、状态汇总与日志缓冲接入
│  ├─ provider.go          # 服务商接口、zone 匹配与公共签名工具
│  └─ provider_*.go        # 阿里云、腾讯云、Cloudflare、华为云适配器
├─ ui/                     # 原生页面（index.html / app.js / style.css）
├─ docs/开发文档/          # 需求、设计、测试设计与进度记忆
└─ tools/doc_kit/          # 文档检查工具
```

## 构建与测试

```bash
make test     # CGO_ENABLED=0 go test ./...
make build    # 生成 bin/server
make pack     # 生成 dist/com.ffos.ddnsgo.opkg
```

`make pack` 只打包运行必需文件：`manifest.json`、`bin/server`、`ui/`，以及存在时的 `app-key.json`、`icon.svg`；源码、文档、工具脚本与本地文件不会进入 `.opkg`。

## 本地调试

```bash
ffos-app dev . --listen 127.0.0.1:18090
# 浏览器访问 http://127.0.0.1:18090/apps/com.ffos.ddnsgo/
```

也可以直接运行：

```bash
FFOS_APP_PORT=18090 go run ./server
# 或使用 Unix socket：FFOS_APP_SOCKET=/tmp/ffos-ddns.sock go run ./server
```

## 配置与数据

- 监听：优先 `FFOS_APP_SOCKET`（Unix socket），否则监听 `127.0.0.1:$FFOS_APP_PORT`（默认 `18090`）；不会绑定公网地址。
- 配置目录：`FFOS_APP_CONFIG_DIR/config.json`，权限 0600；未设置时本地回退到 `./.ffos-dev/config/config.json`。
- 页面与 API 全部使用相对路径，适配 ffos 的 `/apps/<id>/` 子路径。
- 密钥仅在配置文件中明文保存（权限 0600）；API 返回时统一脱敏为 `******`，页面留空提交会保留原密钥。
- 日志与最近同步状态保存在进程内存中，重启后重新同步；标准输出日志同时写入服务日志。

## API 摘要

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/health` | 健康检查 |
| `GET /api/config` / `PUT /api/config` | 读取脱敏配置 / 保存配置并触发同步 |
| `GET /api/interfaces` | 获取本机网卡与地址列表 |
| `POST /api/sync` | 触发一次强制同步 |
| `GET /api/status` | 调度器与各服务商最新状态 |
| `GET /api/logs` / `DELETE /api/logs` | 查看最近 100 条日志（最新在前） / 清空日志 |

## 文档

- 需求：[REQ-001](docs/开发文档/需求分析/REQ-001-ffos-ddns-go.md)
- 概要设计：[docs/开发文档/概要设计.md](docs/开发文档/概要设计.md)
- 详细设计：[docs/开发文档/详细设计/README.md](docs/开发文档/详细设计/README.md)
- 任务计划：[TASK-001](docs/开发文档/任务列表/plans/TASK-001.md)
