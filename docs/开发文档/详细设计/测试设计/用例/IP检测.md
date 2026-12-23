# IP检测 测试用例

| 属性 | 值 |
| --- | --- |
| 模块 | `server/ip.go` |
| 关联设计 | [详细设计/IP检测/README.md](../../IP检测/README.md) |
| 更新日期 | 2026-12-23 |

## 用例清单

| 编号 | 关联需求 | 前置条件 | 步骤 | 预期 | 自动化 |
| --- | --- | --- | --- | --- | --- |
| TC-IP-001 | REQ-001 | 无 | 用纯 IPv4、带换行、HTML 包裹与非法数字文本调用 `extractIP(..., FamilyIPv4)` | 仅合法 IPv4 被提取并规范化；非法数字与越界地址不命中 | `server/ip_test.go::TestExtractIPv4`（待实现） |
| TC-IP-002 | REQ-001 | 无 | 用 IPv6、带方括号 IPv6、IPv4-mapped 与纯 IPv4 文本调用 `extractIP(..., FamilyIPv6)` | 仅 `To4()==nil` 的 IPv6 被返回；IPv4 文本不返回 | `server/ip_test.go::TestExtractIPv6`（待实现） |
| TC-IP-003 | REQ-001 | 当前主机存在非回环可用网卡 | 以空网卡名调用 IPv4 网卡模式检测，并检查回环/链路本地过滤 | 返回首个已启用非回环 IPv4；回环/链路本地被排除；无可用网卡返回错误 | `server/ip_test.go::TestDetectFromInterfaceLive`（已实现） |
| TC-IP-004 | REQ-001 | 测试环境存在全局 IPv6 地址 | 配置不匹配任何地址的 `IPv6Reg`，调用 IPv6 网卡检测 | 记录一条 warn 回调，并回退返回首个候选 IPv6 地址 | `server/ip_test.go::TestIPv6RegexFallback`（待实现） |
| TC-IP-005 | REQ-001 | `httptest` 启动两个服务 | URL 列表首个返回 500、第二个返回合法 IPv4，调用 URL 模式 | 返回第二个服务的 IP；不因首个失败而整体失败 | `server/ip_test.go::TestURLFallback`（待实现） |
| TC-IP-006 | REQ-001 | `httptest` 构造超时/非 2xx/超大响应/无 IP 文本 | 分别只配置对应 URL 调用检测 | 均返回可读错误，错误信息不含 URL query；耗时受 5 秒超时约束 | `server/ip_test.go::TestURLErrors`（待实现） |
| TC-IP-007 | REQ-001 | 当前主机存在网卡 | 调用 `ListInterfaces()` | 返回按名称排序的已启用非回环网卡，地址不含回环/链路本地 | `server/ip_test.go::TestListInterfaces`（待实现） |
| TC-IP-008 | REQ-001 | 指定不存在网卡或 URL 全部失败 | 调用 `DetectIP` | 返回非空错误且不 panic | `server/ip_test.go::TestDetectErrors`（待实现） |

## 维护规则

- TC 编号在本文件内递增；跨模块用例放主模块并注明。
- 实现后把「自动化」列替换为实际测试文件与用例名。
