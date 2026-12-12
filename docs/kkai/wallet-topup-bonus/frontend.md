# 支付宝充值赠送前端实施与验收

计价、退款和发布按主方案执行。 [充值赠送主方案](../wallet-topup-bonus-plan.md)

## 1. 接口与金额来源

| 接口 | 接收或发送 | 前端处理 |
| --- | --- | --- |
| `GET /api/user/topup/info` | 可选 `alipay_topup_bonus`。活动中为 `{ status: "active", tiers_bps: { "100": 200 } }`。读取异常为 `{ status: "unavailable" }`。 | 在 `TopupInfo` 和 `useTopupInfo` 中按状态解析。保留现有 `discount`。目录返回的档位仅用于选择区徽标和活动提示。 |
| `POST /api/user/topup/quote` | 在现有请求外层发送 `promotion_capability: 1`。响应可带 `promotion`。 | 生命周期模式下的支付宝请求始终附带能力字段，包括目录省略或缓存尚未刷新的情况。金额、渠道、租户和签名报价沿用既有传递方式。 |
| 报价、当前单与订单详情 | 可选 `promotion` 含 `mode: "bonus"`、`bonus_bps`、`base_quota`、`bonus_quota`、`base_credit_display`、`bonus_credit_display`。 | 加入 `PaymentPricing` 和 Zod 的 `orderSchema`，同时在报价 `.pick()` 加入该字段。创建结果、当前单、历史详情复用接入后的订单解析。 |

目录的档位键为 1 至 9,007,199,254,740,991 的规范十进制字符串，基点为 1 至 10,000 的整数。档位上限与默认钱包的安全整数范围一致。报价 `bonus_bps` 接受 0 至 10,000，基础和赠送额度用十进制整数字符串，展示金额使用与 `credit_display` 相同的 `{ amount, unit }` 形状。活动模式下未命中档位返回零基点和零赠送，仍按活动模式显示常规价。命中档位但赠送取整为零时，只显示实际金额。历史单和旧服务端省略字段时沿用当前解析。

有效报价的应付取 `payable_payment`，回退到 `expected_payment` 的规则沿用现有组件。总到账来自 `credit_display`。赠送行直接显示 `bonus_credit_display`，用 `bonus_quota` 判断是否为正。继续用 `formatPaymentMoney` 格式化现金，额度保留服务端精度，使用字符串或 `BigInt` 判断和比较。目录的 `tiers_bps` 可格式化为百分比，实际赠送额度由服务端计算。

目录字段缺失时兼容旧服务端。选择支付宝时，若目录宣告活动可用而报价缺少 `promotion`，先作废该报价并重新获取目录和报价。若重新获取后仍不一致，显示「充值规则正在更新，请刷新后重试」并暂停支付宝新单。目录刷新为关闭且报价恢复旧规则时，等待用户检查更新后的金额。若目录缓存仍为关闭，签名报价已含赠送，则用签名报价展示明细并刷新目录徽标。解析失败走现有请求错误与刷新路径。

[目录类型](../../../web/default/src/features/wallet/types.ts) · [目录请求](../../../web/default/src/features/wallet/hooks/use-topup-info.ts) · [生命周期契约](../../../web/default/src/features/wallet/payment-flow-types.ts) · [Zod 解析](../../../web/default/src/features/wallet/payment-flow-api.ts) · [金额格式化](../../../web/default/src/features/wallet/lib/payment-flow.ts)

## 2. 选择档位与订单展示

| 页面状态 | 显示 | 行为 |
| --- | --- | --- |
| 主站支付宝活动可用 | 预设卡显示「100 USD」「赠送 2%」，组标题「选择基础额度」。最高赠送只取当前可选预设的最大值。 | 按原始金额精确匹配目录。100 档和自定义输入 100 走相同的报价请求，99 和 101 走无赠送报价。 |
| 报价处理中 | 保留当前选择，支付金额和到账合计暂留空或显示报价加载状态。 | 禁用「核对并支付」。报价完成后通过现有状态区域通知金额更新。 |
| 活动报价成功 | 主金额「应付 ¥100.00」，明细「到账额度 102 USD」「其中赠送 2 USD」。零赠送只显示总额。 | 按签名报价的 `promotion.mode` 去掉「原价」「已节省」。活动关闭的旧折扣报价继续沿用折扣展示。 |
| 支付宝暂不可用 | 「暂时无法获取支付宝充值规则，请刷新后重试」。 | 禁用该渠道的新单，保留渠道切换、查看历史和继续支付已有订单。 |
| 已创建，待支付或待确认 | 应付金额、预计到账及预计赠送。 | 使用订单快照。有 `received_payment` 时显示核实的实付现金。 |
| 到账待核查（`credit_review`） | 展示订单金额和预计到账额度。 | 继续显示待核查状态。当前接口在已入账订单上投影核实的实付款，渠道报告已支付的待核查订单仍按回执字段决定是否展示实付。 |
| 到账完成（`success`） | 「到账额度 102 USD」「其中赠送 2 USD」。有回执时显示「实付 ¥100.00」。 | 当前单和历史详情展示同一份冻结值。成功单缺少回执时，现金沿用「订单金额」，到账状态仍按成功展示。历史列表继续显示支付凭证和到账总额。 |
| 已结束、已取消或支付失败 | 沿用已有状态，展示原报价时标注预计到账。 | 根据现有允许操作展示按钮。金额和赠送记录按创建时的订单快照读取。 |

预设保留 USD 或最小额度单位。现金主金额显示渠道货币，避免把分组用户的基础档位文案写成固定的 ¥100。支付宝的赠送徽标只对正在使用该渠道的主站生命周期页面生效。切换渠道时即时更新卡片内容，其他渠道和租户继续沿用当前展示。最小额度单位使用现有本地化标签。

`RechargeFormCard` 继续渲染选择区与支付侧栏。将活动目录与选择区结合，签名明细交由 `PaymentAmounts` 处理。当前单和历史详情复用该组件呈现冻结金额，并使用订单的 `display_status` 和 `received_payment` 区分预计额度、到账额度与实付现金。金额组件沿用原有状态标题和支付凭证区域，单次呈现实付金额。使用现有徽标、焦点、布局、淡入和减少动态效果设置。

[充值卡](../../../web/default/src/features/wallet/components/recharge-form-card.tsx) · [金额明细](../../../web/default/src/features/wallet/components/payment-amounts.tsx) · [当前订单](../../../web/default/src/features/wallet/components/current-topup-order.tsx) · [订单历史](../../../web/default/src/features/wallet/components/dialogs/billing-history-dialog.tsx)

## 3. 报价和支付状态

1. 沿用现有身份范围与目录键 `['wallet-payment', ...identity, 'info']`。报价保持 `['wallet-payment', ...identity, 'quote', debouncedQuoteRequest]`，请求对象包括渠道、方式、金额或商品和适用的能力字段。沿用 300 毫秒防抖、请求信号、`quoteSettled` 和 `activeQuoteRequest`。只提交与当前选择、身份和能力一致的报价。切换后晚到的旧结果只留在原查询键下。
2. 新选择、目录异常、刷新中及缺少有效报价时禁用支付。回切已缓存的选择可重用仍有效且与目录一致的报价。目录报告活动开启、关闭或所选比例变更时，作废受影响的当前报价并重新获取。已有订单页面继续读取订单查询。
3. 报价自然过期时，沿用现有占位支付窗口和过期后刷新逻辑。刷新目录与报价后，把可选赠送明细纳入 `hasSamePaymentTerms`。对比模式、基点、基础和赠送额度、展示单位与金额，并继续比较现金、总到账和退款条款。选项仍一致、条款也相同时允许沿用当前点击。条款变化时关闭占位窗口，提示「充值报价已更新，请核对金额后再次付款」。
4. 服务端明确返回 `QUOTE_STALE` 或 `QUOTE_EXPIRED` 时，关闭占位窗口并清除已被拒绝的下单尝试。金额、渠道和身份仍匹配时，作废当前缓存的报价，刷新目录和报价，待用户重新点击。刷新失败时展示可重试反馈，遵守目录与报价限流的 `Retry-After`。网络中断、下单 503 等不确定结果可能已有订单，保留同一幂等键、报价与流程修订号，继续原订单恢复。
5. 收到 409 `CLIENT_UPGRADE_REQUIRED` 时展示「当前页面版本无法创建这笔支付宝充值，请刷新钱包后重试」。关闭占位窗口并停止使用原报价。兼容入口返回可读错误，验收时核对旧页面能否提示刷新。支付宝报价返回 503 `WALLET_STATE_UNAVAILABLE` 时，刷新目录并给出手动重试入口。同一错误出现在创建订单后先按原请求恢复。历史、继续支付和状态查询仍可操作。

`index.tsx` 仍依据 `wallet_lifecycle_ready` 选择页面。真正的旧 schema 使用原充值页和原接口。已经确认生命周期的页面保留其支付尝试，能力异常时沿用现有写入控制，避免在故障中切到另一条购买路径。发布时先交付兼容的前后端，再启用赠送活动。

[钱包入口](../../../web/default/src/features/wallet/index.tsx) · [报价页面](../../../web/default/src/features/wallet/lifecycle-wallet-page.tsx) · [下单流程](../../../web/default/src/features/wallet/hooks/use-wallet-payment-flow.ts) · [钱包错误提示](../../../web/default/src/features/wallet/components/wallet-request-error.tsx)

## 4. 后台支付设置

在 Epay 设置区域加入「支付宝充值赠送」。管理员看到开关、可增删档位表，以及「基础额度」「赠送比例 (%)」字段。关闭状态仍可编辑和保存档位。显示「此设置适用于主站支付宝。充值金额与档位相同时自动赠送，启用后按常规单价收款」。示例明确标出单价前提，例如「按 ¥1 对应 1 USD 基础额度，100 档赠送 2%，实付 ¥100.00，到账 102 USD」。在移动宽度下保留输入标签、行错误和可触达的删除按钮。

1. `GET /api/option/` 继续返回原 `data` 数组，在响应外层可带 `alipay_topup_bonus_supported: true`。在 `SystemOptionsResponse` 接入该字段，复用 `useSystemOptions` 的响应及查询键。Epay 区域打开后主动刷新一次，等本次成功响应同时包含能力标记和 `payment_setting.alipay_topup_bonus` 条目再允许编辑及保存。直接从当前响应的 `data` 数组取原始条目，避免默认设置补值掩盖键缺失。支持活动的服务端在数据库无记录时返回显式关闭配置。主库读取失败省略该条目。旧版可能返回以前保存的条目，能力标记缺失时同样暂停编辑并提示刷新。服务端返回 `alipay_topup_bonus_invalid: true` 时显示配置无效。管理员可明确保存经过校验的替换值。
2. 档位以字符串暂存表单输入，接受 1 至 `9007199254740991` 的规范十进制整数。标注重复和超限档位。比例接受 0.01% 至 100.00%，支持点和逗号作小数分隔符，小数最多两位。用整数部分和补齐两位的小数部分转换到基点，拒绝重复、无效格式和越界值。启用至少有一项有效档位。无可见预设的档位提示「可通过自定义金额命中」。提交前后均按同样约束校验，序列化后的配置限制为 16 KiB。
3. 「从已保存的折扣导入缺失档位」（Import missing tiers from saved discounts）读取当前已保存的 `payment_setting.amount_discount`。对规范的正安全整数金额及大于 0 且小于 1 的折扣系数，用 `round((1 - factor) * 10000)` 转为基点。跳过无法得到正整数基点的条目。导入将所有可换算的缺失金额加入表单草稿，包括只能通过自定义金额命中的条目。保留已有草稿行、赠送比例和开关状态。导入只编辑草稿。管理员确认后显式保存配置，首次启用时显式打开开关。原折扣仍供现有渠道和兑换码估值使用。
4. 赠送配置有改动时，在保存前刷新 Options，按最新能力标记与配置行确认接口可用。如果另一位管理员已更改配置，且保存草稿会改写该配置，保留草稿并提示刷新后重新编辑。通过现有 `useUpdateOption` 保存一条完整的 Options 记录，值序列化为 `{"enabled":true,"tiers_bps":{"100":200}}`。复用 Epay 区域的表单提交。保存请求进行中禁用重复提交。失败保留编辑值并显示后端字段错误或可重试提示。收到保存成功后，用该次提交的值更新表单基线并刷新系统选项。后台刷新时保护尚未保存的输入。

[系统选项读取](../../../web/default/src/features/system-settings/hooks/use-system-options.ts) · [账单设置注册](../../../web/default/src/features/system-settings/billing/section-registry.tsx) · [支付设置](../../../web/default/src/features/system-settings/integrations/payment-settings-section.tsx) · [保存选项](../../../web/default/src/features/system-settings/hooks/use-update-option.ts)

## 5. 定向验收

| 测试文件 | 验收 |
| --- | --- |
| `wallet/components/recharge-form-card.test.tsx` | 活动的标签、最高赠送、100 到 102、200 到 208、未命中与零赠送。验证切换渠道立即移除支付宝赠送，旧折扣仍正常。 |
| `wallet/payment-flow-api.test.ts`、`wallet/lib/payment-flow.test.ts` | 报价和订单解析保留赠送字段，接受旧字段缺省。钱包额度保持字符串精度。相同实付和总额但活动条款变化时，比较结果为变化。 |
| `wallet/tenant-wallet.test.tsx`、`wallet/hooks/use-wallet-payment-flow.test.tsx` | 主站支付宝预设和同值自定义请求，99 与 101，跨租户隔离。快速切换渠道和金额、旧请求晚到、目录和报价冲突、无可用配置、过期条款一致或变化、409 重新报价、刷新失败、升级提示，以及未知下单结果继续同键恢复。至少一条用真实充值卡与支付明细组件走到发出下单请求。 |
| `wallet/components/current-topup-order.test.tsx`、`wallet/components/dialogs/billing-history-dialog.test.tsx` | 待支付、到账待核查、成功和关闭状态使用正确金额标签。渠道已报告支付的待核查订单缺少回执时显示订单金额和预计到账。成功单缺回执时仍显示到账额度，现金只标订单金额。活动关闭或比例变更后，历史订单仍显示创建时金额。旧单缺少赠送字段仍可查看。 |
| `system-settings/integrations/payment-settings-section.test.tsx`（新增定向用例） | 开关与档位一起提交，2% 往返为 200 基点，0.01% 和 100% 正常。拒绝重复、超出安全整数、超过两位小数和空档位开启。保存失败保留输入，关闭并重新加载后保留档位。仅缓存或历史条目、缺标记或缺条目时禁止保存。格式错误的持久化值可以手动替换。 |
| 后台导入缺失档位 | 从已保存的折扣导入 100、200、500、800、1,000 五档和有效自定义档。10、50 标准价档不生成赠送行。验证无效数字和舍入为零的系数被跳过，重复导入保留已有草稿及比例，活动开关沿用导入前的状态。验证折扣编辑中的未保存值不参与导入，只有显式保存才提交赠送配置。 |
| `wallet/wallet-payment-i18n.test.ts` | 将充值卡新增文案纳入钱包翻译检查，覆盖 `en`、`zh`、`zh-TW`、`fr`、`ja`、`ru`、`vi`，核对插值参数和可读标签。设置文案沿用系统设置语言资源。 |

本地页面验收使用模拟接口和既有登录测试环境。检查桌面、窄屏和 200% 缩放，核对 CNY 现金与 USD 额度的单位、键盘选档、焦点顺序、加载状态及金额变化的可读提示。覆盖图中 ¥100 的主路径，并使用不同分组价格验证相同档位允许不同实付。

实现完成后可在 `web/default` 执行下列定向命令。

```sh
bun run test src/features/wallet/components/recharge-form-card.test.tsx src/features/wallet/components/current-topup-order.test.tsx src/features/wallet/components/dialogs/billing-history-dialog.test.tsx src/features/wallet/payment-flow-api.test.ts src/features/wallet/lib/payment-flow.test.ts src/features/wallet/hooks/use-wallet-payment-flow.test.tsx src/features/wallet/tenant-wallet.test.tsx src/features/wallet/wallet-payment-i18n.test.ts src/features/system-settings/integrations/payment-settings-section.test.tsx
```
