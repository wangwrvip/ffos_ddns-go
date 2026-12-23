# DNS同步与调度 测试用例

| 属性 | 值 |
| --- | --- |
| 模块 | `server/ddns.go`、`server/provider*.go`、`server/logbuf.go` |
| 关联设计 | [详细设计/DNS同步与调度/README.md](../../DNS同步与调度/README.md) |
| 更新日期 | 2026-12-23 |

## 用例清单

| 编号 | 关联需求 | 前置条件 | 步骤 | 预期 | 自动化 |
| --- | --- | --- | --- | --- | --- |
| TC-DNS-001 | REQ-001 | 注入模拟 IP 检测与服务商 | 启动调度器并等待首轮完成 | 启动后立即执行一轮；日志包含同步结果；状态更新 | `server/ddns_test.go::TestSchedulerRunsOnStart`（待实现） |
| TC-DNS-002 | REQ-001 | 模拟服务商记录调用次数 | 同一 IP 连续两轮 `RunOnce(false)`，再执行 `RunOnce(true)` | 首轮调用一次；第二轮因未变化跳过；force 轮再次调用 | `server/ddns_test.go::TestSkipUnchangedAndForce`（待实现） |
| TC-DNS-003 | REQ-001 | 模拟服务商首次失败、次轮成功 | 连续执行两轮 `RunOnce(false)` | 首轮记录失败并保留错误日志；第二轮重新调用并成功，日志与状态正确 | `server/ddns_test.go::TestFailureRetriesNextRound`（待实现） |
| TC-DNS-004 | REQ-001 | 调度器运行中 | 调用 `UpdateConfig` 修改间隔并配置新服务商 | 清空缓存、按新间隔重排程并触发强制同步 | `server/ddns_test.go::TestUpdateConfig`（待实现） |
| TC-DNS-005 | REQ-001 | 模拟服务商阻塞 | 连续多次 `Trigger` 并并发调用 `RunOnce` | 任意时刻最多一轮执行；待处理触发合并；不产生数据竞争（`-race`） | `server/ddns_test.go::TestNoOverlapAndCoalesce`（待实现） |
| TC-DNS-006 | REQ-001 | `httptest` 阿里云模拟端点 | 执行阿里云适配器的查询/创建/更新流程 | 请求含正确 `Action` 与签名字段；HMAC-SHA1 结果匹配固定向量；成功解析记录并更新或创建 | `server/provider_alidns_test.go`（待实现） |
| TC-DNS-007 | REQ-001 | `httptest` 腾讯云模拟端点 | 执行腾讯云适配器流程 | `Authorization` 为 TC3-HMAC-SHA256 且签名匹配固定向量；`X-TC-Version=2021-03-23`；动作与参数正确 | `server/provider_tencentcloud_test.go`（待实现） |
| TC-DNS-008 | REQ-001 | `httptest` Cloudflare 模拟端点 | 分页 zone 列表 + 记录查询/创建/PATCH | Bearer Token 正确；最长后缀匹配 zone；创建/更新请求体含 name/content/ttl/proxied=false；TTL=0 发送 1 | `server/provider_cloudflare_test.go`（待实现） |
| TC-DNS-009 | REQ-001 | `httptest` 华为云模拟端点 | 执行华为云适配器流程 | 请求含 `X-Sdk-Date` 与 SDK-HMAC-SHA256 `Authorization`；zone/recordset 请求路径与请求体正确 | `server/provider_huaweicloud_test.go`（待实现） |
| TC-DNS-010 | REQ-001 | 模拟多条 zone | 用 `home.sub.example.com` 匹配 zone 列表 | 命中最长后缀 zone，正确拆出 rr；不存在 zone 返回「未找到根域名」错误 | `server/ddns_test.go::TestResolveZoneLongestMatch`（待实现） |
| TC-DNS-011 | REQ-001 | 创建容量 3 的 `LogBuffer` | 并发添加 10 条后查询并清空 | 仅保留最新 3 条且最新在前；清空后为空；并发安全（`-race`） | `server/logbuf_test.go::TestLogBuffer`（待实现） |
| TC-DNS-012 | REQ-001 | 两个服务商，第一个模拟失败 | 执行一轮 `RunOnce(false)` | 第二个服务商仍被调用并成功；状态中分别标记成功/失败 | `server/ddns_test.go::TestProviderIsolation`（待实现） |

## 维护规则

- TC 编号在本文件内递增；跨模块用例放主模块并注明。
- 实现后把「自动化」列替换为实际测试文件与用例名。
