# 钱包充值赠送开发文档

2026 年 12 月 13 日 · 业务范围以[钱包充值按档赠送实施方案](../wallet-topup-bonus-plan.md)为准。

| 角色 | 开发交付 |
| --- | --- |
| 支付后端 | 配置读写、常规价与赠送计算、报价签名、下单兼容、订单展示字段。 [后端开发](backend.md) |
| 钱包和管理后台前端 | 活动目录、选档和核对付款、订单详情、后台配置、多语言与交互测试。 [前端开发](frontend.md) |
| 财务账务与 QA | 回执与额度入账、退款、开票和返利核对，覆盖从配置变更到相邻版本回退的验收。 [账务与验收](accounting-and-acceptance.md) |

## 联调基准

使用主站、Epay 的 `alipay`、普通用户组倍率 1、常规单价 ¥1 对应 1 USD 基础额度。测试夹具固定 1 USD 等于 500,000 钱包最小额度单位。活动配置为 `100: 200` 基点，实际支付渠道的已核实凭证为 CNY 10,000 分。

| 时点 | 可见金额与数据库证据 |
| --- | --- |
| 列出档位 | 100 USD 基础额度和赠送 2%。目录返回 `alipay_topup_bonus` 的可用状态与比例。 |
| 获得报价 | `expected_payment.amount_minor="10000"`，`credited_quota="51000000"`，`credit_display.amount="102"`。签名活动拆分的 `base_quota="50000000"`、`bonus_quota="1000000"`，分别展示 100 和 2 USD。 |
| 创建订单 | 平台已保存订单快照。网关收到 ¥100.00。订单处于待支付，钱包余额尚未增加。 |
| 确认支付 | 同一订单到账一次，余额增加 102 USD 额度。累计实付增加 ¥100.00，生成一条有效开票来源和一条充值完成事件。 |
| 核对返利 | 适用返利率 5% 的夹具产生 5.10 USD 返利。 |
| 退余额 | 仅使用该单的 20 USD 额度后，可退现金扣除 3% 手续费，原路实退 ¥77.60，对应未使用额度为 82 USD。 |

选档与后台示例可以使用活动目录。支付确认使用签名报价，订单详情使用已经冻结的快照，实付和开票读取核实的支付凭证。报价请求包含 `promotion_capability: 1`，报价和订单响应共用可选 `promotion` 结构。原来的钱包金额、订单状态和错误包提供兼容基础。 [钱包接口](../../../dto/wallet_payment.go) · [报价和创建](../../../controller/topup_lifecycle.go) · [支付回执](../../../model/wallet_payment_receipt.go)

## 实现与验收顺序

1. 后端定义并校验活动配置和可选 API 字段，使用默认关闭的配置联调。前端用三态目录和报价、订单夹具并行开发，覆盖签名报价的超时、服务端退回重报和列表／详情状态。
2. 钱包报价和创建路径合并后，在本地用正式 HTTP 路由核对签名、作用域、幂等、金额和赠送。财务用验签回调、对账和账本夹具核对平台收款、总额度及退款等结果。补齐关闭、旧代码和相邻版本读取历史订单的验证。
3. 集成验证按 [账务与验收](accounting-and-acceptance.md) 的场景记录命令和实际命中结果。功能验证完成后按 [生产交付规则](../../../AGENTS.md) 的前后端联合发布路径处理，部署和激活沿用[实施方案第 7 节](../wallet-topup-bonus-plan.md#7-开发验收与发布顺序)。

## 代码质量要求

- 计价在服务端完成。新增活动计算沿用已有数量换算、Decimal、数据库容量检查和定价快照。现金继续按分存放，钱包最小单位整数通过十进制字符串传输。现金、基础额度和赠送额度分别验证边界。
- 直接在现有钱包控制器、支付定价、Options、DTO 与前端钱包组件的职责边界内改动。配置解析和复用的计价要有清晰入口。以一个活动配置、一个签名报价、一个订单及一个充值资金批次串起流程。
- 保持支付写请求的会话、渠道和站点约束。重放仍需核对签名和身份。新单重新核对活动与额度，网关回调沿用原有核实与资金去重机制。后台配置通过既有设置权限和拦截。
- 采用项目的 JSON 封装、数据库兼容写法、前端 i18n 和测试惯例。回归用例保护可观察的金额、状态、账本和兼容承诺。优先断言业务结果，使用确定的夹具数据与时钟。

## 功能覆盖

| 方案范围 | 实现与验收证据 |
| --- | --- |
| 运营启停与档位 | 从已保存的折扣导入缺失档位到草稿，同一次显式提交保存开关和档位。管理页识别相邻版本，错误配置隔离到主站支付宝。 |
| 选档与金额 | 固定／自定义精确命中，未命中常规价，分组倍率，USD 与 TOKENS，最小额度舍入与容量。核对目录、网关请求和冻结订单三处。 |
| 签名报价和支付 | 能力标记、固定价条款、有效期、配置变化、用户／租户绑定、幂等重放、结果未知后的恢复。 |
| 收款与账务 | 验签、渠道核对、补证、金额冲突、重复和迟到通知，按原单一次入账，现金和总额度各有对应证据。 |
| 钱包展示 | 选档、核对付款、当前订单、历史和管理员详情，覆盖预计收款、已核验现金及已入账，保留七套语言及键盘操作。 |
| 财务和下游 | 原常规价退款、占用现金、赠送清退、未付附属项、发票净额、邀请返利和兑换码估值。 |
| 制度边界与回退 | 旧 schema、旧客户端、活动关闭、微信等其他渠道、租户、会员和订阅，相邻版本处理已创建单。 |

## 交叉审查记录

| 审查方向 | 源代码发现 | 开发文档中的处理 |
| --- | --- | --- |
| 前端和财务审查后端设置 | 旧版通用 Options 会从数据库加载任意已有配置键。保存过的活动键在回退后也可能出现。 | 管理读接口提供独立的 `alipay_topup_bonus_supported` 能力字段。前端用当前能力及配置行决定可编辑性，验收覆盖已持久化配置后回退。 [配置同步](../../../model/option.go) · [配置读取](../../../controller/option.go) |
| 后端审查前端下单恢复 | 创建接口可能保存订单后才返回 `WALLET_STATE_UNAVAILABLE`，浏览器收到 503 时无法仅凭错误码判定是否已创建。 | 前端保留原请求键和报价，先恢复或重放原单。明确的 `QUOTE_STALE` 才沿用新报价和二次确认流程。 [创建及响应](../../../controller/topup_lifecycle.go) · [支付动作](../../../web/default/src/features/wallet/hooks/use-wallet-payment-flow.ts) |
| 财务审查订单展示和金额边界 | `received_payment` 由已入账凭证投影。TOKENS 原始支付数量可带不足一份的额度，基础入账仍沿用整份规则。 | 待补证和成功但缺回执各有展示用例。TOKENS 使用可复算夹具，同时验证现金、基础额度和总到账。 [订单投影](../../../controller/topup_lifecycle.go) · [Epay 换算](../../../service/wallet_epay_pricing.go) |
| 后端审查回调夹具 | Epay 回调生成固定 CNY 的证据，正确金额但缺支付时间可由对账补证，错额按原交易保留冲突证据。 | 拒绝错币种的测试落到回执核对层。网关集成用例验证有效通知、补证、错额与重放，并记录收据、余额和返利结果。 [Epay 通知](../../../service/wallet_payment_webhook.go) · [支付回执](../../../model/wallet_payment_receipt.go) |
| 前端审查档位数值 | 现有默认钱包对用户输入使用 `Number.isSafeInteger`。超出其范围的活动档位无法通过前台精确选择。 | 活动配置的档位键在后台和服务端均限制在安全整数范围。既有常规报价继续按各接口原来的金额校验。 [报价输入](../../../web/default/src/features/wallet/lifecycle-wallet-page.tsx) |

以上为开发文档和源代码走查结论。实现验证的结果由各分册列出的回归用例和集成验收记录。

## 本地实现验证

后端测试使用本地数据库及支付网关夹具。浏览器使用真实 React 组件、项目样式和隔离示例数据。上线前仍需用相邻版本、生产支持的数据库及支付链路完成发布验收。活动启停应在新版后端已统一提供服务后操作。

| 范围 | 结果 |
| --- | --- |
| 支付后端 | 活动价和到账拆分、配置校验、主站与租户隔离、兼容入口、旧报价失效、签名和身份校验、幂等重放通过。活动启用后，先前创建的折扣单仍按实付 ¥98.00 入账 100 USD。 |
| 记账及回归 | 模拟支付宝付款 ¥100.00 只到账一次，到账 102 USD。发票候选和累计实付为 ¥100.00，返利事件记录 102 USD 基数。消耗 20 USD 后，退款预览净退 ¥77.60 并清退 82 USD。回执冲突、迟到回执及已结算退款的既有定向测试通过。 |
| 前端 | 钱包与后台 8 个测试文件共 123 例通过。七种语言 7 例通过。定向 TypeScript 和 Oxlint 通过。 |
| 本地 Chrome | 1440px 和 390px 核对充值卡、支付明细、待核查单、成功单和后台档位编辑。未观察到横向溢出。 |
| 既有问题 | Impeccable 提示现有充值卡的顶部色边，保持原样。后端 `TestLocalesRenderEveryKey` 因四个既有图片错误键未在 `i18n/keys.go` 声明而失败，HEAD 也存在此差异。本次新增语言键已通过对应定向验证。 |

后端命令均从仓库根目录执行。以下定向测试和空白检查通过。

```sh
go test ./setting/operation_setting -run 'TestAlipayTopUpBonus'
go test ./model -run 'TestAlipayTopUpBonus'
go test ./controller -run 'TestWallet(TopUpBonus(Pricing|Catalog|Retains)|TopUpQuoteAcrossRefundRollout|RefundTermsUseOriginalUnitAndCurrency|CompatibilityCanonical18RequiresUpdatedClient)'
go test ./controller -run 'TestWallet(TopUpBonus(Pricing|Retains)|LegacyEpayCreatesExactCashSnapshotWithoutV18Objects)'
go test ./controller -run 'TestWallet(TopUpBonusRetains|CompatibilityCanonical18RequiresUpdatedClient)'
go test ./controller -run '^TestWalletTopUpBonusSettlesExistingDiscountOrder$'
go test ./controller -run '^TestWalletTopUpBonusAlipayAccounting$' -count=1 -timeout 45s
go test ./controller ./model ./service -run 'Test(WalletTopUpBonusAlipayAccounting|EpayCallbacksRejectAmbiguousSignaturesBeforeSettlement|WalletEpayPaidCallbackPersistsBeforeAckWithoutMerchantHTTP|WalletFlowRetainsResultAndOriginalIdempotentOrder|WalletVerifiedLatePaymentCreditsOnceAndRetainsSecondPayment|WalletReceiptConflictDoesNotPoisonDurablePricingProofRetry|WalletRefundRedemptionOnlinePrice|WalletRefundSettlementPreservesNewDeposits)$' -count=1 -timeout 60s
go test ./i18n -run '^TestBackendMessageLanguage$'
git diff --check
```

以下命令从 `web/default` 执行并通过。浏览器预览使用临时本地入口，相关文件及进程已清理。

```sh
bun run test src/features/wallet/{components/recharge-form-card.test.tsx,components/current-topup-order.test.tsx,components/dialogs/billing-history-dialog.test.tsx,payment-flow-api.test.ts,lib/payment-flow.test.ts,hooks/use-wallet-payment-flow.test.tsx,tenant-wallet.test.tsx} src/features/system-settings/integrations/payment-settings-section.test.tsx
bun run test src/features/wallet/wallet-payment-i18n.test.ts
bun check --project tsconfig.app.json --no-pretty src/features/system-settings/integrations/{payment-settings-section.test.tsx,payment-settings-section.tsx} src/features/wallet/{lifecycle-wallet-page.tsx,tenant-wallet.test.tsx}
node_modules/.bin/oxlint -c .oxlintrc.json src/features/system-settings/integrations/{alipay-bonus-config.ts,alipay-bonus-editor.tsx,payment-settings-section.tsx,payment-settings-section.test.tsx} src/features/system-settings/types.ts src/features/wallet/{components/current-topup-order.tsx,components/current-topup-order.test.tsx,components/payment-amounts.tsx,components/recharge-form-card.tsx,components/recharge-form-card.test.tsx,hooks/use-topup-info.ts,hooks/use-wallet-payment-flow.ts,index.tsx,lib/payment-flow.ts,lifecycle-wallet-page.tsx,payment-flow-api.ts,payment-flow-api.test.ts,payment-flow-fixtures.ts,payment-flow-types.ts,tenant-wallet.test.tsx,types.ts,wallet-payment-i18n.test.ts}
bun run i18n:sync
node_modules/.bin/oxfmt --check src/features/system-settings/integrations/{alipay-bonus-config.ts,alipay-bonus-editor.tsx,payment-settings-section.tsx,payment-settings-section.test.tsx} src/features/system-settings/types.ts
```

浏览器预览命令为 `bun x --no-install rsbuild dev --config .wallet-bonus-preview/rsbuild.config.ts` 和 `node .wallet-bonus-preview/check.cjs`。Impeccable 使用 `impeccable detect --json` 定向检查变动界面。后端资源检查使用 `go test ./i18n -run 'Test(BackendMessageLanguage|LocalesRenderEveryKey)'`。

完整套件跳过。验收矩阵中的真实支付、原路退款提交及清退、Invitations 消费和返利冲正、MySQL 与 PostgreSQL 实例、相邻版本实机切换仍需独立验证。活动默认关闭，当前交付为本地代码。
