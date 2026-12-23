# 飞牛 fnOS DDNS-GO 实现分析

更新日期：2026-12-23

## 结论

飞牛应用中心的 DDNS-GO 不是飞牛自研，而是上游开源项目 `jeessy2/ddns-go` v6.18.1 的 Go 二进制重新打包，并在外层加飞牛应用中心生命周期脚本。核心 DDNS 功能全部在上游二进制内，飞牛只负责安装向导、进程启停、端口/同步间隔配置、桌面入口与数据目录。

## 部署与文件布局

| 路径 | 作用 |
| --- | --- |
| `/var/apps/DDNS-GO/` | 应用外壳：`manifest`、`wizard/`、`cmd/` 生命周期脚本、`i18n/`、`config/privilege`、`ui/` |
| `/vol1/@appcenter/DDNS-GO/` | 实际程序：`server/ddns-go-amd64`、`server/ddns-go-arm64`、`ui/` 图标与入口配置 |
| `/vol1/@appdata/DDNS-GO/` | 运行数据：`ddns-go.yaml`（0600）、`ddns-go.conf`、`DDNS-GO.log`、`DDNS-GO.pid` |
| `/vol1/@appconf/DDNS-GO/` | 应用配置：`installer-variables` |
| `/var/log/apps/DDNS-GO.log*` | 应用中心日志，按天 logrotate |

- `manifest`：版本 6.18.1、`source=thirdparty`、`service_port=9876`、`desktop_uidir=ui`、`desktop_applaunchname=DDNS-GO.Application`，维护者链接指向 `https://github.com/jeessy2/ddns-go/`。
- `ui/config` 的 `.url` 定义桌面入口 `type=url`、`protocol=http`、`port=${wizard_port}`，桌面图标直接打开 `http://<NAS>:<port>`，使用 ddns-go 自带登录页。

## 生命周期脚本

- **安装**：`wizard/install` 要求网页端口（默认 9876）与同步间隔（默认 300 秒）；`install_init` 校验架构与参数（端口 1024–65535、间隔 1–65535）；`install_callback` 写入 `ddns-go.conf`，检查端口占用后启动。
- **启动 `cmd/main`**：按 `uname -m` 选择 `ddns-go-amd64` / `ddns-go-arm64`；读取 `ddns-go.conf` 或环境变量；端口空闲时 `setsid` 后台启动并轮询端口确认监听，然后写 PID 文件。实际命令行：
  ```text
  /vol1/@appcenter/DDNS-GO/server/ddns-go-amd64 -l :9876 -f 600 -c /vol1/@appdata/DDNS-GO/ddns-go.yaml
  ```
  支持 `start|stop|restart|status`；停止先 TERM 再兜底 KILL。
- **配置变更**：`config_init/config_callback` 重写 `ddns-go.conf` 并重启。
- **升级**：`upgrade_init` 停旧进程；`upgrade_callback` 保留 `ddns-go.conf`、合并端口/间隔并重启。
- **卸载**：`uninstall_init` 停进程；`uninstall_callback` 按 `wizard_delete_data` 决定是否删除数据目录。
- 进程以 `DDNS-GO` 系统用户运行，父进程 PID 为 1；没有单独 systemd unit，由飞牛应用中心托管。
- `@appdata/DDNS-GO/DDNS-GO.log` 为进程 stdout/stderr 重定向；`/var/log/apps/DDNS-GO.log` 由 `/etc/logrotate.d/app-center` 按天轮转。

## 上游 ddns-go 二进制

- Go 1.26.0 构建，module `github.com/jeessy2/ddns-go/v6`，v6.18.1；Web 静态资源用 `go:embed` 打进二进制。
- 主要参数：`-l` 监听地址、`-f` 同步间隔秒、`-c` 配置文件、`-cacheTimes` 缓存次数、`-dns` 自定义 DNS、`-resetPassword` 等。
- 配置 YAML：`DnsConf` 列表（IPv4/IPv6 开关、获取方式 `netInterface`/`url`/`cmd`、网卡/URL/命令、域名列表、IPv6 正则、DNS 服务商 `name/id/secret/extparam`、TTL、`HttpInterface`）；另有 `Webhook`、`User`（用户名 + bcrypt 密码）、`NotAllowWanAccess`、`Lang`。
- 更新流程：`RunTimer(every)` 定时调用 `RunOnce()` → 按 `DNS.Name` 选服务商实现（统一接口 `Init` + `AddUpdateDomainRecords`）→ 获取公网 IP → `IpCache` 判断变化（默认未变化等待 5 次后与服务商比对）→ 更新 DNS 记录 → 执行 Webhook；失败重置缓存并下轮重试。
- 支持 30+ 服务商：阿里云、阿里云 ESA、腾讯云、DNSPod、Cloudflare、华为云、百度云、Porkbun、GoDaddy、NameCheap、NameSilo、Cloudns、Vercel、Callback 等。
- Web：`/login`、`/loginFunc`、`/save`、`/setLang`、`/logs`、`/clearLog`、`/webhookTest`、`/logout`；Cookie Token 鉴权，默认禁止公网访问，首次启动 30 分钟内设置用户名密码，密码 bcrypt，连续失败 5 次锁 30 分钟；保存配置后立即触发一次 `RunOnce()`。

## 首期 4 家服务商接口参考

| 服务商 | 端点 | 认证 | 主要动作/资源 |
| --- | --- | --- | --- |
| 阿里云 DNS | `https://alidns.aliyuncs.com/` | AccessKeyId + HMAC-SHA1 RPC 签名 | `DescribeDomains`、`DescribeSubDomainRecords`、`AddDomainRecord`、`UpdateDomainRecord` |
| 腾讯云 DNSPod | `https://dnspod.tencentcloudapi.com`，`X-TC-Version: 2021-03-23` | SecretId + TC3-HMAC-SHA256 | `DescribeDomainList`、`DescribeRecordList`、`CreateRecord`、`ModifyRecord` |
| Cloudflare | `https://api.cloudflare.com/client/v4` | `Authorization: Bearer <API Token>` | `GET /zones`、`GET/POST/PATCH /zones/{id}/dns_records` |
| 华为云 DNS | `https://dns.myhuaweicloud.com` | AccessKey + SK，SDK-HMAC-SHA256 | `GET /v2/zones`、`GET/POST/PUT /v2.1/zones/{id}/recordsets` |

## 对 ffos_ddns-go 的差异与决策

- 飞牛模式依赖自有应用中心（端口监听、wizard/cmd 生命周期、桌面入口、自带登录）；ffos 使用 `manifest.json` + `entry.type=iframe` + Unix socket/`FFOS_APP_PORT` + 子路径 `/apps/<id>/`，不能直接照搬。
- 上游 ddns-go 只支持 TCP 监听与根路径 Web 路由（`/save`、`/login`、`/static`），与 ffos 的 Unix socket 及子路径要求不匹配。
- 2026-12-23 用户确认：自研 ffos 原生应用（仅 Go 标准库、原生前端），首期阿里云/腾讯云/Cloudflare/华为云 4 家，复用 ffos 网关身份不做应用内登录，IP 获取用网卡 + URL。
- 详细设计见 [详细设计总览](../详细设计/README.md)，需求见 [REQ-001](../需求分析/REQ-001-ffos-ddns-go.md)。
