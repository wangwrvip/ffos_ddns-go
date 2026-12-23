# 配置与存储 模块详细设计

更新日期：2026-12-23

## 模块概述

负责 DDNS 应用配置的数据结构、合法性校验、密钥脱敏与合并，以及 `config.json` 的加载与原子写入。对应实现文件规划为 `server/config.go`（待实现）。

## 职责与边界

- 负责：定义 `Config` / `ProviderConfig` / `IPConfig`；解析 `FFOS_APP_CONFIG_DIR`；读取/保存 JSON；校验字段；生成服务商配置 ID；脱敏与保留旧密钥。
- 不负责：同步调度、网络请求、HTTP 参数解析（由 Web服务与接口 处理）、日志缓冲（由 DNS同步与调度 处理）。
- 相邻模块：Web服务与接口 调用 `Load` / `Save` / `MaskSecrets` / `MergeSecrets`；DNS同步与调度 接收已校验的 `Config` 快照。

## 接口定义

以下符号均为**待实现**（规划于 `server/config.go`）：

```text
ConfigStore.ConfigFilePath() string
  参数：无
  返回：配置文件绝对路径。优先 $FFOS_APP_CONFIG_DIR/config.json，未设置时为 ./.ffos-dev/config/config.json
  错误码：无

NewConfigStore() *ConfigStore
  参数：无（读取环境变量）
  返回：配置存储实例，内部持有互斥锁与路径
  错误码：无

(*ConfigStore).Load() (Config, error)
  参数：无
  返回：配置文件存在且合法时返回配置；文件不存在时返回 DefaultConfig() 且 error 为 nil；JSON 损坏时返回默认配置与解析错误
  错误码：无（以 error 表示文件读取/解析失败）

(*ConfigStore).Save(cfg Config) error
  参数：cfg 必须是已通过 ValidateConfig 的配置
  返回：nil 表示原子写入成功
  错误码：无（error 包含目录创建、写临时文件、rename 失败原因）

DefaultConfig() Config
  参数：无
  返回：IntervalSeconds=300、Providers 为空切片的配置
  错误码：无

ValidateConfig(cfg Config) error
  参数：待校验配置（校验前先规范化：去空白、域名转小写、URL 去空行）
  返回：nil 表示合法；否则返回首个可读错误（包含字段定位）
  错误码：无（error 文本面向用户）

MaskSecrets(cfg Config) Config
  参数：真实配置
  返回：副本；非空 AccessKeySecret 替换为 "******"
  错误码：无

MergeSecrets(req Config, old Config) Config
  参数：req 为页面提交的配置（可能含掩码或空密钥）；old 为当前已保存配置
  返回：合并后的配置：服务商按 ID 匹配，req 中密钥为空或等于 "******" 时沿用 old 的密钥
  错误码：无（缺少旧密钥时保持空，交由 ValidateConfig 报错）

GenerateProviderID() (string, error)
  参数：无
  返回：16 位十六进制随机 ID（crypto/rand 8 字节）
  错误码：无（error 表示随机源失败）
```

## 数据结构

```text
Config
  IntervalSeconds int               // 同步间隔（秒），1–65535，默认 300，持久化
  Providers       []ProviderConfig  // 服务商配置列表，0–32 条，持久化

ProviderConfig
  ID              string     // 配置唯一 ID，服务端生成，持久化
  Name            string     // 显示名称，可空；空时前端显示服务商类型名
  Provider        string     // 服务商标识：alidns | tencentcloud | cloudflare | huaweicloud
  AccessKeyID     string     // 阿里云 AccessKeyId / 腾讯云 SecretId / 华为云 AccessKey；Cloudflare 可为空
  AccessKeySecret string     // 阿里云 AccessKeySecret / 腾讯云 SecretKey / 华为云 SecretKey / Cloudflare API Token；持久化，API 返回脱敏
  IPv4            IPConfig   // IPv4 获取与域名配置，持久化
  IPv6            IPConfig   // IPv6 获取与域名配置，持久化
  TTL             int        // TTL 秒；0 表示使用服务商默认值，允许 1–86400

IPConfig
  Enable        bool      // 是否启用该协议族
  GetType       string    // 获取方式：netInterface | url（启用时必填）
  NetInterface  string    // 网卡名；netInterface 模式下为空表示所有已启用非回环网卡
  URLs          []string  // 公网 IP 查询地址，按顺序尝试；url 模式下至少 1 个
  IPv6Reg       string    // 仅 IPv6 使用：可选匹配正则；命中则取首个匹配地址，未命中回退首个候选地址
  Domains       []string  // 完整域名列表（如 home.example.com）；启用时至少 1 个
```

持久化文件：`<FFOS_APP_CONFIG_DIR>/config.json`，UTF-8 JSON，权限 `0600`；目录不存在时以 `0700` 创建。

## 流程

1. **加载**：读取 `FFOS_APP_CONFIG_DIR` → 计算 `ConfigFilePath` → 文件不存在返回 `DefaultConfig()`；读取并 `json.Unmarshal`；对域名去空白转小写；`IntervalSeconds==0` 时补 300；返回配置。
2. **保存**：加锁 → `MarshalIndent` → 在同目录创建临时文件 `config.json.tmp.<随机>`（`0600`）→ 写入并 `Sync` → 关闭 → `rename` 覆盖目标 → 解锁。任何一步失败都清理临时文件并返回错误，不破坏旧文件。
3. **校验**：
   - `IntervalSeconds` 必须在 `1..65535`；
   - `Providers` 最多 32 条，`ID` 非空且唯一，`Provider` 必须在 4 家白名单内；
   - `alidns` / `tencentcloud` / `huaweicloud` 要求 `AccessKeyID` 与 `AccessKeySecret` 均非空；`cloudflare` 要求 `AccessKeySecret`（API Token）非空；
   - 每个服务商至少启用 IPv4 或 IPv6 之一，且启用协议族的 `Domains` 至少一个；
   - `GetType` 仅允许 `netInterface` / `url`；`url` 模式 `URLs` 非空且每个为 `http://` 或 `https://` 开头的合法 URL；`IPv6Reg` 非空时必须是合法 Go 正则；
   - 域名匹配正则 `^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`，总长度 ≤ 253；
   - `TTL` 为 0 或在 `1..86400`。
4. **脱敏/合并**：`MaskSecrets` 在返回给页面前把非空密钥替换为 `"******"`；页面保存时 `MergeSecrets` 按 `ID` 匹配旧配置，提交值为空或 `"******"` 时保留旧密钥，保证无需重新输入密钥即可修改其他字段。

## 依赖

- 标准库：`encoding/json`、`errors`、`fmt`、`net/url`、`os`、`path/filepath`、`regexp`、`strings`、`sync`、`crypto/rand`、`encoding/hex`。
- 无外部依赖。

## 测试要点

- 文件不存在返回默认配置；合法 JSON 往返一致；损坏 JSON 返回错误且不覆盖文件。
- 保存后文件权限为 0600，旧文件内容在写入失败时保留。
- 覆盖校验边界：间隔 0/1/65535/65536；TTL 0/1/86400/86401；空域名、非法域名、单标签域名；重复 ID；未知服务商；缺密钥；Cloudflare 只填 Token 可通过；URL 非法；IPv6 正则非法。
- 脱敏响应不含密钥明文；合并时掩码/空值保留旧密钥、新密钥可覆盖、未知 ID 不丢失。

## 修改日志

| 日期 | 版本 | 说明 |
| --- | --- | --- |
| 2026-12-23 | 0.1.0 | TASK-001：实现 `server/config.go`（配置结构、校验、脱敏/合并、0600 原子保存）并通过单元测试 |
