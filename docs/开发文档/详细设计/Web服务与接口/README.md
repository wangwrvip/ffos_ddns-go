# Web服务与接口 模块详细设计

更新日期：2026-12-23

## 模块概述

负责进程启动、ffos 监听环境变量解析、HTTP 路由与中间件、JSON API、静态页面托管和优雅退出。对应实现文件规划为 `server/main.go` 与 `server/http.go`（待实现）。

## 职责与边界

- 负责：读取 `FFOS_APP_SOCKET` / `FFOS_APP_PORT` 并监听；注册 API 与静态文件路由；解析/限制请求体；JSON 编解码与统一错误信封；把配置变更与手动同步转交调度器；信号处理。
- 不负责：配置校验细节（配置与存储）、IP 探测（IP检测）、服务商请求与定时逻辑（DNS同步与调度）。
- 相邻模块：调用 配置与存储、IP检测、DNS同步与调度；托管 前端页面 的 `ui/` 目录。

## 接口定义

以下符号均为**待实现**（规划于 `server/main.go`、`server/http.go`）：

```text
main()
  参数：无（解析环境变量与信号）
  返回：无；监听失败、配置路径非法时记录日志并以非 0 退出码退出
  错误码：进程退出码 0（正常关闭）/1（启动失败）

newHandler(cfgStore *ConfigStore, sched *Scheduler, logs *LogBuffer, uiDir string) http.Handler
  参数：cfgStore 配置存储；sched 调度器；logs 日志缓冲；uiDir 前端目录（应用工作目录下 "ui"）
  返回：挂载全部路由的 http.Handler
  错误码：无

writeJSON(w http.ResponseWriter, status int, v any)
  参数：w 响应；status HTTP 状态码；v 可 JSON 序列化对象
  返回：无（设置 Content-Type: application/json; charset=utf-8 与 Cache-Control: no-store 后写入）
  错误码：无（序列化失败时写 500 错误信封）

writeError(w http.ResponseWriter, status int, code, message string)
  参数：status HTTP 状态码；code 机器可读错误码；message 用户可读说明（不得含密钥）
  返回：无，响应体 {"error":{"code":"...","message":"..."}}
  错误码：无

readJSON(w http.ResponseWriter, r *http.Request, dst any) error
  参数：w 响应（用于 MaxBytesReader）；r 请求（限制 Body ≤ 1 MiB）；dst 目标指针
  返回：nil 解码成功；否则返回错误（超限、非法 JSON 或尾随内容）
  错误码：无

listenFromEnv() (net.Listener, error)
  参数：无（读取 FFOS_APP_SOCKET / FFOS_APP_PORT）
  返回：Unix socket 或 127.0.0.1 端口的监听器；端口非法/创建目录失败返回错误
  错误码：无

runWithContext(ctx context.Context) error
  参数：ctx 控制服务生命周期（信号上下文或测试上下文）
  返回：正常关闭返回 nil；监听/服务异常返回错误
  错误码：无
```

### HTTP 路由

| 方法与路径 | 请求 | 成功响应 | 错误 |
| --- | --- | --- | --- |
| `GET /api/health` | 无 | `200 {"status":"ok"}` | — |
| `GET /api/config` | 无 | `200 {"config": <脱敏 Config>}` | `500 internal_error` |
| `PUT /api/config` | 完整 `Config` JSON（密钥可为空或 `"******"`） | `200 {"config": <脱敏 Config>}`；保存后更新调度器并强制同步一次 | `400 invalid_json` / `400 validation_failed`；`500 internal_error` |
| `GET /api/interfaces` | 无 | `200 {"interfaces":[{"name":"eth0","addresses":["192.168.1.2","2409:..."]}]}` | `500 internal_error` |
| `POST /api/sync` | 无或 `{}` | `202 {"accepted":true}`（异步触发强制同步） | `500 internal_error` |
| `GET /api/status` | 无 | `200 StatusResponse`（见数据结构） | `500 internal_error` |
| `GET /api/logs` | 无 | `200 {"logs":[LogEntry...]}`，最新在前，最多 100 条 | `500 internal_error` |
| `DELETE /api/logs` | 无 | `204` 无响应体 | `500 internal_error` |
| `GET /` 与其他非 `/api/` 路径 | 无 | 静态文件（`uiDir/index.html`、`ui/app.js`、`ui/style.css` 等） | `404` |

- 未知 `/api/*` 返回 `404 {"error":{"code":"not_found","message":"接口不存在"}}`。
- 不支持的方法返回 `405 {"error":{"code":"method_not_allowed","message":"不支持的请求方法"}}`。
- API 响应统一 `Cache-Control: no-store`；API 不得返回 `AccessKeySecret` 明文。
- 请求处理不记录请求体；日志中只记录方法、路径、状态码、耗时与 `X-Ffos-User`（若存在）。

## 数据结构

```text
StatusResponse
  Running         bool             // 调度器是否在运行
  IntervalSeconds int              // 当前同步间隔（秒）
  LastRunAt       string           // 最近一轮开始时间，RFC3339；未运行为空串
  NextRunAt       string           // 下一轮计划时间，RFC3339；未运行为空串
  Providers       []ProviderStatus // 每个服务商最近一次同步状态

ProviderStatus
  ID        string // ProviderConfig.ID
  Name      string // ProviderConfig.Name
  Provider  string // 服务商标识
  LastRunAt string // 该服务商最近处理时间，RFC3339
  OK        bool   // 该服务商本轮是否全部成功
  IPv4      string // 最近成功检测到的 IPv4，可空
  IPv6      string // 最近成功检测到的 IPv6，可空
  Message   string // 最近失败摘要或成功摘要，不含密钥

LogEntry
  Time    string // RFC3339（JSON 输出）
  Level   string // info | warn | error
  Message string // 日志文本
```

## 流程

1. **启动**：
   - `context.WithCancel` + `signal.NotifyContext(SIGINT, SIGTERM)`；
   - `cfgStore := NewConfigStore()`；`cfg, err := cfgStore.Load()`；若 `err != nil` 记录错误并以 `DefaultConfig()` 继续启动（不覆盖坏文件，等待页面重新保存）；
   - 创建 `LogBuffer`（上限 100）与 `Scheduler`，启动调度协程；
   - `newHandler(...)`；按 `FFOS_APP_SOCKET` → `FFOS_APP_PORT` → `127.0.0.1:18090` 选择监听：
     - Unix socket：创建父目录、删除残留 socket 文件、`net.Listen("unix", path)`；
     - TCP：`net.Listen("tcp", "127.0.0.1:"+port)`，端口必须是 1–65535；
   - `http.Server` 设置 `ReadHeaderTimeout=5s`、`ReadTimeout=15s`、`WriteTimeout=30s`、`IdleTimeout=60s`，记录实际监听地址。
2. **保存配置**：`PUT /api/config` 读取 JSON（≤1 MiB）→ `MergeSecrets(req, current)` → 补齐空 ID（`GenerateProviderID`）→ `ValidateConfig` → `Save` → `sched.UpdateConfig(cfg)`（重设间隔并触发强制同步）→ 返回 `MaskSecrets(cfg)`。
3. **手动同步**：`POST /api/sync` 调用 `sched.Trigger(true)` 后立即返回 `202`。
4. **优雅退出**：收到信号后 `http.Server.Shutdown(ctx 5s)`；调度器随 context 停止并等待当前轮结束（最多 5 秒）后退出。

## 依赖

- 标准库：`context`、`encoding/json`、`errors`、`fmt`、`io`、`log`、`net`、`net/http`、`os`、`os/signal`、`path/filepath`、`strconv`、`strings`、`syscall`、`time`。
- 同项目模块：配置与存储、IP检测、DNS同步与调度、前端页面。

## 测试要点

- 监听选择：设置 `FFOS_APP_SOCKET` 时创建并监听 Unix socket（连接成功）；设置 `FFOS_APP_PORT` 时仅监听 `127.0.0.1`；非法端口启动失败。
- 路由与状态码：健康检查、配置读写、接口列表、状态、日志、同步、清空日志；未知 API 404、错误方法 405。
- 错误处理：非法 JSON、超 1 MiB 请求体、校验失败、内部错误均返回统一错误信封且不泄露密钥。
- 保存流程：掩码密钥保留旧值；新配置生成 ID；保存触发强制同步。
- 优雅退出：SIGTERM 后停止 HTTP 与调度并正常返回。

## 修改日志

| 日期 | 版本 | 说明 |
| --- | --- | --- |
| 2026-12-23 | 0.1.0 | TASK-001：实现 `server/main.go`、`server/http.go`（ffos 监听、全部 API 路由、静态托管与优雅退出）并通过测试 |
