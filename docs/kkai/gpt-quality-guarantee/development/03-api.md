# 03 · 接口、权限与用户通知

**实现提案**　以当前 Gin 控制台为基线。下文只有标明“现有”的路由已经存在。金额、归属和命中原因由服务端提供，界面只做展示。先让前后端用[同一组样例](fixtures/case-328.json)对接。

## 从现有代码接入

| 已有入口 | 增量改动 | 不应改变 |
| --- | --- | --- |
| `router/kkai_routes.go` → `GET /api/status/groups` → `controller/kkai_group_status.go` → `service/kkai_group_status_types.go` | 先由 `GetKKAIGroupStatus` 求可见分组，按租户批量加载这些组的公开保障状态。`groups[]` 新增可选 `quality`，`candy_check.recent_events[]` 可选 `probe_id` | `recent_events` 仍是普通请求。保留 `window`、`hours`、既有状态和秒级时间字段。不要在共享缓存写个人金额。 |
| `router/api-router.go` → `GET /api/option/group_candy_models` 和 `PUT /api/option/` | 继续读抽测候选及配置 `GroupCandyModels`。`model/kkai_group_candy.go` 过滤自动组和自定义组。新保障配置走专用写接口，旧选项写入也须做进行中事件保护 | 检测已开启不代表保障生效。抽测候选列表不能替代全部 GPT 计费型号目录。 |
| `GET /api/log/self` → `controller/log.go` 的 `GetUserLogs` | 对主站本人会话的当页消费记录做一次主库批量查找，追加可选 `quality_ref`。以可信租户、付款人、原请求与实际扣款对应关系核对，歧义只给出待核对标记 | `model/log.go` 的 `assignDisplayLogIds` 会重排显示 ID。`LOG_DB` 可分库，禁止跨库联表、用行号归账、按页过滤后伪造总数。原始消费、既有导出、统计、按 Key 查询均保持原义。 |
| `controller/announcement_receipts.go`、`web/default/src/lib/announcements.ts` | 仅供平台发布公告及其已读、稍后再看。每日返还单进入独立个人消息流 | 公告是面向主站的公开内容，不写个人请求、金额或单号。 |

对 `quality_ref` 仅返回 `{charge_id, state, statement_id?, refunded_quota}`。日志中无可信关联时返回缺省或 `{state:"review"}`，不得声称没有消费或已经到账。使用日志切到「降智保障」筛选时改查下述主库列表，全量过滤后分页。明细从个人单也能独立打开，日志清理不影响历史凭证。原日志的 `usage:read` 令牌不自动得到新增私密字段。

## 权限和兼容性

- 在 `registerKKAIRoutes` 下独立注册，沿用 `/api` 组。本人接口使用 `middleware.UserAuth()`、`DisableCache()`，核对 `middleware.GetTenantScope(c)` 与 `c.GetInt("id")`。缺失上下文拒绝请求，绝不将解析失败当成主站 0。所有明细查询将作用域及归属写进查询谓词。无权和不存在都返回相同的 404。分组访问权变化后仅保留本人已入账的最少凭证，隐藏组名和样本。
- 建议首期平台管理端读写与现有分组设置同为 `RootAuth()`。写操作叠加 `PlatformRootSessionOriginGuard()`、`CriticalRateLimit()`、请求大小限制和审计。本人已读写入用 `SessionCookieOriginGuard()`。在 `middleware/access_token_routes.go` 按 method 和 Gin 完整模板为每条新增本人及管理路由声明 `accessTokenSessionRule`，防止漏放旧令牌。复核 `middleware/audit.go` 的操作名，记录操作者、对象、版本、理由和结果，不记正文、密钥或邮箱。
- `middleware/tenant_features.go` 当前未开放分站的 `/api/status/groups`。默认保持分站隔离。平台和代理账不相互替代。若某组实际承载未覆盖的代理计费，先补齐租户规则、独立账和路由验收，再给该范围开保障，不对已承诺的消费事后删减。
- 新增响应沿用 `common.ApiSuccess` 的 `{success:true,message:"",data:…}`。新业务错误用 `{success:false,code,message}`，文案按项目国际化方式输出。兼容既有 HTTP 200 下的 `success:false`。使用 `common` 的 JSON 封装，限制输入长度、日期跨度和分页，所有新增私有响应禁止缓存。
- ID 在网络上为不可猜测的字符串，`*_at_ms` 为 UTC Unix 毫秒整数，`day` 为北京时间 `YYYY-MM-DD`。`*_quota` 为整数最小单位，单笔不超过既有列容量，汇总用检查过的宽整数。为保证字段类型稳定，所有汇总金额、版本和修订号统一传十进制字符串。单笔金额使用 JSON 安全整数，可能越界的字段在定稿时整体改用十进制字符串。联调文件的整数为算术断言，适配器负责接口转换。分页输入 `p/page_size`（建议 1、20，最大 100），响应复用 `common/page_info.go` 的 `page/page_size/total/items`，同一时间以 ID 作稳定次序。

## 新增读取接口

`GET /api/quality/public` 面向公开首页，仅给 `{promotion_enabled:boolean}`。由服务端核对主站、正式可用组以及发布开关。禁止返回分组列表、隐私数据或试算金额。未发布、超时、旧后端或异常都隐藏宣传，保留原首页，不阻塞主操作。主站 React 父页从同源接口获取开关。现有 Home 的 iframe 沙箱没有 `allow-same-origin`，不能假定 iframe 内 fetch 具有同源身份。仅对配置 URL 经规范化后与主站同源且精确匹配 `/assets/kikai-home.html` 的框架，在加载、开关变化和重新激活时通过 `postMessage` 传公开布尔值。接收方校验父窗口、可信主站来源及消息结构，拒绝其他消息。沙箱若需通配目标，仅向该 `contentWindow` 传无敏感信息的公开开关，绝不下发用户或会话信息，不扩大沙箱权限。自定义外站、租户站和其他渲染分支保持原行为。为避免缓存误报生效，响应使用 `no-store`。

现有可见分组的 `quality` 示例值如下。后端只给实体组下保障结论，聚合入口只展示“以最终计费组为准”。`off` 配合有无抽测配置区分「仅检测」与「未检测」。字段缺失代表暂不可确认。`closing` 在该次恢复前仍可计入。

```json
{"group_uid":"g_fast","mode":"covered","effective_at_ms":1798214400000,"policy_version":"3","event_id":"e_1","evidence_state":"ok"}
```

下表前缀为 `/api/quality/self`。所有读取必须验证当前本人身份。查询不到旧轮次的 `probe_id` 时仅展示原抽测，不能用时间戳猜单号。

| 方法与路径 | 输入与返回 |
| --- | --- |
| `GET /probes/:probe_id` | 只读可见组的独立抽测。返回 `probe_id,group_uid,model,checked_at_ms,status,answer,reason,rule_version`，以及可空 `event{event_id,start_at_ms,end_at_ms,evidence_state}` 和本人 `statement_id`。仅返回允许展示的最终答案，未完成置空。 |
| `GET /statements` | 按 `from_day,to_day,state` 及分页过滤，返回本人的消费日汇总。列表默认最近 30 个自然日，单次查询建议最多 31 天，可翻查更早日期。 |
| `GET /statements/:statement_id` | 返回日汇总、`revision`、实际各来源到账分拆、待核笔数、关联事件及补退批次摘要。明细通过下一接口分页。汇总按整单计算，不随当前页变化。 |
| `GET /charges` | `statement_id,day,group_uid,event_id,request_id,state` 可组合，维度取交集。若无单号或请求 ID 需限制日期范围。包括能说明原因的未命中项，不能把没有归属的诊断记录当作个人消费。 |
| `GET /charges/:charge_id` | 原请求时间、模型、最终组、计费来源、保障快照、关联检测、已生效的其他冲退、每笔入账去向与时间、未命中原因。工单跳转只携带本人可见的请求和凭证引用。 |
| `GET /notifications`、`PUT /notifications/:id/read` | 分页返回 `unread_count` 和每日汇总入口。标读带 `expected_revision`，同一版本重复标读成功，旧版本不能覆盖新内容。 |

**金额与状态**　`awaiting_charge` 等待实扣，`pending` 已核清待日结，`review` 待核对，`credited` 实际入账，`excluded` 不符合条件。事件仍在持续是时间线状态，与明细状态正交。日单按优先顺序派生：存在已退和待办为 `partial`，只有已退为 `credited`，无已退且有争议为 `review`，其余有资格为 `pending`。未命中不单独生成日单。`evidence_state` 为 `ok/gap/review`，不得将灰色自动映射为“已恢复”。

`reason` 示例为 `before_start`、`at_or_after_end`、`not_covered`、`non_gpt`、`no_charge`、`already_refunded`、`missing_evidence`。命中时原因可空。`net_quota = charged_quota − other_refunded_quota − refunded_quota`。`pending_quota` 仅为尚未实际入账且已确认的应退额，未确认金额用 null，禁止参与抵扣。示例为消费当日的一笔，完整的前后状态见样例文件。

```json
{"success":true,"message":"","data":{"statement_id":"st_1","charge_id":"c2","request_id":"demo-2","event_id":"e_1","model":"GPT-5.4","sent_at_ms":1798250700000,"state":"pending","source":"membership","charged_quota":550000,"other_refunded_quota":0,"pending_quota":550000,"refunded_quota":0,"net_quota":550000,"key_restored_quota":0,"credits":[]}}
```

### 日单、通知与过滤

下例为同一批测试数据已到账的日单。用户从日单默认只看参与返还或核对的三笔，用消费日与分组查全部请求时才会看到另外三笔排除项。未命中项可关联判定依据，不参与日单合计。时间、金额按实际凭证聚合。原会员已过期的样例中，`destinations.wallet` 变为 `"1640000"`，`destinations.membership` 变为 `"0"`。

```json
{
  "success": true,
  "message": "",
  "data": {
    "statement_id": "st_1", "day": "2026-12-26", "revision": "2",
    "state": "credited", "event_ids": ["e_1"],
    "due_at_ms": 1798304400000, "last_credited_at_ms": 1798304880000,
    "credited_count": 3, "review_count": 0,
    "pending_quota": "0", "refunded_quota": "1640000",
    "destinations": {"membership": "1250000", "wallet": "390000", "subscription": "0"},
    "supplemental_batches": []
  }
}
```

通知与日单分开编号。通知项给出 `id,revision,read_revision,delivery_day,statement_ids,credited_quota,review_count`。同一发送日内补退，更新同一通知的版本和当日新增额。跨发送日补退可以引用旧单，不能再把此前已通知的金额算作本次新增。日单始终显示该消费日累计值。

## 新增管理接口

前缀 `/api/admin/quality`。所有写入带 `Idempotency-Key`、操作理由及目标版本 `expected_version`。同一作用域、操作者、操作、幂等键和相同参数返回首次结果，参数不同拒绝。先核权限，再判断是否重放，再在事务内检查版本。请求体不能指定应退金额、任意用户、收款钱包或绕过试算。

| 接口 | 约束与结果 |
| --- | --- |
| `GET /settings`、`PUT /settings` | 读取或变更北京时间 `settlement_time`（HH:mm，默认 01:00）、复核配置和调度暂停状态。展示生效日、版本与原因。暂停执行不消灭已产生的资格。宣传另有独立发布条件。 |
| `GET /groups`、`PUT /groups/:group_uid` | 抽测型号、全部计费 GPT 清单、证据覆盖、试算引用、阻断原因、模式与生效时间。写入意图 `enable/disable`，由后端计算状态。启用必须绑定同一配置且核对通过的试算。进行中关闭返回 `closing`。 |
| `GET /events`、`GET /events/:event_id` | 按日期、分组、状态查区间、规则、缺口、受影响笔数和人数。只在授权范围显示归档检测证据。 |
| `POST /simulations`、`GET /simulations/:id`、`POST /simulations/:id/verify` | 选组和日期发起试算，异步返回运行 ID。对比收支和覆盖差异，核对无误后记录审核人、结果版本和依据。不能直接把试算变成正式批次。 |
| `GET /batches`、`GET /batches/:id`、`POST /batches/:id/retry` | 区分消费日与执行日，查询进度、已退、待核、失败类别、批次关联。重试只排队检查可恢复明细，先读取入账凭证。 |
| `GET /reviews`、`GET /reviews/:id`、`POST /reviews/:id/resolve` | 复核缺口、归属与资金去向。提交证据引用、理由和 `recheck/confirm_eligible/confirm_excluded`，保留前后值。只对争议部分重新计算，依据不足维持待核，不直接改余额。 |

错误至少覆盖参数错误 400、未认证 401、权限不足 403、对象不可见 404、版本冲突或幂等键冲突 409、超限 429、能力未就绪 503。具体鉴权响应沿用既有中间件。未准备好须给出可解释的原因，如 `MISSING_CHARGE_COVERAGE`、`OPEN_EVENT`、`STALE_SIMULATION`。写入超时先按原键查证或重试，禁止客户端换键盲发。

## 通知与外部发布

1. **个人日结**　在 `web/default/src/hooks/use-notifications.ts` 和 `components/notification-popover.tsx` 增加独立个人入口。当前只有 notice、announcements、requests，不能借用全站公告或工单已读状态。由[日结任务](05-settlement.md)合并人、日、分组和补退。前端按 host、租户、用户、筛选条件分隔查询缓存，切换身份丢弃迟到响应。
2. **全站弹窗**　[公告草案](materials/announcement.json)只有正文模板。发布时填入实际 RFC3339 `publishDate`，作为新项并入现有公告列表，保留旧公告。`setting/console_setting/validation.go` 校验 ID 唯一、长度 16–64、标题、发布日期和弹窗天数。`notificationId` 保持稳定，现稿 `popupDays=7`。复用 `readKey`、`popupUntil`、读回执、稍后再看和多标签去重。上线前不得提交此配置。
3. **主站注册用户邮件**　[HTML 草稿](materials/email.html)与[纯文本稿](materials/email.txt)供审核。`common/email.go` 提供单封发送能力，本次未找到通用产品群发退订链路。发送前实现或接入退订与拒投名单、收件人快照、地址去重和投递记录。核对正式主站域名和链接，替换 `{{unsubscribe_url}}`。无邮箱、已退订或不可投递者排除，发前再查退订，退订操作不影响个人账务通知。按活动和收件地址唯一，限速分批，确认未交付才重试，结果未知先核对，日志与报表仅保留脱敏信息。
4. **发布边界**　正式保障生效且入口、账务和通知可用之后，首页、公告与客户邮件按同一发布计划启用。未满足条件列为发布阻断，不将缺少退订能力的草稿直接交给 SMTP。营销发送和真实资金写入均不由前端演示或试算触发。
