# 会员转钱包暂占优化

2026-12-07 · 开发规格 · 依据 NewAPI `978fae04e` 源码及同日匿名账本样本。

## 目标和首版决定

客户应能继续调用模型，并从现有钱包页看清可用余额、正在核对的额度和当天实际扣费。优先减少失败请求造成的暂占，再缩短可确认请求的释放时间，最后控制并发请求占用的金额。首发交付余额说明、已有终态快路径的定向修复，以及渠道异常止损。钱包减占独立上线，首批限符合条件的同步文本请求。已登记的同步 Relay 无证据补偿继续按现行两小时规则复核。跨服务终态凭据单独交付，可并行设计。

一次会员转钱包事件的匿名样本如下。北京时间 20:30–21:30，渠道 32 的 101 笔异常请求累计产生 $93.01 钱包暂占。22:57 已自动释放 50 笔、$42.00，仍暂占 51 笔、$51.01。账户当天 87 笔钱包结算共 $3.27。该时段还记录了 104 条网关 503，以及 2 条带上游 200 且已经开始输出诊断的 502。账本足以确认可用余额受影响，故障阶段仍需逐类取证。

用候选公式对 101 笔全部计算，累计预扣面额从 $93.01 降至 $25.25，减少约 73%。这是**公式上限估算**。入选资格、风险余量、同时在途和请求到达顺序决定实际改善。上述请求在不足两小时内集中到达。按 $10 单会员风险上限，同一波最多减少 $10 同时在途额度。这个试点预算下的减占单独解决不了集中故障，渠道止损与可信凭据仍是恢复可用余额的主要手段。当天 87 笔已结算请求套用公式时均能覆盖实扣。跨会员、多模型回放是试点确认依据。历史账本缺少的请求资格信号须标为未知。

## 谁负责什么

| 角色 | 开发文档 | 交付顺序 |
| --- | --- | --- |
| 账务后端 | [账务与风险开发文档](billing.md) | 先交付余额读模型所需的账本口径，再交付按会员启用、可关闭的新减占。 |
| Relay 与运维 | [终态收尾、渠道处置与灰度](relay-operations.md) | 先完成异常分类、可信终态与渠道观测。跨服务凭据单独验收。 |
| 前端与 QA | [钱包、会员页与验收](frontend-qa.md) | 用约定的读模型接入现有页面，同步验证接口兼容和操作体验。 |

本文定义资金政策、先后依赖和发布判据。各开发文档给出模块落点、契约与测试编号。账务负责人复核所有资金路径，Relay 负责人复核证据分类与切换行为，前端与 QA 负责人复核显示口径及端到端场景。涉及两份文档的接口，在同一变更中同步更新。

## 第一批交付

| 编号 | 可验收要求 | 负责人 |
| --- | --- | --- |
| HOLD-01 | 当已有可信事实确认请求未派发、明确被拒绝且无费用，或最终零费用时，尽可能在请求收尾释放。若已获得本请求的可信最终或可结算的部分用量，按原资金来源、冻结报价与账本上限结算并释放余量。 | Relay、账务 |
| HOLD-02 | 当请求可能已经执行、用量未知时，保留账本待复核。网关 503、超时、断流或消费日志为空属于待取证；请求是否可重试仍由现行派发语义决定。满两小时且满足运行和证据条件时，由已有后台任务处理。 | Relay、账务 |
| HOLD-03 | 当同渠道异常持续产生未知暂占时，按渠道、模型、分组与可证实的失败阶段统计。只有兼容请求、容量和健康均验证通过的备选渠道才参与新请求分流。路由操作按现有运维授权执行。 | Relay、运维 |
| HOLD-04 | 钱包与会员页展示钱包可用余额、会员转钱包暂占的金额和笔数，并说明整笔回退。今日钱包结算按明确的币种、时区、来源和结算口径显示。余额与这批暂占取同一主库快照，查询失败时显示不可用或标注上次快照时间。 | 账务、前端、QA |

**开发先交付第一批。** 读接口和异常回归可以并行。前端接入依赖已冻结的接口契约。修复有可信终态却未及时收尾的路径时复用已有账本和后台恢复；仅在现有行为缺口被复现时改动对应分支。

发送后用量未知且只见本地错误的客户仍按现行两小时核账，页面提示预计流程及已知状态。查看异常明细或对外答复时，用实际账本时间说明何时开始复核。成熟的可信凭据可以进一步缩短这段等待。

## 钱包减占试点

**HOLD-05** 当有效会员的完整会员报价放不下、已有业务规则要整笔转钱包时，先完成原有钱包和有限令牌的全额报价校验，再判断钱包减占资格。首批使用明确的会员名单，仅覆盖可识别的同步纯文本 HTTP，并验证实际派发的输出上限及定价边界。缺少明确有效输出上限时按完整报价预扣，由客户端继续决定其输出参数。普通钱包、非默认计量路径、工具、多模态、外部会话、会改变费用条件的渠道覆盖、异步任务和实时会话走原路径。报名范围和模式须在服务端控制。

**HOLD-06** 用冻结报价中的额度换算计算以下额度，账本一次性保存原报价 `Q`、实际暂占 `H` 和政策版本。政策设置只影响新预扣，已写入的 `H` 继续参与请求重试、退款、后台核账和回退后的结算。

| 初始试点参数 | 值 |
| --- | --- |
| 完整报价上限 | `0 < Q ≤ $2` |
| 暂占 | `H = max(Q − $2, min(ceil(Q / 2), $0.25))`，在额度单位运算并限制为 `0 < H ≤ Q` |
| 潜在少收 | 每笔初始占用预算 `Q − H`，只接受能正确计算并实际减占的记录 |
| 单会员风险预算 | $10 |
| 全站风险预算 | $50 |
| 预算累计 | 所有仍在途的 `Q − H`，加最近 24 小时已经实现的新增少收 |

已知实际应收 `A` 时，实扣 `C = min(A, H)`，其余原路释放。试点新增少收为 `max(0, min(A, Q) − C)`，超出原报价的既有差额另计。未知结果按现有路径释放时，面额、迟到可信凭据和平台潜在成本独立计量。试点增量风险与未知补偿风险能分别对账。额度取整、快照版本和账务事务见账务开发文档。比如钱包足以通过 $1 全额校验且预算有余时，只预扣 $0.25。若实际应收 $0.12，实扣 $0.12 并释放 $0.13。若实收应为 $0.40，实扣 $0.25，平台因策略少收 $0.15。

**HOLD-07** 当策略关闭、资格无法证明、额度不足以减占、预算耗尽或预算读取不可靠时，使用完整预扣路径或该路径原有的额度错误。可安全恢复的预算查询失败应允许以全额继续。账本、钱包资金批次、原令牌和缓存异常仍按资金事务与已有补偿流程处理。首批支持开关关闭后的自然结清和代码回退前的兼容验证。若定向实现证明史料或索引不足，先交付余额和终态优化，再按数据库契约扩展风险统计能力。

首批保持钱包结果未知的现行两小时补偿策略。证据充分即可提早结案。后续若某类流量仍大面积等待两小时，先用真实终态覆盖率、误判风险和成本测算是否需要对该类开放独立的 15 分钟平台补偿。钱包少扣与无证据提前补偿单独批准、单独计量。

## 跨服务取证

**HOLD-08** Relay 在后台按同一次派发取可信终态，覆盖收到与未收到响应头的情况。只有匹配请求、派发、来源、可核验终态且可按冻结价格结算的证据可以更改资金。缺失、处理中、查账故障、冲突分别观测，两小时兼容处理独立调度。凭据晚于终态只写审计。该交付以实际 Sub2API 能力和端到端凭据演练为准。 [上一版恢复优化方案](../membership-reservation-optimization-plan-20261109.md)

## 验收与放量

### 回放和候选验证

用离线工具回放前，准备一份只含已准入、原按完整报价预扣的钱包回退记录的 UTF-8 CSV。列顺序如下。 [回放工具](../../../scripts/kkai/replay-membership-wallet-holds.py)

```csv
request,member,opened_at,closed_at,quota_per_unit,quote,actual,eligibility,outcome
r1,m1,100,200,500000,500000,60000,eligible,settled
r2,m1,150,,500000,550000,,unknown,open
```

请求和会员键使用稳定匿名值。时间是 Unix 秒，报价和应收使用冻结额度单位。资格为 `eligible`、`ineligible` 或 `unknown`。终态由账本及可信证据归为 `settled`、`zero`、`compensated`、`open` 或 `conflict`。仅 `settled` 填实际应收，`open` 和 `conflict` 留空结束时间。输入覆盖目标样本、窗口前至少 24 小时的候选记录，以及更早发起仍可能影响窗口预算的在途账本。若缺少完整历史，输出按样本解释。同秒开仓在结案前计算，反映保守并发。离线回放使用同一批已准入记录，衡量预算约束下的暂占和少收，配额拒绝率和生产命中率使用各自的真实观测。

```bash
python3 scripts/kkai/replay-membership-wallet-holds.py --start 100 --as-of 220 sample.csv
```

- 从最近七天的可用账本选取跨会员、模型和渠道、效果可比较的同步钱包回退样本。按已结算、可信零费用、未知和冲突分组，按实际时间戳重放开仓和结案，回放用户钱包余额、有限令牌和当时风险余量。忽略未知资格的记录会虚高效果，报告须同时给出可判定覆盖率和样本缺口。用匿名 101 笔事件复演集中失败。公布同类受影响流量的入选率和主要排除原因。实际覆盖不足时优先补终态取证或审查排除条件，并以同类回放重新验证。
- 固定当时可见的输入与冻结定价。结果报告同一流量基线的单用户峰值暂占、预扣金额时间积分（美元·分钟）、暂占时长 P50/P95、配额拒绝率、真实扣费、新增少收及无法确定的上游成本。按已知与未知分别看时长，并报告会员转钱包率和成功调用率。额度、请求与资金来源须可对账。
- 试点初始目标是在匹配的合格钱包流量中，使单用户峰值暂占和美元·分钟各下降至少 50%。证据已取得且后台健康时，待复核请求处理时间 P95 目标为两个调度周期内。两小时后 5 分钟仍积压的合格记录触发调查，按冲突、依赖错误和正常排队分开计数。目标须报告分母，样本不足时保留当前试点范围。
- 通过条件包括资金差额和重复终态变更均为零、迟到凭据追扣为零、资金预算无超额，以及兼容流量中的配额拒绝率、首字延迟 P95、吞吐、并发结算锁等待均无可重复的回退。先用相同输入及负载在隔离环境对比，再看生产同口径指标。候选有真实流量命中才能证明政策有效。
- 世代兼容要覆盖旧账本与新运行时、新账本与可回退运行时、老前端与新 API、新前端与老 API。若旧运行时的兼容证据只支持等存量结清，发布方案须写明关开关、确认存量耗尽及切换条件。

### 发布与停损

1. 文档评审完成后，先上线兼容的只读接口和经过复现的异常收尾修复，再叠加前端展示。应用发布按范围走 NewAPI normal release，先验证接口契约。余额查询为独立有界读流量，缓存和热路径按各开发文档验证。
2. 钱包减占随兼容后端发布，初始关闭。经回放、候选和回退验证后启用最小名单样本。正常后端灰度与政策名单分别验证。每次扩大前保留同口径对照以及对账结果，预算按本页试点值计算。
3. 发生资金差额、重复扣费、可信证据误释放、预算超记或可复现的体验回退时，先关闭新钱包减占并核对两侧配置。已有账本按冻结值结清。涉及代码回退时按已验证的兼容路径及发布手册处理。
4. 生产发布、渠道调整、业务数据补偿和 schema 变更按各自授权和运行手册执行。发布记录保留精确源码、受影响流程、对照统计、受影响的兼容组合、风险预算、开关操作和回滚证据。

## 交叉验收索引

| 场景 | 共同验收 |
| --- | --- |
| 钱包余额下降、随后释放 | HOLD-01、HOLD-02、HOLD-04。BILL-01、BILL-04、RELAY-02、UI-01 至 UI-06。钱包和会员两端同步核对，单纯释放时当天实扣保持一致。 |
| 批量 503、断流与重试 | HOLD-01 至 HOLD-03、HOLD-08。BILL-01、RELAY-01 至 RELAY-03、RELAY-05。确认路由安全、可信用量入账、未知继续复核，重复和迟到证据无资金变更。 |
| 正常流量、上界缺失、触顶和低余额 | HOLD-05 至 HOLD-07。BILL-02、BILL-03、BILL-06、RELAY-04。核对完整报价准入、资格降级、只占用一个资金来源、低余额时的原错误与钱包页面可用额。 |
| 并行预扣、结算、跨版本与回退 | HOLD-05 至 HOLD-08。BILL-03 至 BILL-06、RELAY-04、RELAY-05、UI-09。核对预算在并发下不超、开关关闭、原令牌与资金批次返还、重复结案与故障后恢复。 |
| 页面隔离与接口失败 | HOLD-04。UI-04、UI-06 至 UI-10。核对身份和租户隔离、旧 API 兼容、时区、权限、失败不显示假零、老数据和移动端操作。 |

每项开发验收记录对应 HOLD 和角色编号、实际运行命令、基线与候选版本、结果及缺口。按更改范围运行定向测试。新增账务回归应覆盖可观察的资金行为，新增 Go 测试按仓库惯例使用 `require` 和 `assert`。所有金额按公共额度转换和共享 JSON 包处理，数据库测试覆盖支持的 SQLite、MySQL 和 PostgreSQL 语义。涉及生产能力的结论以实测版本和回执为准。

## 第一批本地验证记录

源码基线为 `978fae04e`，候选为同一工作区的代码改动。以下验证使用本地数据，跳过仓库全量套件。

### 后端与离线工具

```bash
go test ./model -run '^TestWalletUsageOverviewDatabaseMatrix$' -count=1 -v -timeout=90s
go test ./controller ./middleware ./router -run '^(TestWalletUsageOverview(SessionAndResponse|StatusCapability)|TestWalletPaymentAccessScopesAndTenantBoundary|TestConsoleAccessTokenRouteInventory|TestWalletPayment.*Routes)$' -count=1 -timeout=90s
go test ./relay ./controller ./service -run '^Test(ResponsesHelper(RetainsMembershipHoldAfterUnexpectedAcceptedStatus|EnforcesImageGenerationPolicyOnFinalOutboundBody)|MembershipUnknownOutcomeStopsOtherwiseRetryableChannelFailure|Membership(FailedUsageAndFeeSettleOneOriginalAuthorization|AcceptedResponseWithoutUsageRemainsUncertain|TruncatedStreamCannotSettleEstimatedPartialUsage|ResponsesAccountingDistinguishesReportedZeroFromEstimates|DispatchPersistsAndEnforcesTheSameDeadline)|MembershipRecoveryWorker(ModesKeepEarlyEvidenceAndAgedFallbackSeparate|CompensatesOnlyEligiblePilotHold))$' -count=1 -timeout=45s
go test ./relay/channel/openai ./service ./relay -run '^Test(OaiResponsesStream(ErrorPreservesReportedMembershipUsage|HandlerRejectsFailedOrUnterminatedStreams)|MembershipResponsesFailureReturnsProviderUsage|TenantResponsesFailureReturnsProviderUsage|ResponsesUsageAccumulatorTerminalAccounting|ResponsesHelperRetainsMembershipHoldAfterUnexpectedAcceptedStatus|Membership(FailedUsageAndFeeSettleOneOriginalAuthorization|AcceptedResponseWithoutUsageRemainsUncertain|TruncatedStreamCannotSettleEstimatedPartialUsage))$' -count=1 -timeout=45s
python3 -B -m unittest discover -s scripts/kkai -p 'test_replay_membership_wallet_holds.py'
git diff --check
```

- HOLD-04。SQLite、PostgreSQL 15、MySQL 5.7 全部通过。矩阵通过 `KKAI_WALLET_OVERVIEW_POSTGRES_TEST_DSN` 和 `KKAI_WALLET_OVERVIEW_MYSQL_TEST_DSN` 使用隔离库，三种查询计划在 8,000 行合成账本上使用 `idx_membership_billing_user`。控制器和中间件定向通过，路由包编译通过且选择器内无匹配测试。
- HOLD-01、HOLD-02。两组 Relay 定向验证通过，覆盖失败终态用量、显式零、缺失用量、断流和自动重试边界。现有恢复用例同时通过。
- HOLD-03。渠道 SQL 在本地 PostgreSQL 18 用合成日志与账本验证了重试去重和资金分组。生产查询计划、渠道处置和错误窗仍待核对。 [SQL 用法](relay-operations.md)
- HOLD-05 至 HOLD-07。回放工具 5 个用例通过。按 101 笔同时在途构造合成夹具，暂占峰值从 $93.01 降至 $83.57。真实跨会员样本、准入资格覆盖和在线预算事务仍待验证与实现。

### 前端

```bash
cd web/default
bun run test src/features/wallet/api.test.ts src/features/wallet/index.test.tsx src/features/wallet/hooks/use-wallet-usage-overview.test.tsx src/features/wallet/components/wallet-stats-card.test.tsx src/features/membership/membership.test.tsx
bun run test src/features/wallet/components/wallet-stats-card.test.tsx src/features/membership/membership.test.tsx src/features/wallet/hooks/use-wallet-usage-overview.test.tsx
bun run typecheck
bunx --no-install oxlint -c .oxlintrc.json src/features/membership/index.tsx src/features/membership/membership.test.tsx src/features/wallet/components/wallet-stats-card.tsx src/features/wallet/components/wallet-usage-details.tsx src/features/wallet/components/wallet-stats-card.test.tsx src/features/wallet/hooks/use-wallet-usage-overview.ts
bun run i18n:sync
```

HOLD-04。首轮 99 个用例通过。调整过期会员、旧账期和独立余额后的定向回归 73 个通过，类型检查、定向 lint、七语同步通过。Playwright 用本地合成接口数据验证了 320 CSS 像素钱包和会员页面、深色金额排版及过期和额度耗尽状态。实际浏览器 200% 缩放、读屏和生产真实账号验收仍待执行。
