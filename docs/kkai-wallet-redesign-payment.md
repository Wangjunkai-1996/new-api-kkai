# 钱包改版 · 支付与账务开发文档

## 范围与金额

钱包生命周期当前对主站支付宝按配置的精确金额赠送。改版钱包使用达到的最高金额门槛，按对应比例为整笔基础额度加赠。后台已保存的档位继续用作门槛，原型的 100、200、500、800、1,000 和 2%、4%、6%、8%、10% 作为验收夹具。活动低于首档时按常规价，赠送为零。非单调配置按金额门槛排序。例如 800 对应 10%、1,000 对应 8% 时，2,000 应按 8% 结算。沿用活动配置结构和权限。[活动配置](../setting/operation_setting/alipay_topup_bonus.go) · [报价实现](../controller/topup_lifecycle.go)

| 基础额度 | 当单赠送 | 预计到账 |
| ---: | ---: | ---: |
| 99 USD | 0 USD | 99 USD |
| 100 USD | 2 USD | 102 USD |
| 199 USD | 3.98 USD | 202.98 USD |
| 200 USD | 8 USD | 208 USD |
| 900 USD | 72 USD | 972 USD |
| 2,000 USD | 200 USD | 2,200 USD |

活动沿用主站、Epay、支付宝三个资格条件。微信以 Epay 方法 `wxpay` 返回，按现有报价和折扣规则结算。前端从目录筛选可用的方式，单个方式直接选中，多个方式提供切换，并保留 Stripe、Waffo 子方式、Waffo Pancake、Creem 产品及站点限制。渠道最低额及合规、启用状态沿用服务器规则。[渠道目录](../controller/topup.go) · [目录解析](../web/default/src/features/wallet/hooks/use-topup-info.ts)

## 接口和实现

1. `GET /api/user/topup/info` 在主站支付宝活动可用时，向 `data.alipay_topup_bonus` 添加 `tier_selection: "threshold"`。保持 `status: "active"` 和 `tiers_bps`。活动关闭仍省略对象，读取配置失败仍为 `status: "unavailable"`。前端按当前渠道选择使用活动数据。
2. `POST /api/user/topup/quote` 保留 `promotion_capability: 1`，新增同级可选 `tier_selection: "threshold"`。新版钱包在目录宣告该规则时请求阈值模式，缺少规则时使用旧精确匹配。对未知非空选择规则返回 `VALIDATION_FAILED`。合法的阈值选择仅在现有支付宝活动分支生效，其他合法渠道、租户和活动关闭状态继续按各自原规则定价。阈值模式查找小于等于充值金额的最大门槛。
3. 阈值模式写入 `walletQuoteClaims` 的可选顶层字段 `tier_selection`，按该签名字段复核首次创建。`dto.WalletQuoteRequest` 的签名输入结构保持稳定。`walletRequestHash` 清空新的可选模式，沿用 `RefundTerms` 和 `Promotion` 的兼容策略。首次创建仍比较业务哈希、赠送条款及原退款条款。旧签名缺省走精确匹配，旧节点收到会改变金额或赠送条款的新报价时返回 `QUOTE_STALE`。条款相同时可创建相同订单。原请求键的重放先查已创建单，继续返回冻结金额。
4. `service.EpayTopUpBonusPrice` 继续使用 Decimal 和最小额度整数，按组费率、常规价格和现有 TOKENS 整份规则换算。新阈值仅决定传给该函数的基点，按报价请求的原始购买数量查档。沿用报价及入账容量校验和最终实付金额边界。目录提供活动展示和校验依据。报价的 `payable_payment`、`credit_display` 和 `promotion.*_credit_display` 提供核对金额与动效数据。计算中、过期、切换渠道或报价与目录不符时暂停赠送动效。缓存阈值目录与跨版本报价不符或首次创建返回 `QUOTE_STALE` 时，刷新目录和报价，按当前规则核对金额后才允许提交。[生命周期报价和下单](../controller/topup_lifecycle.go) · [支付定价](../service/wallet_epay_pricing.go) · [钱包报价类型](../dto/wallet_payment.go)

## 订单、财务与发布

按冻结的 `PricingSnapshot`、`PaidMinor` 和 `CreditedQuota` 处理网关回执、补证、恢复与退款。签名报价和快照继续保留退款条款。钱包页面隐藏退款说明和退款余额变动，退款及管理员账务所需数据继续从原接口读取。实付金额和发票候选使用已核验现金，到账和返利使用原单实际入账额度，退款按原订单常规单价扣减及原规则清退剩余额度。[回执入账](../model/wallet_payment_receipt.go) · [充值完成与返利](../model/topup_finalize.go) · [退款定价](../model/wallet_refund_funding_capture.go)

后端与默认钱包按当前生产合同联合发布。format 1 在候选与晋升前备齐精确配对的前端产物。已确认具备 format 2 兼容能力时，后端金丝雀稳定后按对应合同继续前端激活。混跑时旧前端沿用旧报价语义。回退到旧后端时，新前端获取旧目录后恢复精确匹配。已经创建的阈值订单按原快照到账和记账。定向测试覆盖价差拒绝和兼容重放。[生产交付规则](../AGENTS.md)

## 验收

| 场景 | 验收 |
| --- | --- |
| 低于首档、恰好命中、门槛之间、高于末档 | 用上表、TOKENS 夹具和非单调夹具校验现金分、额度、展示金额和退款条款。非单调夹具采用 800 为 10%、1,000 为 8%，充值 2,000 加赠 160。 |
| 活动异常、渠道切换、租户及旧接口 | 校验目录三态和规则标记、微信折扣、非法规则、旧客户端精确匹配、旧兼容入口升级通知。 |
| 配置改变及版本混跑 | 旧报价在新节点保留精确逻辑。阈值报价改变赠送或金额时，旧节点返回 `QUOTE_STALE`。已创建订单原键重放读回快照。 |
| 实际资金 | 端到端账务用例使用门槛之间的自定义单。冻结现金、基础额度和赠送额度，修改配置后重放回执。核对钱包、累计实付、发票、返利和退款。 |

用例扩展 [报价和订单测试](../controller/topup_alipay_bonus_test.go) 及 [账务贯通测试](../controller/wallet_topup_bonus_accounting_test.go)。在仓库根目录执行定向检查。

```sh
go test ./controller -run 'TestWalletTopUpBonus' -count=1 -timeout=60s
go test ./controller -run 'TestWallet(TopUpQuoteAcrossRefundRollout|RefundTermsUseOriginalUnitAndCurrency|CompatibilityCanonical18RequiresUpdatedClient)' -count=1 -timeout=60s
git diff --check
```

前端与 QA 交叉确认渠道和报价契约、计价证据与两种前端交付格式。文档已纳入缓存目录刷新、微信原定价和非单调门槛的审查意见。
