# Web服务与接口 测试用例

| 属性 | 值 |
| --- | --- |
| 模块 | `server/main.go`、`server/http.go` |
| 关联设计 | [详细设计/Web服务与接口/README.md](../../Web服务与接口/README.md) |
| 更新日期 | 2026-12-23 |

## 用例清单

| 编号 | 关联需求 | 前置条件 | 步骤 | 预期 | 自动化 |
| --- | --- | --- | --- | --- | --- |
| TC-WEB-001 | REQ-001 | 构建 handler 与依赖 | 请求 `GET /api/health` | 返回 200 与 `{"status":"ok"}` | `server/http_test.go::TestHealth`（待实现） |
| TC-WEB-002 | REQ-001 | 配置中含密钥 | 请求 `GET /api/config` | 返回 200，密钥字段为 `******`，响应带 `Cache-Control: no-store` | `server/http_test.go::TestGetConfigMasked`（待实现） |
| TC-WEB-003 | REQ-001 | handler 注入模拟调度器 | 提交合法 `PUT /api/config` | 返回 200 与脱敏配置；保存成功且调度器收到更新并触发同步 | `server/http_test.go::TestPutConfig`（待实现） |
| TC-WEB-004 | REQ-001 | 无 | 提交非法 JSON 与超过 1 MiB 的请求体 | 分别返回 `400 invalid_json`，错误信封格式正确 | `server/http_test.go::TestInvalidJSON`（待实现） |
| TC-WEB-005 | REQ-001 | 无 | 提交间隔为 0、未知服务商或缺密钥的配置 | 返回 `400 validation_failed`，不写入配置 | `server/http_test.go::TestConfigValidationError`（待实现） |
| TC-WEB-006 | REQ-001 | 无 | 请求未知 `/api/unknown` 与 `DELETE /api/config` | 未知 API 返回 404 `not_found`；错误方法返回 405 `method_not_allowed` | `server/http_test.go::TestNotFoundAndMethod`（待实现） |
| TC-WEB-007 | REQ-001 | 日志缓冲有 3 条记录 | 请求 `GET /api/logs` 后执行 `DELETE /api/logs` 再查询 | 首次按最新在前返回 3 条；删除返回 204 后列表为空 | `server/http_test.go::TestLogsAPI`（待实现） |
| TC-WEB-008 | REQ-001 | 注入模拟调度器 | 请求 `POST /api/sync` | 返回 202 与 `{"accepted":true}`，调度器收到 force 触发 | `server/http_test.go::TestSyncAPI`（待实现） |
| TC-WEB-009 | REQ-001 | 临时目录 | 设置 `FFOS_APP_SOCKET` 启动服务并请求 Unix socket | socket 文件创建成功，`/api/health` 返回 200；不监听公网地址 | `server/main_test.go::TestUnixSocketListen`（待实现） |
| TC-WEB-010 | REQ-001 | 启动服务 | 设置 `FFOS_APP_PORT` 启动后发送 SIGTERM | 仅监听 `127.0.0.1`，收到信号后优雅退出且退出码为 0 | `server/main_test.go::TestRunWithContextGracefulShutdown`（已实现） |

## 维护规则

- TC 编号在本文件内递增；跨模块用例放主模块并注明。
- 实现后把「自动化」列替换为实际测试文件与用例名。
