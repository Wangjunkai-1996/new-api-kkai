# api.kkai.win 三网分流回退与验收

[最终配置与变更时间线](./README.md) · [测试记录](./measurements.md)

**旧值 `cf.xreak.top` 曾在部分网段只返回别名、没有 IPv4。** 恢复旧配置与恢复可用性是两个独立判断。先从受影响网络验证候选目标，若仍出现空应答、证书异常或错误站点，停止使用该候选。下表记录当时可撤销的改动，没有执行生产回退的记录。

## 先判断故障范围

| 现场现象 | 优先核对 |
|---|---|
| 域名无法解析、`ENODATA` | 从故障网络取系统解析和递归 DNS 的完整 A、AAAA 应答，记录响应码、CNAME 链、TTL 和 SOA。逐层查父区、分流子区与上游，找出缺少最终地址的位置 |
| 仅某个运营商或城市超时 | 记录实际连接地址和使用的解析器，对比同城不同出口、同一出口不同候选。走默认线路的请求不会因修改同名运营商规则而自动获益 |
| Ping 正常但浏览器超时 | 对照 DNS、TCP、TLS、首字节和总时间。检查浏览器、代理或 VPN 的实际出口，不能仅凭 ICMP 判定需要改 DNS |
| HTTP 204 但缺少 Cloudflare 标记 | 核查是否连到了旧泛解析或源站地址，保留实际 IP、Server、CF-Ray 和 TLS 结果。该样本不计入预期路径通过数 |
| 多线路同时异常、证书报错、错误站点或持续 5xx | 先查 SaaS 绑定、主机验证、证书、回源 SNI、Host 与服务健康。若故障在共享回源或网关，切换入口可能无效 |

任何写入前，核对这次获准的操作范围，保存变更前记录与时间。包括区域、主机名、线路、启用状态、类型、值、TTL、代理状态、两台权威的实际应答和受影响路径的 HTTPS 结果。若现场与历史配置不同，先确认后续变更，按本次保存的快照回退。

## 选择最小回退范围

| 要撤销的变更 | 修改位置 | 当时的回退值 | 保持不动 |
|---|---|---|---|
| 12 月 20 日生产电信固定 IP | DNSPod `route.kkai.win` 的 `pick` 电信 | A `172.64.52.32` 恢复为 CNAME `cf.xreak.top`，600 秒 | 联通、移动、默认及父区 |
| 12 月 20 日生产联通固定 IP | 同一生产区的 `pick` 联通 | A `104.17.158.96` 恢复为 CNAME `cf.xreak.top`，600 秒 | 电信、移动、默认及父区 |
| 12 月 18 日默认线路修正 | 仅在获准的子区调整 `pick` 默认 | CNAME `saas.sin.fan` 恢复为 CNAME `cf.xreak.top`，600 秒 | 移动及其他运营商规则 |
| 12 月 18 日主站启用分流 | Cloudflare `kkai.win` 的 `api` | CNAME `pick.route.kkai.win` 恢复为切换前直指的 `cf.xreak.top`，仅 DNS、TTL 自动，当时应答 300 秒 | 两个子区、NS 委派、SaaS 主机和证书 |
| 仅撤销测试区固定 IP | DNSPod `route-lab.kkai.win` 的 `pick` 对应线路 | 联通或电信各自恢复为 CNAME `cf.xreak.top`，600 秒 | 生产区、`api` 和其他测试线路 |

- **仅一条线路持续失败且能归因于该变更时**，只修改受影响的那条记录。按行恢复类型和值，避免在同一线路同时留下新 A 和旧 CNAME。每次只改一处，复核后再决定下一步。
- **旧别名仍缺地址时**，不要机械恢复它。11 月主站曾直接使用 `saas.sin.fan`。若需要绕开 DNSPod 或旧别名，可在验证该目标和 SaaS 兼容性并获准后，改用已验证的替代目标。父区直指 `saas.sin.fan` 会影响所有线路，属于另一次切换。它与 12 月 18 日切换前的配置不同。
- **只做 DNS 回退时**，保留 `api-origin.kkai.win`、`_acme-challenge.api`、平台域名登记和网关配置。不切换应用槽位，不重启服务，不自动重放已发送的业务请求。旧 CNAME 还在缓存中时，继续提供子区应答。撤销委派需另外确认所有依赖和缓存都已消失。
- **撤销一次未奏效的操作时**，使用该操作前保存的快照。若发现其他人已在期间更新记录，先核实最新状态，避免覆盖。

## 只读核验

按项目约定，判断 NewAPI 生产状态前，在已确认的基础设施仓库运行 `make newapi-status`。它只覆盖服务健康等检查，三网选路需要独立的 DNS 和 HTTPS 证据。以下示例用于获准的现场核查，命令不修改配置。

### 父区与线路

先核对 `kkai.win` 的权威和 `route.kkai.win` 的委派。子区 NS 如有变化，以实际委派为准。带 `+subnet` 的命令需要支持 ECS 的 `dig`。

```sh
dig +time=3 +tries=1 kkai.win NS +short
for ns in $(dig +time=3 +tries=1 kkai.win NS +short)
do
  dig -4 +time=3 +tries=1 "@$ns" api.kkai.win CNAME +norecurse +noall +comments +answer
  dig -4 +time=3 +tries=1 "@$ns" route.kkai.win NS +norecurse +noall +comments +answer +authority
done
```

历史对照依次为杭州电信、上海联通、移动和境外默认。两台权威各查四次，逐条比对[目标与 TTL](./README.md#最终配置)。需对照测试区时，再用 `pick.route-lab.kkai.win` 和该区实际 NS 单独查询。

```sh
for ns in f1g1ns1.dnspod.net f1g1ns2.dnspod.net
do
  for subnet in 202.101.172.0/24 210.22.70.0/24 211.136.192.0/24 8.8.8.0/24
  do
    printf '%s %s\n' "$ns" "$subnet"
    dig -4 +time=3 +tries=1 "@$ns" pick.route.kkai.win A +norecurse \
      "+subnet=$subnet" +noall +comments +answer +authority
  done
done
```

查权威时，移动与默认返回预期 CNAME 即可。再从实际用户网络或同运营商测点查递归，确认别名链最终有可用地址。公共 DNS 未回显 ECS 时不能认定其代表指定网段。示例中的境外样本还需结合控制台默认规则核对。

```sh
dig +time=3 +tries=1 api.kkai.win A +noall +comments +answer +authority
dig +time=3 +tries=1 api.kkai.win AAAA +noall +comments +answer +authority
for resolver in 119.29.29.29 8.8.8.8 223.5.5.5
do
  dig -4 +time=3 +tries=1 "@$resolver" api.kkai.win A \
    +subnet=210.22.70.0/24 +noall +comments +answer +authority
done
```

### HTTPS 对照

先在受影响网络使用正常解析。命令只对本次请求禁用显式 HTTP 代理，系统 VPN、透明代理和虚拟 DNS 仍可能改变路径。不要发送密钥、Cookie 或模型请求。以下命令输出连接地址、证书结果、状态码和各阶段累计秒数。

```sh
curl -q --noproxy '*' -4 -sS --connect-timeout 5 --max-time 15 \
  -o /dev/null -D - \
  -w 'ip=%{remote_ip} verify=%{ssl_verify_result} http=%{http_code} dns=%{time_namelookup} tcp=%{time_connect} tls=%{time_appconnect} ttfb=%{time_starttransfer} total=%{time_total}\n' \
  https://api.kkai.win/api/network-probe
```

对照时在同一条命令的 URL 前单独加一项。保持 URL 不变，避免改动 Host 和 SNI。

| 附加参数 | 验证内容 |
|---|---|
| `--connect-to api.kkai.win:443:api-lab.kkai.win:443` | 用测试区解析选路，正式域名校验证书 |
| `--connect-to api.kkai.win:443:saas.sin.fan:443` | 对照历史上游。换其他候选前先确认目标 |
| `--resolve api.kkai.win:443:172.64.52.32` | 跳过 DNS，单测电信固定地址 |
| `--resolve api.kkai.win:443:104.17.158.96` | 跳过 DNS，单测联通固定地址 |

核对 `verify=0`、`http=204`、`Server: cloudflare`、`CF-Ray`、`Cache-Control: no-store` 及实际连接地址。固定地址可达不能证明用户递归正常。若要区分各阶段耗时，TLS 握手时间为 `time_appconnect - time_connect`。保存结果时只摘录必要字段，避免保存完整响应头。

## 何时可以结束回退

1. 立即复查权威。受影响记录与本次目标一致，其他线路、父区和测试区没有意外变化。出现不一致时先停止后续改动。
2. 分别记录递归的旧值和剩余 TTL，跨过变更前的缓存窗口后，从原故障网络和对照网络再次查完整解析与 HTTPS。父区曾为 300 秒、线路曾为 600 秒，旧别名链、负缓存和委派可能有不同的到期时间。
3. 核对主机绑定、证书和服务健康。若仍有空应答、绕过 Cloudflare、TLS 失败或异常站点，保留分层证据，不能只凭控制台保存成功或单次 204 宣布恢复。
4. 记录北京时间、受影响区域与线路、前后值、权威与递归结果、实际连接 IP、Cloudflare 机房、状态和耗时。报障原机不可测时标明替代测点。若问题涉及真实 API 首字或流式中断，另行核实获准范围内的业务表现。
