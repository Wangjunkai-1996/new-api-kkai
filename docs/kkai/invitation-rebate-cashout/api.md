# 邀请返利提现 V2.2 · 接口与服务分工

[开发总览](README.md) · [账务与退款](accounting.md) · [凭证与权限](evidence.md) · [页面行为](frontend.md) · [联调验收](qa.md)

本文保留 V2.2 设计规格，实际路由、权限及失败恢复以[实施记录](implementation.md)和[路由注册](../../../router/invitation_cashout.go)为准。示例为合成数据。启用前须确认总览所列业务参数。

## 1. 兼容现有请求

| 现有入口或实现 | 开发约定 |
| --- | --- |
| [前端路径](../../../web/default/src/features/invitations/api/paths.ts)、[本人请求](../../../web/default/src/features/invitations/api/user.ts) 和 Invitations `src/routes/user.rs` | 保留 `/invitations/api/invitations` 下的 `status`、`my-code`、`rebate-records`、`available-rebates`、`rebate-requests`。余额 POST 仍收 `amount` 和 `rebateRecordIds`，所有旧写入口按原身份推导去向，拒绝指定现金。服务器重查资格和占用 |
| 本人 `GET /invitations/api/invitations/rebate-requests` | 旧请求只查旧去向。新版显式传 `includeCash=true`，响应 `data` 增加 `historyVersion: 2`，按本人、筛选和去向先统一过滤再计数，按创建时间和申请主键倒序分页。若缺版本，禁止当作完整历史。拆开原 `ensure_rebate_to_balance_enabled` 与历史读取权限，身份变更仍按原单本人查 |
| [管理请求](../../../web/default/src/features/invitations/api/admin-requests.ts) 和 Rust `src/routes/admin.rs` | 原普通列表及计数仅余额，销售保持原规则。批量、单笔和明细直发都验证去向。新现金队列独立读取和操作。已占用的明细接口下发明确去向并禁用原发放、逆操作和编辑 |
| [状态归一化](../../../web/default/src/features/invitations/status.ts)、Rust `src/routes/user.rs::invitation_feature_status` | 公开状态仅增加全局 `rebateCashoutEnabled` 和协议版本。按人资格、历史入口、可用渠道与专属权限需另取。全局入口关闭时仍从已登录会话查询存量权限，不能用公开状态提前跳转 |

新版混合行保留原 `id`、`requestKind`、`status`、`amount` 等字段的含义。原 `amount` 沿用 Rust `quota_to_cents(total_amount)` 的额度单位，绝不写入现金分。现金行不复用 `rebate_request_response_from_row` 中从 `admin_note` 提取驳回原因的逻辑。所有行带 `settlementMethod`。现金行另带 `cashoutId`、`cashStatus`、`channel`、`cashMinor`、`refundPaused`、`publicReason`、`settledAt`。现金前端只用现金状态和人民币金额渲染。余额和销售行不带现金字段。列表禁止返回收款码、完整姓名、完整流水、图片引用、原始备注。后台、普通用户、本人回单使用不同的响应结构。

## 2. 公共规则

- 新增 NewAPI 的 Gin 路由，参照 [发票路由](../../../router/invoice.go) 与 [安全验证](../../../service/security_verification.go)。用户前缀 `/api/invitation-cashouts`，管理前缀 `/api/admin/invitation-cashouts`。仅限主站登录会话。沿用会话防护、请求来源校验、限流和权限中间件。拒绝 API 令牌代替本人交互验证。跨用户按不可见处理。前端不传可信主体、角色、免验证标志或付款指令。
- 成功 JSON 沿用 `{success, message, data}`，列表 `data` 为 `{items, total, page, pageSize}`，管理队列另给同一权限范围的 `pendingCount`。图片成功返回二进制。所有新接口禁用敏感缓存。时间是含偏移的 RFC 3339，存储 UTC，前端标时区。现金 `grossMinor`、`deductionMinor`、`cashMinor` 为人民币应付、扣项和实付分，均为非负安全整数，实付必须大于零。原额度另给展示字符串 `creditDisplay`，不得参与金额计算。
- `:id` 指不可枚举的字符串 `cashoutId`，也是用户申请号。基础申请主键、渠道交易号 `transactionId`、内部回单编号 `receiptNo`、付款尝试 `attemptId`、命令号 `operationId` 互不替代。保留交易号前导零。版本 `version` 为服务端递增整数。读详情下发 `allowedActions`，写入仍需重新授权。
- 新增 POST 均要求 `Idempotency-Key`，客户端为一次意图生成随机操作号，服务端以站点、主体、操作和键去重。已有订单写入携带 `expectedVersion`，付款后命令再带 `attemptId`，文件写入还绑定用途、内容摘要及父版本。新建用 `quoteId` 和 `quoteVersion`。变更返回新版本。网关重新校验实时权限、版本和一次性凭证，直接重发可能被拒绝。丢失响应时按原操作号查结果。禁止重放敏感响应或再签一次亮码权限。同键异内容返回冲突。
- 双前缀提供 `GET /operations/:operationId`，只对有权执行该操作的人返回 `pending`、`succeeded`、`failed` 或 `unknown` 及安全结果引用。写响应丢失先查询。未知不推断为失败，不换键发起新申请或付款。用户主动查证时可用原键调用 `POST /operations/:operationId/resolve`，返回已提交结果或封存未送达的操作，阻止其迟到执行。验证凭据仅短时有效、一次使用，重验同一意图不更换业务键。
- NewAPI 在 controller 层限定请求尺寸及字段，service 层负责验证、跨服务协调，model 层落实约束。使用 `common.DecodeJson`、`common.Marshal` 等项目包装。使用 `lockForUpdate(tx)` 与条件更新、唯一键及受影响行数检查，兼容 SQLite、MySQL、PostgreSQL。Invitations 的 PostgreSQL 约束仅放在独立 Rust 服务。

## 3. 本人端

| 方法和相对路径 | 入参与结果 |
| --- | --- |
| `GET /capabilities` | 返回 `canApply`、`hasCashHistory`、`channels`、`policyVersion`、`noticeVersion`、`reasonCode`。旧服务缺能力时默认禁止新建。曾提交的用户保留独立历史与反馈入口 |
| `POST /quotes` | 无金额或选中项输入。按当前用户生成全部合格记录的短时快照。返回下例及限制说明。无资格时返回原因和可再申请时间，不创建可用报价。依赖不可用返回错误 |
| `POST /collection-profiles` | multipart 含 `quoteId`、`quoteVersion`、`channel`、`payeeName`、`file`、`consent=true`、`noticeVersion`。服务端验证本人资格、告知版本、姓名、单张收款码和渠道，记录同意时间。返回 `profileId`、`profileVersion`、`payeeNameMasked` 和有效期。换码换资料重新确认。过期暂存按策略清理 |
| `POST /` | 提交 `quoteId`、`quoteVersion`、`profileId`、`profileVersion`、`channel`、`policyVersion`。冻结资料及明细并创建唯一申请。成功返回 `cashoutId`、`cashStatus`、`version` 和 `cashMinor`。任何项变化整批冲突 |
| `GET /:id`、`POST /:id/withdraw` | 详情返回安全摘要、计价分项、掩码姓名、申请及结算时间、对外原因、暂停和可执行动作。本人仅在未暂停且待审时撤回，提交版本。撤回后重新读取资格 |
| `GET /:id/receipt`、`GET /:id/receipt/image` | 仅限本人已付款单。第一项按下例白名单返回，第二项按当时授权取当前已发布副本。禁止客户端指定对象或旧版。图片不可用仍返回文字凭证 |
| `POST /:id/feedback`、`GET /:id/feedback` | 仅本人已付款。提交 `reasonCode=not_received`、`expectedVersion`。服务端关联原单与当前副本版本，建立保全，返回 `ticketId`、`status`，查询可取最新进度。重复点击返回同一在办记录。未查明前不自动重付 |

**可用报价的 data 示例**

```json
{
  "quoteId": "Q_DEMO_026", "quoteVersion": 1, "policyVersion": "trial-1",
  "recordCount": 2, "creditDisplay": "$10.10", "currency": "CNY",
  "grossMinor": 990, "deductionMinor": 0, "cashMinor": 990,
  "channels": ["wechat", "alipay"], "expiresAt": "2026-12-27T14:30:00+08:00"
}
```

**本人已付款回单的 data 示例**

```json
{
  "cashoutId": "TX1227026", "cashStatus": "paid", "channel": "alipay",
  "payeeNameMasked": "林*", "cashMinor": 990, "currency": "CNY",
  "transactionId": "000202612276027",
  "paidAt": "2026-12-27T14:45:00+08:00",
  "settledAt": "2026-12-27T14:46:00+08:00",
  "receiptImageState": "published"
}
```

`receiptImageState` 另有 `processing` 和 `withheld`。反馈复用 [工单创建和范围校验](../../../controller/request_ticket.go) 与 [工单模型](../../../model/request_ticket.go)。现有 [提交表单](../../../web/default/src/features/requests/compose-dialog.tsx) 不会自动关联提现。Invitations 先按原单建立争议保全，再由 NewAPI 本地事务写关联和工单。同一申请只关联一张工单。工单正文仅含申请号、问题类型，不粘贴图片、流水或账户。本地写失败时保全继续有效，按原操作号查证可以补建工单。详情按现有工单权限跳转。当前工单还包含排期、开发等产品需求状态，提现查证只使用待处理、已受理、已完成和已拒绝的适用子集，工单动作和提示按关联类型限制。财务证据在提现模块授权查看，不追加到客服回复。

## 4. 管理端

以下均在管理前缀。查看队列、审核、付款、复核、查原件、撤回副本、配置分别授权，不能由普通管理员身份隐式获得。禁止自审、自付及自复核。审核与付款是否分人由政策决定。要求双人时由不同主体复核本版本后才开放下一动作。

| 方法和相对路径 | 必要条件与动作 |
| --- | --- |
| `GET /`、`GET /:id` | 分页筛选 `cashStatus` 或关闭分组，查询申请号、用户和创建区间。详情返回来源摘要、金额、状态、掩码、风险与版本。不得夹带原图、码或完整流水 |
| `POST /:id/approve`、`reject`、`review` | 重新核验来源及限额。驳回必填可公开的原因。需复核时记录复核对象、版本与结论。内部说明独立存储。批准只进入待付款 |
| `POST /:id/claim` | 专用验证绑定订单、版本、指定账户、金额、收款快照。串行领单，返回唯一 `attemptId` 和短时查看权限。并发失败者不获得收款资料 |
| `GET /:id/collection`、`GET /:id/collection/image` | 仅当前经办人、本次亮码授权有效且允许付款时按需读取完整姓名与码图。离开、过期、暂停、交接或申报成功后失效。查看留痕 |
| `POST /:id/report-paid`、`reconcile` | 前者记录渠道成功申报并立即停码，仍需核账。结果不明或中断走后者，记录原因、原尝试与核对责任人，禁止重付。核对确认已付后按原尝试补证 |
| `POST /:id/proofs`、`GET /:id/proofs/current` | multipart 上传本次原图并验证，返回 `proofId`、`proofVersion` 和校验状态。当前经办人受限预览。更换文件递增版本，旧回单确认、遮盖、验证失效。归档后仅原件审计权限可按用途调阅 |
| `POST /:id/receipt` | 仅在本次原图验证通过后接受下例。核查指定账户和渠道，对应账单状态必须成功。预占流水，生成 `receiptVersion`。金额差异或重复转核对，不能覆盖另一笔 |
| `POST /:id/redactions`、`GET /:id/redactions/current` | 提交 `proofVersion`、`receiptVersion`、`rects`。各矩形为方向校正后相对原图的 `x,y,width,height`，值有限、范围 0 至 1、宽高为正且不越界。服务端生成独立文件，返回 `copyVersion` 和摘要，预览只取当前副本 |
| `POST /:id/settle` | 提交 `proofVersion`、`receiptVersion`、`copyVersion`、`privacyReviewed=true` 和专用验证证明。重验原件与副本已保全、版本、摘要、权限、金额、流水、复核结论及退款协调许可。原子写成功回单及发布事件。只记账，无付款调用 |
| `POST /:id/assign-reconciliation`、`close-unpaid` | 记录交接、撤销原权限，新经办人只核原尝试。关闭必须有未付且无在途的查账证据及独立复核。存在成功付款事实时禁止关闭 |
| `POST /:id/withhold`、`republish` | 记录原因、预期发布版本并立即停用旧图。重发只允许从原件重新生成、人工复核和验证后的新副本。更新发布指向及审计，原成功回单不变 |

表内省略路径的动作与同一行首项使用相同的 `/:id/` 前缀和方法。专用验证按项目既有证明传递方式实现，禁止写入 URL。验证、工单、原件调阅都记录结果，不把敏感请求体送入通用日志。

**登记回单的请求示例**

```json
{
  "expectedVersion": 5, "attemptId": "A_DEMO_026",
  "proofId": "P_DEMO_026", "proofVersion": 1,
  "transactionId": "000202612276027", "paidMinor": 990,
  "paidAt": "2026-12-27T14:45:00+08:00",
  "receiptNo": "DEMO-1227-026", "accountConfirmed": true
}
```

### 授权与配置补充

- 实际在原普通审批卡的提现设置中配置 `rebateCashoutEnabled`、`wechatCashoutEnabled`、`alipayCashoutEnabled` 和 `cashoutClaimEnabled`，由 Invitations 持久化并校验配置版本。只允许配置员修改，旧表单未传字段不覆盖已存值。公开状态只给全局开放信息。完整政策及收款账户配置禁止公开。新领单暂停时仍可补证查账。
- 新增管理端 `GET /capabilities` 返回本会话可访问的队列、审核、付款、复核、查证及配置权限。权限缺失拒绝对应请求。经办人恢复操作时，`GET /:id/attempt` 在当前授权下只读本次已登记回单、证据状态和可继续步骤。独立 `POST /:id/audit-access` 登记查证用途并验证财务审计权限，才可经 `GET /:id/proofs/current` 调阅已归档原图。两条路径均不得重新亮码。
- 领取后的短时查看权限在服务端绑定会话与尝试。关闭扫码界面调用 `POST /:id/hide-collection` 撤销查看权限。即使该请求丢失，服务端仍执行短时到期、一次性读取约束和状态变化失效。超时未完成的尝试转待核对。

## 5. 两服务协议与恢复

1. **单一账本。** 参照 [现有受信退款调用](../../../service/wallet_refund_invitations.go) 和 Rust `src/main.rs` 的内部路由，新增 Invitations `{b}/api/internal/cashouts` 查询与命令，限认证服务调用。NewAPI 先校验主站会话和操作权限，传主体、管理身份、动作、操作号、订单标识及必要载荷。协议版本和受众包含在签名上下文中。服务端校验受众、时效和防重放，绑定真实请求内容。浏览器不能直接调用。Rust `src/payout.rs::settlement_write_route` 只覆盖已登记的写路径，须显式纳入新增命令、维护保护及路由测试。关新单与全局维护分开。
2. **查证报价。** NewAPI 先向 Rust 取候选批次及不可变版本，按受信事件键批量查 [实付收据](../../../model/wallet_payment_receipt.go)，只回传逐笔来源、归属、币种、实付分、支付时间、核验事实引用及版本。Rust 校验后签发报价，申请时重查事实版本与退款锁。任一依赖超时即停止本次报价。禁止以跨库 JOIN 或长事务等待 HTTP。
3. **资料与证据。** NewAPI 维护加密资料、私有文件、用途、绑定、权限、验证和保全。Rust 仅接收必要的掩码、受信引用、版本和摘要。先保全后提交，按操作号回查归属，确认无引用才可回收。申请和结算按 [账务事务](accounting.md) 落库。已结算副本发布延迟时仍提供文本。发布指向由 Rust 单一管理，NewAPI 每次读取都要求当前授权与本地证据一致。
4. **退款。** 先升级双方退款协议。现有 `none/unpaid/sales/review/wallet` 增加受版本保护的现金处置。实际 `cash` 回传返利、受益人、版本及零额度，明细分摊与处置留在 Invitations。未付款和已付款分别记录 `cancel_unpaid` 和 `finance_followup`。付款结果不明时返回 `review` 或在准备阶段阻断并转核对。现金分支的消费钱包扣回及预留均为零。旧读端遇未知类型阻断并告警，禁止按无返利放行。详见 [退款时序](accounting.md)。
5. **消息与巡检。** 申请、待核对、超时、付款结果、反馈及副本补发写入各自事务 outbox。站内直接按授权读取事件并按收件人记录已读。授权队列可见新申请，用户收到单号、结果和详情入口。现有任务自动将亮码超时转待核对。未决操作、已付未结、退款暂停和文件保全仍需运营巡检，禁止自动发款或释放。

## 6. 可恢复错误

新接口错误返回 `success=false`、稳定 `code`、可翻译 `message` 和只含安全恢复字段的 `data`。不得依据错误文本做流程判断。

| HTTP 与示例代码 | 客户端处理 |
| --- | --- |
| 400、413、415、422 · `INVALID_FIELD`、`INVALID_IMAGE`、`EVIDENCE_REQUIRED` | 定位字段，换图或补证，保留原付款尝试 |
| 401、403、404 · `VERIFY_REQUIRED`、`FORBIDDEN`、`NOT_FOUND` | 重新登录或按动作重新验证。无权或跨用户时清空敏感内容，禁止泄露订单存在性 |
| 409 · `STALE_VERSION`、`QUOTE_CHANGED`、`DUPLICATE_TRANSACTION`、`REFUND_PAUSED`、`IDEMPOTENCY_CONFLICT` | 重新读详情。报价更新需重新确认。流水冲突或付款不明进入核对 |
| 429 · `LIMIT_REACHED` | 有可用时间则返回 `retryAt`。不拆单，不自动提交 |
| 503 或网络中断 · `DEPENDENCY_UNAVAILABLE`、`RESULT_UNKNOWN` | 保留原操作号，读状态并提示人工核对。图片不可用不影响已付文字回单。不得以零值、成功或失败兜底 |
