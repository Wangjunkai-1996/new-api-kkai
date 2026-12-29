# 02 · 实扣凭证与额度返还

**交付目标**　给定一个原始扣费标识，能在主库查出哪次上游请求产生了实扣、该扣款还可以退多少、实际退到了哪里、限额 Key 是否同步恢复。关闭消费日志、重复运行日结、进程在提交后退出，三种情况下结果必须相同。

下文代码路径相对应用仓库根目录。带“新增”或“拟”的表、字段和函数是实施设计。此文不改变现有计价公式，也不引入渠道筛选、停用或切换。

## 1. 先补扣款证据

### 从请求到扣款的接入点

| 当前代码与行为 | 要做的改造 |
| --- | --- |
| `controller/relay.go` 的重试循环会调用 `ResetAttemptTiming`。初始 `RelayInfo.StartTime` 是请求入站时间。切组时 `relay/request_billing.go` 的 `PrepareRetryPrice` 和 `relay/helper/price.go` 的 `HandleGroupRatio` 会刷新价格及分组。 | 每轮分配独立的尝试序号，保留原请求标识。绑定最终产生计费的那一轮，失败后换组要更新，不能复用上轮时间。尊重 `LockRetryGroup` 对已授权持久化计费的约束。 |
| `relay/channel/api_request.go` 的 `doRequest` 已有 `PrepareMembershipDispatch`、`httptrace` 和 `relayClient.Do`。现有 `possiblySent` 只说明可能发出。 | 在传输层记录实际写出证据。把时间采样附在现有 trace 上，按物理发送分开记录成功的 `WroteRequest` 和仅写头、写失败等不确定情况。回调使用并发安全的尝试局部对象，不读写 Gin 上下文，不在网络回调持锁做 SQL。 |
| `relay/common/relay_info.go` 的 `GetBillingModelName` 优先取计费型号，否则取原型号。会员另有 `service/membership_billing.go` 的 `ApplyMembershipReservation` 恢复价格快照和组。 | 以最终计费尝试的 `UsingGroup` 和计费快照核对稳定 `group_uid`，冻结目录版本、计费型号、别名解析和 GPT 归属。归属不清进复核。不能对日志里的通配名、上游映射名或今天的分组名称做前缀猜测。 |
| `service/text_quota.go` 的 `PostTextConsumeQuota` 普通路径先更新用量统计，`SettleBilling` 失败仍可能继续写日志。`model/log.go` 的 `RecordConsumeLog` 允许关闭，`assignDisplayLogIds` 还会生成展示编号。 | 在真实资金变更事务内写凭证。日志仅负责展示与跳转，按当前用户、租户和服务端原业务标识批量关联。禁用日志后明细和日结仍可用。 |

**发送时刻的技术口径。** 建议使用最终计费尝试第一次成功完整写出请求的时间 `sent_at_ms`，以统一校准的 UTC 毫秒保存。重定向、传输重放和部分写出需按传输轮次关联最终响应。存在多个可能计费的尝试而无法归属时转 `review`。不以本地准备调用、用户点击、首字、收尾或日志时间替代。发送前先留存尝试意图，发出后将证据附于原持久化请求，恢复进程也能取得。主库故障导致证据缺失时保留原计费记录，恢复后按持久化意图补扫待核对项，不能通过重新请求上游补证据。

**异步与其他协议。** 对开启保障分组逐一枚举可选的 GPT 计费型号及真实适配器。以下接口并不都经过上述 HTTP 入口。每条可达路径都要能把同一份尝试快照传给最终结算和恢复任务。

- `DoWssRequest` 的握手不等于后续每笔消费。核对 `service/quota.go` 的 `PreWssConsumeQuota`、`PostWssConsumeQuota`，以计费单元对应的业务消息写出时间归属，增量扣款和最终结算只计实际差额。不能把整场实时会话的用量按断开时刻计算。
- `DoTaskApiRequest`、`executeTaskRequest` 对应提交尝试。核对 `model/task_billing.go` 的 `ClaimTaskSubmission`、`PersistTaskSubmissionAcceptance`、`AdjustTaskBillingWithAudit`、`CompleteTaskBillingRecovery`，以及 `model/image_billing.go` 的 `SettleImageGenerationBillingTx`。保存最终提交尝试，不用轮询或恢复时间。只在原业务已确定最终实扣后结账。同一任务的会员与任务两层回调只产生一个原扣标识。
- SDK 直连、自定义适配器、长流、旧的 `PostConsumeQuota` 分支都要做同样的覆盖核对。诊断探针没有用户实扣时排除。普通调用失败本身不触发保障，若实际产生用户扣费，仍要核对该笔资格。保留费用类型，避免把同一笔工具等附加计费拆出后重复返还。

### 原扣事务如何改

`service/billing.go` 的 `PreConsumeBilling` 分派租户、创作、会员或普通会话。仅给 `SettleBilling` 增加一个成功回调无法覆盖所有扣费。

1. **普通会话。** `service/billing_session.go` 的 `BillingSession.Settle` 先提交资金再调 Key，Key 失败时资金可能已生效。`delta == 0` 也会早退。将拟覆盖路径的预扣、追加预扣、最终差额、释放分别改为可追溯的主库原子操作，每一步都在该步事务内同步记录实际资金与 Key 变动。最终差额为零仍写终态，信任旁路预扣零仍可能全额实扣。原会话的进程锁只约束单实例。
2. **事务边界。** 在 `model/` 提供接收同一 `*gorm.DB` 的 Tx 方法，供正常与恢复路径共用。把现有开启独立事务的逻辑提取为 Tx 内核，保留原签名供原调用方使用。数据库条件更新保留余额、限额、欠费和饱和检查。结算重入先查持久化记录，已提交返回原结果，参数冲突进复核。若旧路径已发生资金成功、Key 失败，只补核缺失的一侧。
3. **批量扣费。** `model/quota_reserve.go` 与 `model/token.go` 涉及 Redis 预扣、异步增量和批量入库。`model/wallet_refund_funding_capture.go` 的 `WalletRefundTrackingEnabled` 受环境配置和 `!common.BatchUpdateEnabled` 限制。保证接入的入口从预扣起即有可归属持久化凭证。批量队列接收成功不能视为扣款已落库。若分组有未覆盖的支付路径，试算要报告缺口并拒绝该组正式开启。不能只给部分可用型号或付款方式退款却宣传全组保障。
4. **会员与租户恢复。** 将终态写入放在 `model/membership_billing.go` 的 `completeMembershipBillingTx` 以及 `model/tenant_consumption.go` 的 `SettleTenantConsumption` 已有事务内，覆盖 `model/membership_billing_recovery.go` 的 `completeMembershipRelayRecovery`、租户后台完成及人工核对。预扣释放和已核实的零扣费标记为无实扣。仅有超时、未完成流或未确认成本时保留等待状态。

## 2. 主库记录与唯一性（新增）

一笔原扣对应一个返还上限。下列字段为持久层最小集合，另含创建时间、更新时间和乐观版本。下述唯一约束均包含租户范围。外部查询使用不透明标识并独立校验所有权。

| 表与粒度 | 关键内容 | 约束与访问 |
| --- | --- | --- |
| `quality_charges`，一笔可独立冲退的原扣 | `charge_id`、`tenant_id`、`user_id`、服务端 `request_id`、原业务类型和原业务唯一键、计费单元序号、最终尝试、`group_uid`、`sent_at_ms`、计费型号与目录判定、资金来源、原凭证引用、权益代次、额度单位版本、`charged_quota`、`other_refunded_quota`、`refunded_quota`、Key 变动、结算状态及时间 | 唯一键为租户、原业务类型、原业务唯一键、计费单元序号。类型由最外层权威扣费方决定，同一扣款的不同回调复用此键。按租户、分组、发送时刻、原扣 ID 范围扫描。另按终态更新时间和 ID 补扫晚到实扣。 |
| `quality_refund_items`，一笔原扣的保障决定 | `item_id`、`charge_id`、租户和付款人、归属日、事件与规则版本、资格证据、原因、预计应退、批次、状态、`key_restored_quota`、Key 待核对原因 | 每个 `charge_id` 至多一条正式明细，事件重建、补退、日结重跑均复用。按租户、用户、归属日以及状态、批次分页。 |
| `quality_credits`，一项已提交的资金分配 | `credit_id`、`item_id`、`charge_id`、租户和付款人、批次、原资金分配键、目标账户与代次、去向、金额、入账时间、补偿原因 | 唯一键为原扣与原资金分配键，同一分配按最终净额一次入账，键中不包含日结批次、实际去向或重试次数。拆出多个资金批次时整笔同事务提交。 |

原凭证没有持久化分配与跨路径冲退事件的分支，须补主库子记录。按 `(charge_id, operation_kind, operation_id, allocation_key)` 去重并保存有符号实际增减、原资金批次、权益代次、Key 的剩余与已用变动，引用原业务凭证。操作号由业务产生并在重试中复用。附属记录可由已有不可变明细满足，不能依赖临时 JSON 日志。原扣金额一经终态即冻结，后续独立加收需有新的可验证原扣标识。以实际 Key 行 ID 关联，不存密钥、请求正文、用户回答或推理过程。

## 3. 资金适配器

### 钱包

- `service/funding_source.go` 的 `WalletFunding` 分跟踪和普通余额两路。跟踪路径以 `WalletRefundUsage.State == "settle"` 的 `FinalQuota` 及实际变化为依据。存在 usage 行不代表已有批次分配，必须同时核对扣款时是否已纳入资金跟踪。会员回退钱包时，`MembershipWalletSource` 使用 `walletRefundUsageKey("membership", requestID)`，这笔只归钱包。
- `model/wallet_refund_funding_usage.go` 的 `setWalletRefundUsageTx` 会拒绝把已结算记录改成释放。增加独立的保障冲回方法，保留原 usage 与 allocation。对可核清的原批次，将应退部分从 `ConsumedQuota` 转回同一批次 `AvailableQuota`，并增加用户可用额度。保持 `Total = Available + Reserved + Consumed + Frozen + Cleared`，不解冻其他用途占用，不改变原价条款。使用 `classifyWalletRefundChange` 标记本次变化，更新 `bumpRefundWalletVersion`，复核 `WalletRefundFundingQuoteTx` 和历史现金退款占用。存在冲突时仅暂停相关原扣。
- 原扣中有 `UnfundedQuota` 时按尚未冲回的欠款、已覆盖的原批次逐项核算。欠款段只冲减原欠款并回补用户余额，不虚构充值批次。同步修正 `model/wallet_refund_pending_billing.go` 的在途判断，按原欠款扣除已有冲回后判断。有后续充值抵扣但无法还原分摊时进复核。
- 普通余额仅凭新增的同事务实扣记录返还。扣款后账户刚切换到批次跟踪时，先映射期初凭证，无法映射则复核。过期权益补钱包使用独立非充值来源和稳定分配键，可复用 `creditWalletGiftTx` 的入账与来源捕获逻辑。不得创建新现金本金、发票或返利资格。核对新来源在资金校验、历史核对和展示中的处理。

### 会员

以 `MembershipBillingRecord.State == "settled"` 的 `ChargedQuota` 为准。`ActualQuota` 是评估值，`ExcessQuota` 由平台承担。保留原记录，不能调用 `ReleaseMembershipBillingTx` 退款。

原账户属于付款人、仍为当前账户、未过期且权益连续时，减少 `AmountUsed`，保持 `AmountReserved` 不变。若为 `MembershipExhausted` 且恢复后有可用额度，按账户规则恢复活跃。不要仅用 `ActiveAt` 判断，它会排除耗尽账户。`model/membership_order.go` 中有效期内续费、升级会沿用同一账户并增加 `Revision`，版本变化本身不表示额度重置。换卡、已过期、实际发生重置或会冲减新一期用量时补钱包。证据矛盾时不擅自选择去向。

### 订阅

`model/subscription.go` 的 `SettleUserSubscriptionDelta` 会将超出余量的正差额截断。原扣按已生效预扣、追加预扣及最终实际 `applied` 代数相加，不能用申请差额计算。`RefundSubscriptionPreConsume` 处理预扣撤销，不适合结算后返还。

新增权益代次计数，随 `resetUserSubscriptionTx` 和 `maybeResetUserSubscriptionWithPlanTx` 真正重置用量的事务递增，手动重置也必须覆盖。管理员可重置用量而不推进 `LastResetTime`。预扣及差额分别冻结本次生效的代次。日结时在锁内确认有效期、应重置边界、当前代次及原分配。仍有效的同代额度冲减 `AmountUsed`，失效部分补钱包。跨重置请求按实际扣费代次分配，所有分配沿用原始请求的发送日。已用不足或无法归属时进入复核，不能截到零后宣称足额返还。

### 限额 Key

同步恢复这笔原扣对该 Key 产生的可逆净变动，单独记录剩余限额与已用量。不能直接调用会异步改缓存和分批写入的 `IncreaseTokenQuota`。核对原 `tenant_id + user_id + token_id`，对同一有效限额 Key 在原事务内更新，剩余不越上限，已用不为负。预扣释放、部分冲退和已回补金额必须扣除。会员核对 `TokenQuotaDebited`、`TokenReserved`、`TokenRefundUnapplied` 与 `TokenUsedRefundUnapplied`。普通路径的无限额 Key 也可能写统计，不能将其转换成可用限额。Playground 未扣 Key 就不补。

已删除的 Key 不重建，用户照常收款。遇到管理员重置、模式切换、限额溢出等无法直接恢复的情况，记录可证实的已恢复量和独立待核对项，不能覆盖新限额或再次给用户入账。数据库写入错误应回滚整个事务。后续只处理未恢复的 Key 差额，按原扣与 Key 操作唯一键去重。

### 租户

`service/tenant_billing.go` 的 `RecordTenantConsumptionResult` 调用先持久化结算意图，只有 `model/tenant_consumption.go` 的 `SettleTenantConsumption` 成功提交才取得终态。用实际客户的 `ActualQuota` 和原 `QuoteID` 核账，禁止按主站用户或当前倍率返还。`model/reseller_settlement.go` 的 `ReverseResellerSettlementTx` 处理代理利润冲正，不会恢复客户余额、Key 或原支付分配。

如租户需启用，须将客户额度、原支付批次、代理待结或已释放利润、精确尾差、平台成本纳入同一核对方案，明确成本承担方。不能自动将保障等同于代理拒付。租户未完成独立适配时该租户不能开启，不能由主站开关自动继承。

### 与其他冲退共用上限

从 `service/task_billing.go` 的 `RefundTaskQuota` 分别跟进旧任务与持久化任务，核对 `model/task_billing.go` 的 `RefundTaskBillingWithAudit`、`refundTaskBillingTx`、负向计费调整，以及 `model/image_billing.go` 的 `RefundImageGenerationBillingTx`。按资金变化所处的阶段分类，不能看到函数名带 Refund 就减少保障应退。

- 最终扣款前的撤销或调低只影响原扣终值。结算后的原消费退款才增加 `other_refunded_quota`，同步记录其恢复的原资金分配和 Key 数额。
- 人工冲退必须带原扣标识、原分配和独立操作号。历史数据仅凭用户、金额和相近时间无法确认时进入复核。禁止凭独立赠额自动冲抵。
- 保障先退清时，后到的业务退款记录“已由保障覆盖”，资金增量为零。需要冲正成本、利润或业务状态的操作继续做独立核算。其他冲退先完成时，保障只补剩余分配。历史入口无法共享事务的，先完成改造再开启相应范围。

## 4. 日结调用的原子操作

服务层按原扣分页调度。日结在同一事务内核实资格并通过 `postQualityRefundTx` 完成入账、批次和待通知记录。清理离开保障范围的临时明细前，先核对历史入账标记与凭证。发现冲突时保留明细并转复核。网络调用和批次遍历均在事务之外。

1. 在事务内先按[日结任务](05-settlement.md)校验当前 leader fence 和批次执行权，确认正式模式。试算使用同一个纯计算器，只读获取快照，结果写隔离的试算报告，不新增或修改正式原扣、返还决定与入账凭证、不发通知、不改限额。
2. 用只读定位信息确定原始锁链。任务或创作先锁对应业务行，租户先锁消费记录。会员沿用 `lockMembershipUserTx` 的用户、会员状态、原请求、账户、Key 顺序。普通钱包按用户、原 usage、批次固定顺序、Key，订阅按原订阅再核对 Key。涉及失效转钱包时先锁同一付款人再取权益。遵守原业务锁序，禁止持用户锁反查并锁任务行。
3. 取得原业务锁后，以相同顺序锁 `quality_charges` 和正式明细。所有其他返还入口须在变更前使用同一原扣互斥与额度上限，包括任务退款、人工冲退、恢复补偿。普通充值提现、预扣差额释放与赠额不计为同笔冲退。按已成功操作去重重算，存在待确认的并发冲退先复核。复核策略版本、事件边界与原付款人。
4. 在有界整数内按顺序验证 `0 ≤ other_refunded_quota ≤ charged_quota`、`0 ≤ refunded_quota ≤ charged_quota - other_refunded_quota`，再计算 `remaining = charged_quota - other_refunded_quota - refunded_quota`。越界、单位版本不明、证据冲突进 `review`。已入账重放返回原凭证。首次无剩余记 `excluded` 并保存原因。未最终实扣为 `awaiting_charge`，已命中待结为 `pending`。
5. 在锁内重新验证去向与所有分配。逐项变更账本，插入 `quality_credits`，更新原扣的累计保障实退、Key 结果、明细为 `credited`，并在同一事务落 `quality_outbox` 待汇总记录。校验受影响行数和分配合计。提交前确认执行权仍有效。仅在提交后按付款人、Key、会员执行缓存失效或权威值刷新，失败持久化重试。禁止缓存重试再写余额。
6. 事务结果未知时，先从主库用原扣和唯一分配键查询凭证。有完整凭证则只恢复后续任务，状态矛盾则复核。无凭证且能确认上一事务未提交，才重新计算。多笔中部分失败，汇总仅计已提交金额。用户净支出扣除实际已退，预计值不抵扣，原始计量、请求次数和渠道成本保留。

在同一 PostgreSQL 事务内按上述顺序使用 `lockForUpdate(tx)` 锁定记录，按锁定后的实扣和已退凭证重算剩余额度。用唯一约束和版本条件更新防止重复入账，核对受影响行数。跨表写入错误必须整体回滚。额度为最小整数单位，单次变更和聚合都检查目标列范围。使用 `common` 的 JSON 和额度工具，避免用浮点金额重算账单。

## 5. 账务验收样例

以下用整数 quota 表示金额。以隔离数据库、固定时钟、真实事务和独立连接验证。每例同时断言余额、原记录、Key、明细、入账分配和待通知事件，避免只断言返回值。

| 场景 | 必须观测到的结果 |
| --- | --- |
| 首轮组 A 在 10:04:59.999 失败，组 B 在 10:05:00.000 发出，B 的保障区间为 [10:05, 10:15) | 仅 B 命中一次。10:15:00.000 发出的新请求排除。关闭消费日志后结果相同。 |
| 23:59:59.900 发出，次日 01:10 完成实扣 80，前一日已跑完日结 | 原归属日先等待，后续批次补 80 一次，不能按完成日再开第二笔。 |
| 会员评估 90，原实扣 70，其他已退 20 | 仅补 50，净支出 0。续费但原账户连续时回原账户。过期换账户则补钱包 50，新账户用量不变。 |
| 订阅首扣 40，追加 10，结算申请再扣 20，实际只扣 10，Key 实扣 70 | 应退 60，Key 单列恢复 70。手动重置未推进时间时补钱包 60，不动新周期。 |
| 钱包本金批次 40、赠额 15、已核清未覆盖欠款 5，余额为 -5 | 回补 60 后余额 55。两批次可用各恢复 40 和 15，欠款冲回 5，无新增付款。另测现金退款冻结冲突转复核。 |
| 普通预扣等于实扣、信任旁路预扣为零、资金已提交但 Key 失败 | 前两项均有终态凭证。后者只按可证实的 Key 变动处理，不能将已提交资金误作预扣释放。 |
| 试算重跑、双实例争抢、管理员同时部分冲退、事务提交后断连 | 试算无经济写入。正式路径所有渠道累计返还不超过原实扣。单个原分配仅一张入账凭证，账户与凭证合计一致。 |
| 会员恢复进程晚到、已删除 Key、租户同名组、同一 ID 跨租户查询 | 恢复后只入账一次。删除 Key 不挡用户返还。租户独立归属，不能读写其他租户账本。 |
