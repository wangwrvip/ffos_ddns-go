# IP检测 模块详细设计

更新日期：2026-12-23

## 模块概述

负责按配置获取本机 IPv4 或 IPv6 地址：支持从网卡读取地址和从公网 IP 接口 URL 获取，并对结果做协议族与合法性校验。对应实现文件规划为 `server/ip.go`（待实现）。

## 职责与边界

- 负责：枚举网卡；按网卡/正则筛选地址；按顺序请求多个 URL 并解析 IP；统一返回规范化 IP 字符串；为页面提供网卡列表。
- 不负责：同步调度、域名解析、服务商 API、日志缓冲（通过参数回调记录）。
- 相邻模块：DNS同步与调度 调用 `DetectIP`；Web服务与接口 调用 `ListInterfaces`。

## 接口定义

以下符号均为**待实现**（规划于 `server/ip.go`）：

```text
type IPFamily int
const (
    FamilyIPv4 IPFamily = 4
    FamilyIPv6 IPFamily = 6
)

DetectIP(ctx context.Context, family IPFamily, conf IPConfig, client *http.Client, logf func(level, format string, args ...any)) (string, error)
  参数：ctx 取消上下文；family 协议族；conf 来自配置的 IPConfig（Enable 不在此检查、由调用方判断）；
        client HTTP 客户端（为空时使用模块默认 5 秒超时客户端）；logf 可空，用于记录回退告警
  返回：成功返回规范化 IP 字符串（IPv4 点分十进制，IPv6 压缩形式）；失败返回可读错误
  错误码：无（error 文本面向日志与状态）

ListInterfaces() ([]InterfaceInfo, error)
  参数：无
  返回：按名称排序的已启用、非回环网卡及其地址字符串列表
  错误码：无（error 表示读取网卡失败）

extractIP(text string, family IPFamily) (string, bool)
  参数：text 为 URL 响应体文本；family 为期望协议族
  返回：提取并校验成功时返回规范化 IP 与 true；否则返回 "" 与 false
  错误码：无
```

## 数据结构

```text
InterfaceInfo
  Name      string   // 网卡名（如 eth0）
  Addresses []string // 该网卡的 IPv4/IPv6 地址（字符串，已排除回环与链路本地）
```

## 流程

1. **网卡模式（GetType=netInterface）**：
   - 调用 `net.Interfaces()`；跳过未 `FlagUp` 或 `FlagLoopback` 的网卡；`NetInterface` 非空时只保留同名网卡；按网卡名排序保证结果稳定。
   - 遍历 `Interface.Addrs()`，解析 `*net.IPNet` / `*net.IPAddr`；按 `family` 过滤（IPv4 要求 `ip.To4() != nil`，IPv6 要求 `ip.To4() == nil`）；跳过未指定、回环、多播、链路本地（`ip.IsLinkLocalUnicast()` 与 `ip.IsLinkLocalMulticast()`）。
   - IPv6 且 `IPv6Reg != ""`：编译正则（校验阶段已保证合法；此处失败按普通错误返回）；对候选地址调用 `re.MatchString(ip.String())`，取首个匹配；若一个都不匹配，调用 `logf("warn", ...)` 记录「IPv6 未匹配正则，使用首个地址」并回退首个候选地址（与飞牛 DDNS-GO 行为一致）。
   - 无候选地址时返回错误 `未找到可用的 IPv4/IPv6 地址（网卡=...）`。
2. **URL 模式（GetType=url）**：
   - 依次遍历 `URLs`；每个请求使用 `http.NewRequestWithContext` + GET，`Accept: text/plain`，`User-Agent: ffos-ddns-go/<version>`；默认客户端超时 5 秒（每次请求独立超时）。
   - 仅处理 2xx 响应；读取响应体上限 64 KiB（超过视为失败）；关闭响应体。
   - 调用 `extractIP(body, family)`：
     - IPv4：匹配 `((25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])\.){3}(25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])`，用 `net.ParseIP` 校验并确保 `To4() != nil`；
     - IPv6：匹配包含冒号的候选串 `[0-9A-Fa-f:.]{2,}`，去掉方括号后 `net.ParseIP` 校验且 `To4() == nil`；优先返回首个能解析且属于 IPv6 的地址。
   - 单个 URL 失败（网络错误、超时、非 2xx、解析不到 IP）记录错误并继续下一个；全部失败返回聚合错误（包含尝试数量与每个 URL 的主机名，不记录 query 参数）。
3. **网卡列表**：`ListInterfaces` 复用网卡遍历，返回名称与全部非回环/非链路本地地址，供页面下拉选择。

## 依赖

- 标准库：`context`、`errors`、`fmt`、`io`、`net`、`net/http`、`regexp`、`sort`、`strings`、`time`。
- 共享类型 `IPConfig` 定义在 配置与存储 模块。

## 测试要点

- `extractIP`：纯 IP、带换行/空白、HTML/JSON 包裹、IPv4-mapped IPv6、非法地址、超长文本、IPv6 带方括号。
- 网卡模式：模拟/使用 loopback 过滤、指定不存在网卡报错、IPv6 正则命中与未命中回退、排序稳定。
- URL 模式：`httptest` 模拟首个失败第二个成功、全部失败、超时、非 2xx、超大响应、上下文取消；验证只使用期望协议族。
- `ListInterfaces`：返回结果已排序且不包含回环地址。

## 修改日志

| 日期 | 版本 | 说明 |
| --- | --- | --- |
| 2026-12-23 | 0.1.0 | TASK-001：实现 `server/ip.go`（网卡/URL 获取、IPv4/IPv6 提取、正则回退与网卡列表）并通过测试 |
