# 14 · 个人回执与到账流水接口

本文是[蓝盾交互方案](13-receipt-plan.md)的后端开发规格。新增两条本人只读查询，沿用现有标读接口。金额以主库已提交的保障入账分配为准。日单按**消费日**归档，回执按**到账日**汇总，钱包和会员明细按**实际去向**筛选。联调使用[合成样例](fixtures/receipt-journey.json)。

## 1. 接入边界

下表路径均以 `/api/quality/self` 开头。

| 状态 | 请求 | 用途 |
| --- | --- | --- |
| 拟新增 | `GET /overview` | 个人累计、最新未读回执、最早待日结单、待核数、当前保障与日结状态 |
| 拟新增 | `GET /credits` | 按通知版本查本次回执，或按到账去向查正向流水。按请求分页 |
| 已有 | `GET /notifications`、`PUT /notifications/:id/read` | 分页回查通知、显式标读。保留现有字段和写入条件 |
| 已有 | `GET /statements`、`GET /statements/:id`、`GET /charges`、`GET /charges/:id` | 最近日单、历史归档、待日结清单、单笔凭证及完整分配 |
| 已有 | `GET /probes/:id` | 已完成且当前可见的抽测。检测列表沿用 `GET /api/status/groups?window=1h` |

1. 在 `router/quality.go` 的 `self` 组注册两个 GET，在 `middleware/access_token_routes.go` 按完整方法和路径分别登记 `accessTokenSessionRule`。保留 `DisableCache → UserAuth → QualitySessionRequired`，主站作用域必须存在且为 0，会话用户必须等于当前认证 ID。拒绝访问令牌、分站及代查，不扩展租户白名单。私有响应始终 `no-store, private`。
2. 在 `controller/quality.go` 中给新请求单独解析参数，再用 `service.QualitySession` 获取 `QualityReader`。建议在 `model/quality_receipt_read.go` 实现 `Overview`、`Credits` 和两者共用的通知范围查询。采用显式 DTO、`common.ApiSuccess`、`qualityError` 及项目 JSON 封装。保留 `qualityFilter` 对旧查询的日期逻辑，新请求不要自动套入消费日过滤。沿用 `QualitySessionRequired` 已有的 `QualityReady()` 检查。严格解析原始查询串，解码错误也按 400 处理。缺失必要的服务端配置时按 503 处理。
3. 只用 `reader.DB` 指向的主库。每个新 GET 在独立的 PostgreSQL `READ ONLY, REPEATABLE READ` 短事务中完成校验、计数、聚合和取页，所有查询都用传入的 `tx`。沿用请求上下文、取消和超时，禁止加行锁。普通默认事务的多条语句可能看到不同版本。两次 HTTP 请求各有快照，通知翻页依据版本校验。去向分页没有版本令牌，排序只能保证同一数据集稳定。到账导致结果变化时丢弃旧页并从首页刷新，禁止累计不同快照的页合计。
4. 所有个人表、子查询和批量回查同时限制 `tenant_id=0`、`user_id=认证付款人`，连接时校验同租户、同用户和业务键。共享批次、策略、事件没有付款人字段，只能从已授权记录或可见实体组关联。不可仅凭请求号、批次号或客户端提供的用户标识取数。禁止跨 `LOG_DB` 联表、用日志行号对账，禁止返回另一个付款人的金额或计数。
5. 不改账本、表结构、结算规则、凭证或投递任务。GET 不补建策略、不试算、不重查争议、不投递、不标读、不调用余额或 Key 恢复逻辑。无邮件、公告及订阅写入。唯一写请求是现有的本人显式标读。

## 2. 金额与时间

成功响应沿用 `{success:true,message:"",data:…}`。本章字段均指 `data` 内部。两条新接口统一以下规则，旧详情的数字型单笔字段保持兼容。

- 所有金额含 `quota`、`*_quota` 和 `destinations` 内的值，均为非负整数最小额度的十进制字符串，零为 `"0"`。版本也是十进制字符串。禁用浮点数、指数、千分符和货币符号。单笔实扣上限 `2,147,483,647`，单次分配必须为正且不超过本笔剩余可退额。PostgreSQL 以 `numeric` 求和，范围检查后转为十进制字符串，汇总和版本上限 `9,223,372,036,854,775,807`。越界拒绝展示，不能截断、饱和或以零替代。
- 计数、页码、Unix 毫秒时间戳为 JSON 安全整数，非负且不大于 `9,007,199,254,740,991`。真实发生时间必须大于零。日期为 `YYYY-MM-DD`，按 `model.QualityZone` 北京时间解释。一天的入账时间范围为本日零点至次日零点，含起点、不含终点。ID 是不透明字符串。
- `net_quota = charged_quota − other_refunded_quota − refunded_quota`。先验各项非负、减数不超过剩余额度，再计算。待日结不抵扣净支出。业务冲退、已被保障覆盖的业务调账、Key 恢复均不增加保障实退。金额换算由现有展示层处理，不能从展示值反推账本。

## 3. GET /overview

不接收查询参数。返回以下字段，不随历史列表页码或近 30 天窗口变化。

| 字段 | 类型和取值 |
| --- | --- |
| `as_of_ms` | 本次读快照的服务端时间。整次查询共用一个时间基准 |
| `coverage_active` | 布尔。本人当前可见实体组中，至少一组有效策略为 `covered` 或 `closing`，且通过 `ActiveQualityTargets(tx, policies)` 的覆盖检查 |
| `settlement_paused`、`settlement_time` | 布尔及北京时间 `HH:mm`。读主站 `QualitySettings`。暂停、维护桥接或限量试付期间对普通日结均置暂停，保留历史及预计金额，隐藏时间承诺。不暴露试付名单 |
| `lifetime` | `{credited_quota,credited_count}`。本人历次已提交的正向保障分配之和与不同 `charge_id` 的数量。无入账时为 `{"credited_quota":"0","credited_count":0}` |
| `unread_count` | 本人所有 `read_revision < revision` 的通知条数。按通知计数，同日多次补退只占一条 |
| `review_count` | 本人全部非排除日单下 `QualityRefundItem.state='review'` 的请求数。不含待实扣、单独的 Key 异常或管理员复核记录数 |
| `receipt` | 最新未读到账通知的快照，无未读时显式返回 `null` |
| `pending` | 最早到期且仍有待日结金额的一张消费日单，无此项时显式返回 `null` |

**回执。** 在全量本人未读通知中按 `delivery_day DESC, id DESC` 取首条，不能只在通知列表第一页查找。返回以下字段。

| 字段 | 取值规则 |
| --- | --- |
| `id, delivery_day, revision, read_revision` | 本人 `QualityNotification` 原值。版本满足 `0 ≤ read_revision < revision` |
| `credited_quota, credited_count` | 本通知已投递范围内分配总额和去重请求数。金额必须与通知已存金额相等。禁止将版本号当作笔数 |
| `destinations` | 必含 `wallet, membership, subscription` 三键，缺少某去向记 `"0"`，三项之和等于 `credited_quota` |
| `last_credited_at_ms` | 本通知关联分配的最大 `credited_at_ms`，不使用通知查询时间、日结计划时间或批次启动时间 |
| `day, statement_id` | 只关联一张本人日单时返回该消费日和单号。多张日单时两者均为 `null`，通过下节明细逐笔溯源 |
| `full_refund` | 仅当通知范围非空，每笔实扣已结且为正、无其他实际冲退、保障分配合计等于实扣、净支出为零，且对应日单无待核项、这些请求无 Key 待核和匹配的开放复核，才返回 `true`。只支持描述这批请求，不能推断全天全退 |

开放复核按原扣号或该笔所属组和派发时刻匹配，沿用 `qualityEvidence` 的区间边界及排除条件，采用只读 `EXISTS`，不要调用其加锁逻辑。仅有其他冲退或复核时仍展示真实入账，`full_refund=false`。账实不平按第 6 节失败处理。

**待日结。** 按本人日单关联的 `i.state='pending' AND i.pending_quota>0` 明细聚合，按 `due_at_ms ASC, day ASC, statement_id ASC` 取第一张。返回 `{day,statement_id,due_at_ms,pending_quota,pending_count}`，金额与笔数只计这些明细。日单可能为 `partial` 或 `review`，不能只查 `statement.state='pending'`。校验实扣已结且未入账，待退额度等于实扣减其他实际冲退。待实扣、待核及已退项不计入。展开用 `GET /charges?statement_id=…&state=pending`，核对首屏笔数，发现变化刷新日单和概览。

`due_at_ms` 取原日单保存的日结起点。晚到实扣、补核、探测等待及积压都可能顺延，过期后只提示处理进度。待日结没有到账通知 ID，不增加未读数。已退与待日结可以同时存在，分别返回，展示优先级见[前端规格](15-receipt-ui.md)。

**检测入口。** 可见性沿用 `QualityReader.Visible`，排除自动聚合入口，读取主站当前策略 `version_slot=0`。保障开关只表示覆盖范围，不证明最近检测正常。公开推广开关不能替代本人覆盖判断。检测条取分组接口中可见组的 `candy_check.recent_events`，按 `checked_at_ms` 或旧字段 `ts × 1000` 过滤最近 60 分钟。遵循 `service/quality_detection.go` 的组与探针口径，`generated_at` 以秒计。该数组有条数上限，普通 `recent_events` 是请求记录。无样本、不可用、证据缺口和过期状态不能补成绿色。无权访问原组时保留本人资金凭证，隐藏组、事件和样本入口。

## 4. GET /credits

严格解析两种互斥查询。均支持 `p`、`page_size`，默认 1 和 20，上限分别为 1,000,000 和 100。仅接受正十进制整数，先校验再算偏移。重复、未知、空值、非法组合或越界返回 400。不要直接套用会修正部分非法输入的 `common.GetPageQuery`。

| 查询方式 | 参数 | 范围和顺序 |
| --- | --- | --- |
| 通知明细 | 必传 `delivery_day`、`notification_id`、`expected_revision` | 只取该条通知在指定版本已汇总的请求。按 `sent_at_ms DESC, charge_id DESC` |
| 去向流水 | 必传 `destination=wallet`、`membership` 或 `subscription` 之一。可加单个 `delivery_day` 或成对 `from_day,to_day` | 仅取命中去向的实际入账。按命中分配的 `MAX(credited_at_ms) DESC, charge_id DESC` |

通知 ID 按现有存储长度限制为 1 至 40 个字母、数字、下划线或连字符。版本为正十进制 int64 字符串。先按本人、ID、到账日查通知，已读也能回查。不存在、越权或年月日不匹配同为 404。只有本人匹配的记录版本变化才返回 409。服务端只维护最新版本，旧版本返回 409，不允许退回当前全日数据。

去向模式日期按到账日过滤。日期必须真实有效，双端区间含首尾，使用 `QualityDateRange`，缺省为今天及前 29 个自然日，显式最多 31 个自然日。单日不套默认窗口。不能混用单日和区间，不接受裸到账日、消费日 `day` 或前端自行传入用户 ID。需要翻查更早流水时向前移动窗口。

响应为 `{page,page_size,total,items}`。先匹配全量请求并按 `charge_id` 去重，再计数、排序、分页，最后批量取本页分配。空页 `items=[]`，保留实际 `total`。同一请求的多条分配不能断页。

| `items[]` 字段 | 含义 |
| --- | --- |
| `charge_id, statement_id, day, delivery_day` | 本人原扣、所属消费日单、消费日、实际到账日 |
| `source, model, request_id, sent_at_ms` | 原扣来源、计费模型、请求引用、派发时间。请求号仅供查阅，不作为唯一关联键 |
| `charged_quota, other_refunded_quota, refunded_quota, net_quota` | 整笔实扣、其他实际冲退、整笔保障实退和整笔净支出，全部按原请求口径 |
| `credits[]` | 非空，每项只含 `{credit_id,destination,quota,credited_at_ms}`，按 `credited_at_ms ASC, credit_id ASC`。通知模式返回完整分配，去向模式只返回命中分配 |

例如一笔订阅扣款分流到钱包和订阅，两处各展示一行，各算本去向 `credits[].quota` 的和，个人累计只算一笔。原钱包扣款也可拆成多条钱包分配。点击行以 `charge_id` 查旧详情。会员转入钱包可能由权益到期或账户更替引起，缺少历史原因时只写“原会员额度转入钱包”。不能根据当前会员状态倒推原因。钱包入账可能抵扣欠款，不代表可提现余额等额增加。

### 请求对照

样本 `paid` 的三组读取如下。响应体依次取 JSON 的 `overview`、`credits` 和 `by_destination.wallet`。通知查询中的版本只表达当前所见快照。去向模式以 `ledger_day` 作为到账日。

```http
GET /api/quality/self/overview
GET /api/quality/self/credits?delivery_day=2026-12-31&notification_id=NT-20261231&expected_revision=3&p=1&page_size=20
GET /api/quality/self/credits?destination=wallet&delivery_day=2026-12-31&p=1&page_size=20
```

到账通知返回三笔，钱包返回两笔。待结样本改用 `GET /api/quality/self/charges?statement_id=ST-20261230&state=pending&p=1&page_size=20`。已读后仍使用原三元组回查。版本冲突时的错误体为 `{"success":false,"code":"VERSION_CONFLICT","message":"VERSION_CONFLICT"}`。

## 5. 如何核对到账范围

实现时参考 `model/quality_settlement.go` 的 `postQualityRefundTx`、`checkQualityDelivery` 和 `model/quality_ledger.go` 的入账约束。读取时采用以下集合，避免逐笔调用结算检查函数。

1. **已入账集合。** 以本人 `quality_credits a` 为准，关联 `quality_refund_items i` 时同时匹配 `charge_id,item_id,batch_id`，关联 `quality_charges c` 匹配原扣，关联 `quality_statements s` 匹配单号和消费日。以上均带同一租户和付款人。共享 `quality_batches b` 只按租户、批次、消费日关联，使用 `b.delivery_day`，禁止取全批金额或笔数。校验 `i.state='credited'`、`pending_quota=0`、`QualityDay(a.credited_at_ms)=b.delivery_day`，每笔全部正分配之和等于 `c.refunded_quota`。对已退请求严格核验 `c.charged_quota - c.other_refunded_quota = c.refunded_quota`，单纯不超额不足以证明完整入账。累计和去向流水不依赖通知是否投递。
2. **通知集合。** 先限定本人通知，再按同一租户、付款人、`notification_id`、`delivery_day` 和 `pending=false` 找 `quality_outboxes o`。按 `o.charge_id` 和 `o.statement_id` 映射已入账集合，逐笔核对 `o.quota`。确保投递集合与关联成功的原扣集合一致，整集合金额等于 `QualityNotification.credited_quota`。通知明细复用这一集合，不凭 `statement_ids` 拉整张日单，不按同日全部流水替换。
3. **防止重复。** 先把分配按原扣汇总，再与每笔唯一的明细和投递行核对。按去向分组时只加分配金额，禁止在分配连接后重复加原扣或投递金额。使用左连接异常标记或反向缺失检查识别孤行，不能让内连接悄悄吞掉异常。去向过滤前须能核对本笔完整分配，响应时再裁剪。

同日新入账可能先进入累计及钱包流水，随后才进入通知。例中 12 月 30 日三笔在 12 月 31 日入账，若前两笔已投递共 `"440000"`，第三笔 `"180000"` 仍在待投递队列，当前回执只能展示两笔。全部投递后同一 ID 的 `revision="3"` 对应三笔 `"620000"`，其中钱包 `"380000"`、会员 `"240000"`、订阅 `"0"`。客户端用新版**替换**旧版，不叠加两次快照。跨到账日的补退产生另一日通知，仍归原消费日单。若同日补退来自多张日单，通知合计照常展示，消费日期在明细逐笔确认。

## 6. 标读、失败与验证

- 复用 `PUT /api/quality/self/notifications/:id/read`、`SessionCookieOriginGuard` 和 `QualityReader.MarkRead`。仅在用户明确确认后发送 `{"expected_revision":"3"}`，沿用 1 KiB 请求体限制。按本人、ID、精确版本更新 `read_revision`，同版重复成功，返回 `data:true`。只读展开、跳转、轮询与关闭均不得写入。成功后刷新通知和概览，不连播旧未读，不触发资金刷新任务。
- 参数错误 `400 INVALID_REQUEST`，不可见对象 `404 NOT_FOUND`，版本冲突 `409 VERSION_CONFLICT`。冲突时丢弃该版本分页结果，重拉通知与概览，要求对新版重新确认。认证、来源及限流沿用中间件。未就绪、查询失败、金额异常或账实不一致返回 `503 QUALITY_UNAVAILABLE`，禁止返回伪零、部分合计或内部错误。模型内部的数据不平不能直接透传为 `ErrQualityConflict`，该错误会被映射成 409。只把本人通知的版本冲突映射到 409。日志只留请求追踪、失败类别及耗时，不记录凭证正文。
- 旧后端缺少新 GET 或返回非预期结构时，保留既有通知、日单与单笔入口，隐藏无法验证的合计和动效。旧客户端仍使用原路由和字段类型。单条资料不可见与整个新能力缺失要分开处理。
- 性能验证优先核对 `idx_quality_credit_user`、`idx_qi_day`、`uq_qs_day`、`uq_qn_user` 及投递表通知索引。以本人范围聚合，首屏不返回明细数组，页内批量取分配，查询次数不随页内请求数增长。全历史累计仍有与本人历史量相关的成本，已有额度索引未覆盖到账时间和去向排序。在隔离 PostgreSQL 用高历史量、多分配和深页样例检查执行计划、扫描量、超时与取消。需要新索引时另行评估，不在此规格中改表。
- 交付前按[验收矩阵](16-receipt-qa.md)核对会话路由登记、越权不可见、并发补退与标读、跨日补退、拆分分页及 GET 零写入。比较前后原扣、入账分配、日单、待投递、通知、钱包、会员、订阅和 Key，标读只允许目标版本的已读位发生变化。
