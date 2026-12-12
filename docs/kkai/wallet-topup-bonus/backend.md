# 支付宝充值赠送后端实施设计

[返回总方案](../wallet-topup-bonus-plan.md)

## 1. 业务范围和入口

服务端以认证后的 `walletScope`、支付渠道和支付方式确定活动范围。范围需要同时满足 `TenantID == 0`、`payment_provider == "epay"` 和 `payment_method == "alipay"`。签名报价接口继续要求钱包生命周期 schema 就绪、支付合规确认、网关可用、有效用户和合法购买数量。旧 schema 下的 `requestLegacyEpay` 按原定价创建 v0 订单。生命周期兼容入口在活动开启时引导旧客户端升级，各渠道入口如下。 [钱包路由](../../../router/wallet_payment.go) · [兼容路由](../../../router/api-router.go) · [旧 schema 路径](../../../controller/topup_legacy_compat.go)

| 入口 | 权限与行为 |
| --- | --- |
| `GET /api/user/topup/info` | 用户鉴权。主站支付宝可用且生命周期就绪时读取活动配置。活动有效且开启时提供档位，一条配置读取或解析失败时只将主站支付宝标记为暂不可用。 |
| `POST /api/user/topup/quote` | 用户鉴权、现有写操作保护和报价限流。活动开启时，支持赠送展示的客户端可以取得主站支付宝签名报价。 |
| `POST /api/user/topup/orders` | 用户鉴权、现有写操作保护和下单限流。验证签名、归属、幂等键及流程版本。首次创建还验证有效期和最新报价条款。 |
| `POST /api/user/pay` | 用户鉴权、现有写操作保护和下单限流。在生命周期兼容路径先检查已存在的同键请求，主站支付宝新单在活动开启时返回升级提示。 |
| `POST /api/user/amount` | 用户鉴权。旧客户端的 Epay 现金预览沿用当前契约。生命周期模式的实际下单由相应创建接口授权。 |
| `GET /api/user/topup/current`、`GET /api/user/topup/orders/:trade_no` | 用户鉴权及现有钱包作用域。当前单、用户订单详情和相关订单动作通过共用 DTO 投影已保存的明细。 |
| `GET /api/user/topup/orders/:trade_no/admin` | 管理员鉴权。通过同一订单 DTO 查看已保存的活动明细。 |
| `GET /api/option/`、`PUT /api/option/` | `RootAuth`。沿用现有 Options 的读取、写入和表单响应契约。 |

## 2. 活动配置的写入和读取

在已有 Options 表保存 `payment_setting.alipay_topup_bonus`，值为单个 JSON 对象。编辑档位和启停状态一次写入。没有该行时，按关闭处理。管理员配置默认值可用 `{"enabled":false,"tiers_bps":{}}`。 [Options 模型](../../../model/option.go) · [Options API](../../../controller/option.go)

```json
{"enabled":true,"tiers_bps":{"100":200,"200":400,"500":600,"800":800,"1000":1000}}
```

1. 在 `setting/operation_setting` 定义配置键、类型和严格解析函数。先用 `common.UnmarshalStrict` 解码为 `map[string]common.RawMessage`，拒绝重复键和尾随 JSON，再校验键集合完全等于 `enabled`、`tiers_bps`。分别读取字面布尔值和非 `null` 的档位对象，防止 Go 结构体匹配大小写或将 `null` 视作零值。档位键用 `strconv.ParseInt` 和 `strconv.FormatInt` 校验规范十进制形式，范围为 1 到 `9007199254740991`，保持默认钱包和后台整数精度。普通报价金额的 `int64` 输入契约继续独立验证。比例是 1 到 10,000 的整数基点。关闭状态允许空档位，开启至少需要一个档位。解析器沿用钱包的 16 KiB 输入量级限制。 [严格 JSON 读取](../../../common/json_strict.go) · [钱包输入大小限制](../../../controller/topup_lifecycle.go)
2. `model.validateOptionValue` 调同一解析函数。`UpdateOption` 与 `UpdateOptionsBulk` 都在数据库写入前校验。`InitOptionMap` 提供关闭态默认值。`updateOptionMap` 在发布缓存前也校验，供 `SyncOptionsOnce` 处理数据库中的值。非法记录同步失败并保留上次有效缓存，现金报价及管理员表单都通过下面的主库读取规则处理当前值。 [Options 写入与刷新](../../../model/option.go) · [运行时缓存任务](../../../background_jobs.go)
3. `GET /api/option/` 的成功响应增加服务端生成的顶层 `alipay_topup_bonus_supported: true`，原有 `data` 仍是选项数组。该标记由实现此功能的后端生成。旧后端读取到 Options 表里的新键时也不会生成能力标记。新版本从主库取当前配置，无记录时在 `data` 中返回显式关闭的默认值。若数据库读取失败，保留能力标记并省略配置行。若读到非法 JSON 或非法结构，同时返回原始字符串及顶层 `alipay_topup_bonus_invalid: true` 供管理员修复。表单只在能力标记为 `true` 且存在配置行时允许操作，格式错误时需要管理员明确保存合法替换值。 [管理员配置读取](../../../controller/option.go)
4. 充值目录、签发新报价、首次下单复核及生命周期旧入口的新单校验，从主数据库按键读该行并直接解析。通过 GORM 查询区分缺行和数据库故障。有效关闭配置使用原折扣算法。有效开启配置统一切换到常规价，档位查表决定赠送额度。读取失败或配置非法时，仅受影响的支付宝新报价和新单返回 `503 WALLET_STATE_UNAVAILABLE`。正常的已创建订单查询、重放、恢复与回调使用自己的快照。
5. 活动切换以一次读取到的已提交配置为准。报价构造使用同一份活动记录，创建时重新读取并比较。已通过复核并在创建事务中的请求按已确认条款继续。逐实例刷新仅影响缓存。当前基础单价、分组倍率和额度单位从既有设置读取，计算报价和退款条款时取同一份值。 [当前 Epay 计价](../../../service/wallet_epay_pricing.go)

## 3. 签名报价和金额计算

保留 `dto.WalletQuoteRequest` 的现有签名字段。`QuoteWalletTopUp` 接收额外的顶层 `promotion_capability`，只有整数 `1` 表示支持赠送展示。该值属于接口传输参数。客户端的新支付宝报价应始终带上该值。活动开启且不具备该能力时，在有效渠道和金额校验后返回 `409 CLIENT_UPGRADE_REQUIRED`。首次下单的重新报价直接计算活动规则并验证原签名条款。旧兼容购买的同键请求可读回订单，新单在活动开启时返回相同升级提示。 [请求和响应 DTO](../../../dto/wallet_payment.go) · [新旧报价入口](../../../controller/topup_lifecycle.go)

```json
{"payment_provider":"epay","payment_method":"alipay","amount":"100","promotion_capability":1}
```

`walletQuote` 的 Epay 分支在现有金额、渠道及用户验证后计算现金和额度。活动关闭时沿用原折扣价和基础额度。活动开启时，无档位匹配按常规价计费，且仍记录活动模式与零赠送。 [Epay 报价分支](../../../controller/topup_lifecycle.go) · [定价与额度换算](../../../service/wallet_epay_pricing.go)

| 量 | 计算规则 |
| --- | --- |
| 基础额度 | 沿用 `WalletTopUpCreditedQuota`。货币展示模式以请求金额乘 `QuotaPerUnit`，TOKENS 模式先按现有方法截断到整购买份数，再换回原始额度。 |
| 购买数量 | 货币展示模式用请求金额。TOKENS 模式用原始金额除以 `QuotaPerUnit`，维持现行 Epay 现金计算。 |
| 档位 | 使用请求整数金额精确查 `tiers_bps`。同金额的预设和自定义输入同规则。 |
| 常规单价 | `operation_setting.Price × TopupGroupRatio`，沿用分组倍率的现有默认规则。 |
| 应付 | Decimal 计算购买数量乘常规单价，四舍五入到分。校验分数为正且能存入 `int64`。用同一金额生成 `ExpectedMinor`、`AmountText` 和原有 `LegacyMoney` 兼容展示值。 |
| 赠送 | 用已取整的基础额度乘整数基点再除以 10,000，四舍五入到一个原始额度单位。Decimal 或整数精确计算中间值。 |
| 总额度 | 用精确算术相加，验证结果在 `1..MaxInt64` 范围后转换为 `int64`。使用总额度进行余额容量检查，沿用 `CreateWalletTopUp` 的事务内检查。 |
| 退款单价 | 同一份常规单价换算为每个原始额度单位对应的 CNY 分。沿用 `walletRefundTerms` 的有理数分子分母、CNY 指数 `2`、现行条款版本及手续费基点。 |

复用 Epay 服务中的基础换算和常规单价算法，由一次定价读取向现金和退款两侧提供相同常规价。现行折扣路径由 `epayTopUpPrice` 保持，兑换码估值调用该路径。金额、额度单位、常规单价、比率及有理数边界都要经过现有检查。新活动报价缺少有效的 `refund_terms` 时返回 `503 WALLET_STATE_UNAVAILABLE`，并按现有错误日志约定提供原因。额度容量超限沿用 `409 QUOTA_CAPACITY_EXCEEDED`，非法输入或超出金额表示范围沿用 `400 VALIDATION_FAILED`。 [退款条款生成](../../../controller/topup_lifecycle.go) · [订单容量检查](../../../model/wallet_payment.go)

TOKENS 回归夹具设 `QuotaPerUnit = 500000`、常规单价 ¥1、原始请求金额 `750000`、该档 200 基点。应付为 ¥1.50，整购买份数为 1，基础额度为 `500000`，赠送 `10000`，总额度为 `510000`。退款常规单价比值为每最小额度单位 `1/5000` 分。 [TOKENS 定价和额度算法](../../../service/wallet_epay_pricing.go)

## 4. 响应、签名与订单快照

目录在合格范围内可增加 `alipay_topup_bonus`。以下是成功响应 `data` 中的可选字段。关闭态、不可用渠道、历史 schema 及租户钱包省略该字段。配置读取异常保留目录其余付款方式并返回 `{"alipay_topup_bonus":{"status":"unavailable"}}`。 `discount` 继续提供给沿用折扣的渠道。 [目录响应](../../../controller/topup.go)

```json
{"alipay_topup_bonus":{"status":"active","tiers_bps":{"100":200}}}
```

活动报价和活动订单 DTO 在原有字段之外提供以下明细。示例假定一个展示额度单位等于 500,000 原始额度单位。应付现金与总到账分别使用现有 `expected_payment`、`payable_payment`、`credited_quota` 和 `credit_display`。基础与赠送展示使用同一个 `WalletCreditDisplay` 格式及单位。无匹配档位填 `bonus_bps: 0`、`bonus_quota: "0"` 和零展示值。活动关闭及其他渠道省略整个 `promotion`，旧订单也可缺省。 [钱包 DTO](../../../dto/wallet_payment.go)

```json
{
  "expected_payment":{"amount_minor":"10000","currency":"CNY","exponent":2},
  "payable_payment":{"amount_minor":"10000","currency":"CNY","exponent":2},
  "credited_quota":"51000000",
  "credit_display":{"amount":"102","unit":"USD"},
  "pricing_mode":"fixed",
  "promotion":{
    "mode":"bonus",
    "bonus_bps":200,
    "base_quota":"50000000",
    "bonus_quota":"1000000",
    "base_credit_display":{"amount":"100","unit":"USD"},
    "bonus_credit_display":{"amount":"2","unit":"USD"}
  }
}
```

1. `walletQuoteClaims` 保存可选的 `Promotion`，使用 `omitempty`。复用现有 HMAC 将该字段随金额和退款条款整体签名。`walletRequestHash` 对副本把 `ExpiresAt` 归零、`RefundTerms` 与 `Promotion` 置空，兼容相邻版本对同一订单计算的哈希。 [报价签名](../../../service/wallet_payment_secrets.go) · [幂等哈希](../../../controller/topup_lifecycle.go)
2. `CreateWalletTopUpOrder` 先验证签名、用户与租户归属，再查询 `Idempotency-Key`。已有订单的兼容哈希相同则返回原订单。同键绑定另一份原始请求时按现行规则返回 `409 IDEMPOTENCY_CONFLICT`。算法保持金额、总额度和原始输入在兼容哈希中。报价期限和重算仅在首次创建时校验。 [创建接口](../../../controller/topup_lifecycle.go)
3. 对首次创建，检查报价期限和流程修订号，读取当前配置重建报价。兼容哈希、活动模式及实际赠送各字段、已签退款条款分别比较。任何影响确认条款的差异返回 `409 QUOTE_STALE`，包括现金与总额度恰好相同的活动模式切换。浏览器重新展示并确认。 [新单条款比较入口](../../../controller/topup_lifecycle.go)
4. `walletCreate` 把签名条款保存进 `PricingSnapshot`，维持 `StoredAmount` 的现有单位，订单仍用 `PaidMinor`、`CreditedQuota` 和展示字段完成现金与额度对账。`PricingMode` 继续是 `fixed`。在 `WalletTopUpOrderDTO` 从存储快照读取活动明细。旧快照和无法投影活动明细的订单继续呈现已有总额，订单状态及已核验收款独立使用现有状态与回执字段。 [订单模型](../../../model/topup.go) · [订单 DTO 投影](../../../controller/topup_lifecycle.go)

## 5. 收款后处理和回退边界

- Epay `Purchase` 使用 `WalletGatewaySnapshot.AmountText` 的 CNY 两位小数字符串，和订单应付分同源。回调及异步对账以原订单、商户及收款证据核验金额，再按 `CreditedQuota` 一次性入账。客户中断或多次回调沿用现有状态机与事务。 [支付网关](../../../service/wallet_payment_gateway.go) · [回调分发](../../../service/wallet_payment_webhook.go) · [回执入账](../../../model/wallet_payment_receipt.go)
- 退款资金批次取总到账与签名的常规单价，支付凭证取实际收款。发票凭证及累计实付使用核验过的现金分。邀请返利完成事件继续使用实际总到账额度。 [退款资金捕获](../../../model/wallet_refund_funding_capture.go) · [实付汇总](../../../model/wallet_funding_summary.go) · [邀请返利事件](../../../model/topup_finalize.go)
- 候选及混合版本阶段将活动留在关闭状态。应用回退前先停活动，旧版本可以按兼容哈希重放已创建订单并读取原应付、总额度、退款条款和支付回执。旧版本会忽略新增活动字段，回退前等待现有五分钟报价有效期结束可统一失效尚未下单的活动报价。 [报价有效期及订单快照](../../../controller/topup_lifecycle.go)

## 6. 定向测试

| 位置 | 新增回归覆盖 |
| --- | --- |
| `setting/operation_setting` 和 `model/option.go` 的测试 | 缺失、关闭、合法启用、启用空档、重复键、未知或大小写不符的键、非规范金额、类型错误和超限。单项与批量写失败保留旧值。构造不合法的已存行，验证刷新不发布该值且新报价失败。 |
| `controller/option.go` 的测试 | 支持标记独立于选项行。无记录时返回关闭默认值，读取失败省略该行，非法记录返回原始字符串。已存值无法让旧响应具有支持标记。 |
| `controller/topup_lifecycle_test.go` | 100 档、200 档、未命中、自定义精确命中、分组常规价、TOKENS 整份换算和赠送舍入。分别覆盖额度表示边界和用户余额容量检查。验证目录的 active、unavailable 与省略状态，以及无活动能力客户端的升级响应。 |
| `controller/topup_lifecycle_test.go` 和 `controller/topup_legacy_compat_test.go` | 活动开启、比例修改、关闭及现金和额度完全相同的模式变化。旧结构与新结构的兼容哈希一致，同一业务键重放保留原快照。篡改签名和跨用户、租户的重放被拒绝。覆盖旧入口生命周期的新单拒绝，已有键重放、旧 schema 和其他渠道维持原行为。 |
| `model/wallet_payment_test.go`、退款与发票相关现有测试 | ¥100 实付产生 102 USD 总额度。校验错误金额，重复或迟到回调只入账一次，同一回执只产生一个发票证据，返利事件基数为 102。验证旧订单及活动关闭后的结算和退款。 |

实施后可按以下范围验证，其中带 `Bonus` 的用例名为拟新增。使用项目现有测试夹具和 `testify` 断言，配置和数据库状态在用例内显式初始化。 [现有钱包回归测试](../../../controller/topup_lifecycle_test.go) · [兼容测试](../../../controller/topup_legacy_compat_test.go)

```sh
go test ./setting/operation_setting -run 'TestAlipayTopUpBonus'
go test ./controller -run 'TestWallet(TopUpBonus|TopUpQuoteAcrossRefundRollout|RefundTermsUseOriginalUnitAndCurrency|CompatibilityCanonical18RequiresUpdatedClient|EpayPaidCallbackPersistsBeforeAckWithoutMerchantHTTP)'
go test ./model -run 'Test(AlipayTopUpBonus|Wallet(TopUpBonus|FlowRetainsResultAndOriginalIdempotentOrder|VerifiedLatePaymentCreditsOnceAndRetainsSecondPayment))'
go test ./service -run 'TestWallet(TopUpBonus|RefundRedemptionOnlinePrice)'
```
