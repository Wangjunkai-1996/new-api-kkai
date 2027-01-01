# api.kkai.win 三网优化方案与最终配置

2026 年 12 月 17 日至 20 日，KKAI 在保留美东 OVH `sys1` 源站和客户端地址的前提下，用 DNSPod 分别为电信、联通、移动选择 Cloudflare 入口。**最终配置以 12 月 20 日两条生产记录调整完成后为准**。12 月 18 日的首版交接记录还含有后来被替换的 `cf.xreak.top`。

[测试记录与逐次数据](./measurements.md) · [故障定位、回退与验收](./rollback.md) · [11 月主站域名接入记录](../api-backup-domain.md)

## 最终配置

客户端继续使用 `https://api.kkai.win`，OpenAI 兼容地址为 `https://api.kkai.win/v1`。分流域名和优选 IP 只用来选择连接地址，不填入客户端 Base URL。

| 管理位置 | 记录 | 类型与目标 | TTL |
|---|---|---|---|
| Cloudflare 父区 `kkai.win` | `api` | CNAME `pick.route.kkai.win`，仅 DNS | 当时权威应答 300 秒 |
| Cloudflare 父区 `kkai.win` | `route` | NS `f1g1ns1.dnspod.net` 和 `f1g1ns2.dnspod.net` | 委派时父区 600 秒 |
| DNSPod 生产子区 `route.kkai.win` | `pick`，电信 | **A `172.64.52.32`** | 600 秒 |
| 同上 | `pick`，联通 | **A `104.17.158.96`** | 600 秒 |
| 同上 | `pick`，移动 | CNAME `saas.sin.fan` | 600 秒 |
| 同上 | `pick`，默认 | CNAME `saas.sin.fan` | 600 秒 |

**默认线路用于未匹配的解析请求。** 已经返回的固定 IP 若连接超时，不能指望解析器自动改走默认线路。移动和默认是两条独立规则，即使目标相同也要分别核对。

## DNS 怎么选路，HTTPS 怎么回源

1. Cloudflare 保留主域 `kkai.win` 的 DNS 管理。只有生产子区 `route.kkai.win` 和测试子区 `route-lab.kkai.win` 委派给 DNSPod。递归解析器查询 `pick` 时，DNSPod 可根据解析出口或 EDNS Client Subnet（ECS，客户端网段提示）返回不同结果。同城同运营商也可能选到不同线路。
2. 客户端使用解析得到的地址连接 Cloudflare，TLS SNI、证书校验名和 HTTP Host 仍为 `api.kkai.win`。DNSPod 只返回 DNS 应答，不转发 API 请求。
3. Cloudflare for SaaS 的自定义主机名为 `api.kkai.win`。当时的回退源、显式自定义源和回源 SNI 均为 `api-origin.kkai.win`，源记录开启代理，回源使用 Full (strict)，HTTP Host 保留 `api.kkai.win`。网关按正式 Host 识别平台站点。详见 [SaaS 接入及错误 1000 的处理记录](../api-backup-domain.md#独立-saas-与优选入口2026-11-01-北京时间)。
4. 测试入口 `api-lab.kkai.win` 通过仅 DNS 的 CNAME 指向 `pick.route-lab.kkai.win`。12 月 20 日两区完成调整后，四条线路相同。测试 Host 当时没有登记为业务站点，直接请求曾返回 `404 TENANT_HOST_UNKNOWN`。对照时只替换解析起点，保留正式 HTTPS 主机名。

## 当时为什么这么选

- **保留源站，优先调整接入线路。** 北京联通一条首页样本首字节耗时 8,658 ms，其中 TLS 握手 8,023 ms，响应头报告回源 64 ms。其他测点还出现 DNS、TCP 和等首字节超时。按运营商试不同入口，能保持现有域名、客户端和网关不变。当时未采购中转 VPS、Argo 或付费 DNS 套餐。
- **先试别名，再固定两条线路。** 五个候选域名的同批对照里，联通和电信使用 `cf.xreak.top` 的短请求表现较好，移动使用 `saas.sin.fan` 更稳。随后在上海联通和部分云网段复现了旧别名没有最终 IPv4 地址的问题。联通六轮对照选择了慢请求更少的地址，电信选择了杭州和西安均验证过的地址。
- **单独调整默认线路。** 只改联通不能覆盖走默认线路的用户。先把默认改为 `saas.sin.fan`，再处理仍会走旧别名的电信、联通。固定 IP 也有失效和抖动风险，日后要复核实际路径、证书和 SaaS 绑定。

## 配置变更时间线

下表均为北京时间。测试区和生产区的修改互相独立。

| 时间 | 位置 | 变化 |
|---|---|---|
| 12 月 17 日下午 | 主站 | 最早核对到 `api.kkai.win` 直接指向 `saas.sin.fan` |
| 12 月 17 日晚 | 测试区 | 先试联通、移动固定 A，后试联通、电信指向 `cf.xreak.top`，移动走默认 `saas.sin.fan` |
| 12 月 18 日切换前 | 主站与两个子区 | 主站已直接指向 `cf.xreak.top`。两区初始四条规则中，移动指向 `saas.sin.fan`，其余三条指向 `cf.xreak.top` |
| 12 月 18 日 01:17:48 | 测试区 | 联通改为 A `104.17.158.96` |
| 12 月 18 日 02:15–02:19 | 主站 | 验收主站 CNAME 切到 `pick.route.kkai.win`。首版生产联通、电信、默认仍用旧别名 |
| 12 月 18 日 11:11:24 / 11:16:07 | 先测试、后生产 | 默认均从 `cf.xreak.top` 改为 `saas.sin.fan` |
| 12 月 20 日 11:50:21 | 测试区 | 电信改为 A `172.64.52.32` |
| 12 月 20 日 12:16:01 / 12:22:49 | 生产区 | 先改电信 A `172.64.52.32`，再改联通 A `104.17.158.96`。移动和默认保持不变 |

## 2027 年 1 月 1 日复核

北京时间 22:13–22:15，两台 Cloudflare 权威均返回正式 CNAME，DNSPod 两台权威对四个 ECS 样本的 8 项应答均与上表一致。本机访问 `/api/network-probe` 实际连接 `172.64.52.32`，证书通过，Cloudflare NRT 返回 204，用时约 810 ms。同期基础设施仓库的 `make newapi-status` 返回 `HEALTHY`。

这次复核覆盖公开 DNS、本机短请求和服务健康。未复查 SaaS 控制台、测试区或全国三网性能。需要判断实时状态时，按[只读核验步骤](./rollback.md#只读核验)重新取证。
