# DNS同步与调度 模块详细设计

更新日期：2026-12-23

## 模块概述

负责定时与手动触发 DDNS 同步：调用 IP检测、判断地址是否变化、按服务商调用 DNS API 创建或更新 A/AAAA 记录、记录日志与状态。对应实现文件规划为 `server/ddns.go`、`server/provider.go`、`server/provider_alidns.go`、`server/provider_tencentcloud.go`、`server/provider_cloudflare.go`、`server/provider_huaweicloud.go`、`server/logbuf.go`（待实现）。

## 职责与边界

- 负责：调度循环与配置变更重排程；单轮同步流程；服务商适配接口与 4 个实现；地址不变跳过、失败重试、强制同步；内存日志环形缓冲；服务商状态汇总。
- 不负责：HTTP 路由、配置校验与持久化、页面渲染、IP 检测算法（调用 IP检测）。
- 相邻模块：依赖 配置与存储（配置类型/快照）、IP检测（`DetectIP`）；向 Web服务与接口 提供 `Status()`、`Trigger()`、`UpdateConfig()`、`LogBuffer`。

## 接口定义

以下符号均为**待实现**：

```text
type DNSProvider interface {
    Update(ctx context.Context, cfg ProviderConfig, record Record) error
}

NewProvider(name string) (DNSProvider, error)
  参数：name 为服务商标识（alidns | tencentcloud | cloudflare | huaweicloud）
  返回：对应服务商适配器；未知服务商返回错误
  错误码：无

NewScheduler(cfg Config, logs *LogBuffer, client *http.Client) *Scheduler
  参数：初始配置；日志缓冲；HTTP 客户端（可为空，默认 10 秒超时）
  返回：调度器实例，内部维护最近成功记录缓存与状态
  错误码：无

(*Scheduler).Start(ctx context.Context)
  参数：ctx 取消即停止调度循环
  返回：无；阻塞直到 ctx 取消，退出前等待当前一轮结束（最多 5 秒）
  错误码：无

(*Scheduler).UpdateConfig(cfg Config)
  参数：已校验的新配置
  返回：无；原子替换配置、清空最近成功缓存、按新间隔重排程并触发一次强制同步
  错误码：无

(*Scheduler).Trigger(force bool)
  参数：force=true 表示忽略地址未变化缓存强制调用服务商；false 表示按周期规则判断
  返回：无；异步通知调度循环，待执行触发合并为一次
  错误码：无

(*Scheduler).RunOnce(ctx context.Context, force bool)
  参数：ctx；force 是否强制更新
  返回：无；内部串行执行，不与上一轮重叠
  错误码：无（所有错误写入日志与状态）

(*Scheduler).Status() StatusResponse
  参数：无
  返回：当前运行状态、间隔、上次/下次运行时间与各服务商状态副本
  错误码：无

type LogBuffer struct { ... }
NewLogBuffer(max int) *LogBuffer
(*LogBuffer).Add(level, format string, args ...any)
(*LogBuffer).Entries() []LogEntry   // 最新在前，最多 max 条
(*LogBuffer).Clear()
```

## 数据结构

```text
Record
  Type   string // "A" | "AAAA"
  Domain string // 完整域名（如 home.example.com）
  IP     string // 规范化 IP 字符串
  TTL    int    // 0 或 1–86400；0 使用服务商默认

ProviderConfig / IPConfig
  见 配置与存储 模块。

StatusResponse / ProviderStatus / LogEntry
  见 Web服务与接口 模块。
```

调度器内部状态（不持久化）：
- `lastSuccess map[string]string`：键为 `providerID + "|" + recordType + "|" + domain`，值为最近一次成功更新的 IP；用于地址未变化时跳过服务商调用。
- `status map[string]ProviderStatus`：按 ProviderConfig.ID 保存最近结果。
- `lastRunAt` / `nextRunAt`：本轮开始时间与下一轮计划时间。
- `trigger chan bool`（容量 1，合并待处理触发）：读取时若已有待处理则以 force OR 合并。
- `runMu sync.Mutex`：保证同一时刻只有一轮 `RunOnce`。

## 流程

1. **调度循环（Start）**：
   - 启动后立即执行 `RunOnce(ctx, false)`；
   - 之后阻塞在 `select`：定时器到期（按当前 `IntervalSeconds`）执行 `RunOnce(ctx, false)` 并重置定时器；收到 `trigger` 执行 `RunOnce(ctx, force)`；配置更新通过 `resetCh` 立即改用新间隔并触发强制同步；ctx 取消退出。
   - 同一轮执行期间收到的触发合并到下一次；不允许两轮并行。
2. **单轮同步（RunOnce）**：
   - 加 `runMu`；记录 `lastRunAt`；快照配置；若 `Providers` 为空记录 debug/info 后返回。
   - 对每个 `ProviderConfig`（按配置顺序）：
     - 初始化该服务商本轮状态 `OK=true`；
     - 对 IPv4（若 `IPv4.Enable`）与 IPv6（若 `IPv6.Enable`）分别：
       1. 调用 `DetectIP(ctx, family, ipConf, httpClient, logs.Add)`；失败则记录 error 与状态失败信息，跳过该协议族（保留该协议族的旧 `lastSuccess` 不变？否：保持失败状态以便下轮重试，并清除该协议族对应域名的 `lastSuccess` 缓存）；
       2. 成功后更新状态的 IPv4/IPv6 值；
       3. 对 `Domains` 中每个域名：构造 `Record{Type, Domain, IP, TTL}`；若 `!force` 且 `lastSuccess[key] == ip` 且该域名上一轮成功，则记录 debug「地址未变化，跳过」并继续；否则选 `NewProvider(provider)` 并调用 `Update(ctx, pcfg, record)`（每个服务商适配器可复用一次实例）；成功记录 info 日志并写 `lastSuccess[key]=ip`；失败记录 error 日志、删除该 key（下轮重试）、将状态 `OK=false` 并累积消息，继续下一个域名（不中断整轮）。
     - 状态 `LastRunAt` 设为该服务商处理完成时间；写回 `status` map。
   - 记录本轮结束日志；`nextRunAt = now + interval`。
3. **服务商适配（DNSProvider.Update）**：
   - 通用步骤：根据完整域名确定所属 zone/根域名与记录主机名（`rr`）：
     - 不引入公共后缀依赖：调用服务商「列出 zone/域名」接口，取 `zone` 满足 `fqdn == zone || strings.HasSuffix(fqdn, "."+zone)` 的最长匹配；找不到返回「未找到根域名」错误。
     - `rr`：`fqdn == zone` 时为 `@`；否则为 `fqdn` 去掉 `.zone` 后缀的部分。
   - 查询现有记录（按域名 + 记录类型），存在则更新记录值与 TTL（若 TTL>0），不存在则创建；请求/响应解析失败或服务商返回错误码时返回可读错误（截断到 512 字节，禁止包含签名与密钥）。
   - **阿里云**（`alidns`）：端点 `https://alidns.aliyuncs.com/`；RPC 签名：公共参数 `Format=JSON`、`Version=2015-01-09`、`AccessKeyId`、`SignatureMethod=HMAC-SHA1`、`Timestamp`(UTC)、`SignatureNonce`，按 RFC3986 编码排序构造 CanonicalizedQueryString，`StringToSign = "GET&%2F&" + percentEncode(CanonicalizedQueryString)`，以 `AccessKeySecret + "&"` 做 HMAC-SHA1 并 Base64 得 `Signature`；动作为 `DescribeDomains`（列 zone）、`DescribeSubDomainRecords`（查记录，参数 `SubDomain=fqdn`、`Type`）、`AddDomainRecord`（`DomainName/ RR/Type/Value/TTL`）、`UpdateDomainRecord`（`RecordId/RR/Type/Value/TTL`）。
   - **腾讯云**（`tencentcloud`）：端点 `https://dnspod.tencentcloudapi.com`；POST JSON，Header 含 `Content-Type: application/json`、`Host`、`X-TC-Action`、`X-TC-Timestamp`、`X-TC-Version: 2021-03-23`、`Authorization: TC3-HMAC-SHA256 ...`；签名链 `TC3+SecretKey -> date -> dnspod -> tc3_request`；动作为 `DescribeDomainList`（列 zone）、`DescribeRecordList`（Domain/Subdomain/RecordType）、`CreateRecord` 与 `ModifyRecord`（Domain/SubDomain/RecordType/RecordLine=默认/Value/TTL，修改带 RecordId）。
   - **Cloudflare**（`cloudflare`）：端点 `https://api.cloudflare.com/client/v4`；`Authorization: Bearer <AccessKeySecret>`；`GET /zones?per_page=50&page=N` 分页匹配最长后缀 zone；`GET /zones/{zone_id}/dns_records?type=A|AAAA&name=<fqdn>` 查记录；存在则 `PATCH /zones/{zone_id}/dns_records/{record_id}`，否则 `POST /zones/{zone_id}/dns_records`，请求体 `{"type":"A","name":"<fqdn>","content":"<ip>","ttl":<ttl>,"proxied":false}`，`TTL=0` 时发送 `1`（Auto）；响应 `success=false` 时聚合 `errors[].message` 返回错误。
   - **华为云**（`huaweicloud`）：端点 `https://dns.myhuaweicloud.com`；`SDK-HMAC-SHA256` 签名：`X-Sdk-Date`(UTC)、按 `SDK-HMAC-SHA256\n<X-Sdk-Date>\n<hex(SHA256(CanonicalRequest))>` 计算，密钥 `AccessKeySecret`，Header `Authorization: SDK-HMAC-SHA256 Access=<AccessKeyID>, SignedHeaders=..., Signature=...`；`GET /v2/zones?limit=500&offset=...` 列 zone（分页偏移，匹配最长后缀）；`GET /v2.1/recordsets?name=<fqdn>&type=A|AAAA` 查询记录集并按完整域名与类型精确匹配；创建 `POST /v2.1/zones/{zone_id}/recordsets`，更新 `PUT /v2.1/zones/{zone_id}/recordsets/{record_id}`，请求体含 `name`(FQDN 带尾点)、`type`、`ttl`(TTL=0 用 300)、`records:[<ip>]`。
4. **日志缓冲**：`Add` 加锁写入环形缓冲（超过 max 移除最旧）并同时输出到标准日志；`Entries` 返回副本且最新在前；`Clear` 清空。调用方不得把密钥、签名或完整请求头传入日志。

## 依赖

- 标准库：`context`、`crypto/hmac`、`crypto/sha1`、`crypto/sha256`、`encoding/base64`、`encoding/hex`、`encoding/json`、`errors`、`fmt`、`io`、`net/http`、`net/url`、`sort`、`strings`、`sync`、`time`、`crypto/rand`。
- 同项目模块：配置与存储（类型）、IP检测（`DetectIP`）。

## 测试要点

- 调度器：启动即运行一次；间隔重排程；`Trigger` 合并；`RunOnce` 不重叠；`UpdateConfig` 清缓存并强制同步；ctx 取消及时退出。
- 跳过与重试：地址未变化且非 force 不调用 Provider；force 必调用；Provider 失败清缓存并在下一轮重试；单个服务商/域名失败不影响其他。
- 日志缓冲：上限裁剪、最新在前、Clear、并发 Add 安全。
- 每个服务商适配器：用 `httptest.Server` 模拟成功/失败/分页/已有记录/新建记录，断言请求方法、路径、关键 Header/参数与签名格式（固定测试向量校验 HMAC 输出）、请求体字段、错误信息不含密钥；解析响应后正确创建或更新。
- 域匹配：最长后缀匹配、根域名记录（rr=@）、多级域名与不存在 zone。

## 修改日志

| 日期 | 版本 | 说明 |
| --- | --- | --- |
| 2026-12-23 | 0.1.0 | TASK-001：实现 `server/ddns.go`、`server/logbuf.go`、`server/provider.go` 与 4 家服务商适配器并通过单元测试 |
