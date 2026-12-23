# 前端页面 模块详细设计

更新日期：2026-12-23

## 模块概述

提供 ffos 内嵌页面（iframe）用于配置 DDNS 服务商、IP 获取方式与同步间隔，查看同步状态与日志，并触发保存/手动同步/清空日志。对应实现文件规划为 `ui/index.html`、`ui/app.js`、`ui/style.css`（待实现，替换现有模板页面）。

## 职责与边界

- 负责：表单渲染与交互、调用相对路径 JSON API、前端基础校验与错误提示、日志/状态周期刷新、响应式与深色/浅色样式。
- 不负责：业务校验的最终判定（服务端为准）、DNS 请求、配置持久化。
- 相邻模块：通过 `api/*` 与 Web服务与接口 交互；页面由 Web服务与接口 从 `ui/` 目录托管。

## 接口定义

前端无 Go 导出符号；页面使用的 API 契约见 [Web服务与接口](../Web服务与接口/README.md)。前端函数（规划于 `ui/app.js`，均为待实现）：

```text
loadAll()
  参数：无
  返回：Promise；并行请求 api/config、api/interfaces、api/status、api/logs 并渲染
  错误码：无（失败在页面错误区显示）

renderConfig(config)
  参数：服务端返回的脱敏 Config 对象
  返回：无；重建全局间隔与服务商卡片 DOM
  错误码：无

collectConfig()
  参数：无
  返回：从表单收集的 Config 对象（密钥未修改时提交空串）
  错误码：无（前端校验失败时抛出并显示提示）

saveConfig()
  参数：无
  返回：Promise；PUT api/config，成功后用响应中的脱敏配置刷新页面
  错误码：无（HTTP 错误解析错误信封并显示 message）

refreshStatusAndLogs()
  参数：无
  返回：Promise；刷新状态与日志区域
  错误码：无

triggerSync()
  参数：无
  返回：Promise；POST api/sync 后刷新状态与日志
  错误码：无

clearLogs()
  参数：无
  返回：Promise；DELETE api/logs 后清空日志区域
  错误码：无
```

## 数据结构

页面状态对象（内存，不持久化）：
- `config`：服务端返回的脱敏 `Config`（见 配置与存储）；
- `interfaces`：`InterfaceInfo[]`（见 IP检测）；
- `status`：`StatusResponse`（见 Web服务与接口）；
- `logs`：`LogEntry[]`，最新在前。

页面文件：
- `ui/index.html`：单页骨架、表单容器、状态区、日志区；
- `ui/app.js`：状态管理、渲染、API 调用与事件绑定；
- `ui/style.css`：本地样式，支持 `prefers-color-scheme` 深色/浅色，不引用外部资源。

## 流程

1. **初始化**：DOMContentLoaded 后调用 `loadAll()`；失败时在顶部显示可关闭的错误提示。页面启动后每 5 秒（页面可见时）调用 `refreshStatusAndLogs()`。
2. **配置编辑**：
   - 全局：同步间隔输入框（number，1–65535）。
   - 服务商卡片（可添加/删除，最多 32 条）：服务商下拉（阿里云/DNSPod/Cloudflare/华为云）、名称、凭据字段（Cloudflare 仅显示 API Token；其余显示 Access Key ID 与 Secret）、TTL（0–86400，0=默认）。
   - IPv4 / IPv6 分组：启用复选框；获取方式下拉（网卡/URL）；选择网卡时显示 `interfaces` 下拉（含「自动（全部网卡）」）；选择 URL 时显示每行一个 URL 的 textarea；域名 textarea（每行一个完整域名）；IPv6 额外显示可选匹配正则输入框。
   - 密钥输入框为 `type=password`；服务端返回 `"******"` 时显示占位提示「已设置，留空保持不变」，保持空串提交由服务端沿用旧值。
   - 保存前做基础校验（间隔范围、至少一个服务商、启用协议族需域名等），最终以服务端 `PUT api/config` 校验为准。
3. **保存**：`collectConfig()` → `PUT api/config` → 成功后更新 `config`（使用响应脱敏值）并重新渲染；显示「已保存并开始同步」；失败显示错误信封的 `message`。
4. **手动同步**：点击「立即同步」→ `POST api/sync` → 提示已触发并刷新状态/日志。
5. **日志**：按最新在前渲染；级别用样式区分；文本一律通过 `textContent` 写入；「清空日志」调用 `DELETE api/logs`。
6. **相对路径约束**：所有请求使用 `api/...`（不带前导 `/`）；静态资源使用 `./app.js`、`./style.css`；不得写死域名或根路径，保证在 `/apps/<id>/` 下正确解析。

## 依赖

- 原生 HTML5、CSS3、ES2017+ 浏览器（ffos 内置浏览器/桌面 WebView 及现代浏览器）；
- 无第三方库、无构建步骤、无外部 CDN/字体/图标。

## 测试要点

- 静态检查：`fetch(`、`src=`、`href=` 中不存在以 `/` 开头的站内路径或外部 URL；不存在 `innerHTML` 写入服务端数据。
- 手工/集成（ffos-app dev）：首次打开加载配置与网卡列表；添加 4 种服务商卡片字段正确切换；保存后配置持久化；模拟错误配置显示服务端 `message`；手动同步与日志刷新；清空日志；窄屏（≥360px）布局不溢出；深色/浅色主题可读。
- 安全：日志/域名中包含 `<script>` 等内容时按文本显示；密钥输入框不回显真实密钥。

## 修改日志

| 日期 | 版本 | 说明 |
| --- | --- | --- |
| 2026-12-23 | 0.1.0 | TASK-001：实现 `ui/index.html`、`ui/app.js`、`ui/style.css`（配置表单、状态、日志、相对路径与安全渲染） |
