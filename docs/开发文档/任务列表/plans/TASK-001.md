# TASK-001：ffos 原生 DDNS-GO 应用实施计划

更新日期：2026-12-23
状态：待开始（用户确认后执行 `python3 tools/doc_kit/doc_flow.py start --task 1`）

## 目标

在 `ffos_ddns-go` 模板上实现一个自研的 ffos 原生 DDNS 应用：Go 标准库服务 + 原生页面，支持阿里云、腾讯云（DNSPod）、Cloudflare、华为云 4 家服务商，支持网卡/URL 获取 IPv4/IPv6，定时同步、手动同步、配置持久化、状态与日志查看。

## 已确认决策

| 日期 | 决策 | 依据 |
| --- | --- | --- |
| 2026-12-23 | 实现路线：自研 ffos 原生应用，不封装/改造上游二进制 | 用户任务登记选择 |
| 2026-12-23 | 首期服务商：阿里云、腾讯云、Cloudflare、华为云 | 用户任务登记选择 |
| 2026-12-23 | 鉴权：复用 ffos 网关注入身份头，不做应用内登录 | 用户任务登记选择 |
| 2026-12-23 | IP 获取：网卡 + URL 列表（不含自定义命令） | 用户任务登记选择 |
| 2026-12-23 | 技术约束：仅 Go 标准库、原生前端、相对路径、Unix socket/127.0.0.1 | 项目模板与 ffos 契约 |

## 范围

- 包含：`REQ-001` 列出的全部包含项。
- 不包含：Webhook、Callback 服务商、自定义命令获取 IP、其他服务商、应用内登录、自动升级。

## 实施步骤

### M1 基础骨架与配置

- 改造 `manifest.json`：`id`、`name`、`version`、`description` 等改为 DDNS 应用。
- 实现 `server/config.go`：配置结构、默认值、校验、脱敏/合并密钥、原子保存（0600）。
- 实现 `server/logbuf.go`：日志环形缓冲。
- 编写 `server/config_test.go`、`server/logbuf_test.go`。

### M2 IP 检测与测试

- 实现 `server/ip.go`：网卡获取、URL 获取、IPv4/IPv6 提取、IPv6 正则筛选与回退、网卡列表。
- 编写 `server/ip_test.go`（httptest 覆盖回退/超时/错误）。

### M3 调度与服务商适配

- 实现 `server/ddns.go`：调度器、变化跳过、失败重试、强制同步、状态聚合。
- 实现 `server/provider.go` 与 4 个适配器（阿里云、腾讯云、Cloudflare、华为云），统一 zone 最长后缀匹配与记录创建/更新。
- 编写 `server/ddns_test.go` 与各 `server/provider_*_test.go`（模拟端点 + 签名固定向量）。

### M4 HTTP 服务与前端

- 实现 `server/main.go`、`server/http.go`：ffos 监听、路由、API、静态托管、优雅退出。
- 重写 `ui/index.html`、`ui/app.js`，新增 `ui/style.css`：配置表单、状态、日志、相对路径、安全渲染。
- 编写 `server/http_test.go`、`server/main_test.go`、`server/integration_test.go`。
- 更新 `tools/doc_kit/config.json` 的 `flow.test_paths`（如需要）与模块映射，保持与实际路径一致。

### M5 验证与交付

- `gofmt` / `go vet ./...` / `make test` / `go test -race ./...`（若环境支持）
- `make build`、`make pack`
- `ffos-app dev . --listen 127.0.0.1:18090` 手工验证页面与 API（无真实凭据时可先验证配置/日志/状态；真实凭据验证单独记录）
- 更新测试记录、代码检查文档、进度记忆并关闭任务。

## 验收映射

| 验收项 | 对应里程碑 | 验证方式 |
| --- | --- | --- |
| AC-1 构建/打包/页面 | M4、M5 | `make build/test/pack` 与 `ffos-app dev` |
| AC-2 配置持久化/脱敏 | M1 | `config_test.go` 与人工检查文件权限 |
| AC-3 IP 检测 | M2 | `ip_test.go` |
| AC-4 4 家服务商 | M3 | `provider_*_test.go` 与真实凭据人工验证 |
| AC-5 调度行为 | M3 | `ddns_test.go` |
| AC-6 页面与相对路径 | M4 | 静态检查与人工检查 |
| AC-7 日志 | M1、M3 | `logbuf_test.go` 与人工检查 |
| AC-8 监听/错误/退出 | M4 | `http_test.go` / `main_test.go` |
| AC-9 测试覆盖 | M1–M4 | `make test` |

## 风险与关注点

- 服务商签名实现容易出错：每个适配器需用固定测试向量 + 模拟响应验证；真实凭据验证产生的外部请求需单独记录。
- Cloudflare、华为云均需先确定 zone：用「列出 zone + 最长后缀匹配」避免引入公共后缀库，但需覆盖多级域名与分页。
- ffos 页面在 `/apps/<id>/` 子路径下运行：所有资源/API 必须使用相对路径，避免根路径 `/api`、`/static`。
- 日志与 API 响应不得泄露密钥；提交掩码/空密钥时必须保留旧值，防止误清空。
- 调度器并发与重排程需用 `-race` 验证，保证不重叠执行与安全退出。

## 文档关联

- 需求：[REQ-001](../../需求分析/REQ-001-ffos-ddns-go.md)
- 设计：[详细设计总览](../../详细设计/README.md)
- 测试设计：[测试设计](../../详细设计/测试设计/README.md)
- 审核：[文档审核报告](../res/TASK-001/文档审核报告.md)
