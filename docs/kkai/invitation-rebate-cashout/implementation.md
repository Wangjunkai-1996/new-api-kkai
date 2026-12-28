# 邀请返利提现 V2.2 实施记录

[开发总览](README.md) · [接口设计](api.md) · [产品验收矩阵](qa.md)

**已完成本地代码与合成数据联调。新申请、微信、支付宝和新领单默认全部关闭。** 本记录对应 NewAPI 基线 `439ef2faf` 和独立 Invitations 基线 `7616647` 之上的工作区改动，两仓需配套评审。未操作生产环境。设计稿中的示例金额、账户和密钥不得作为经营参数。

## 从页面追到代码

| 功能 | NewAPI | Invitations 独立仓 |
| --- | --- | --- |
| 余额与提现共用入口、本人历史 | [领取卡](../../../web/default/src/features/invitations/components/user/rebate-transfer.tsx)、[历史](../../../web/default/src/features/invitations/components/user/rebate-requests.tsx)、[申请](../../../web/default/src/features/invitations/cashout/user-application.tsx) | `src/routes/user.rs` 保留旧余额契约，通过 `includeCash=true` 读取混合历史 |
| 报价、资格和收款资料 | [路由](../../../router/invitation_cashout.go)、[申请控制器](../../../controller/invitation_cashout_apply.go)、[实付与工单](../../../model/invitation_cashout.go) | `src/cashout/quote.rs` 负责定价、占用、额度及策略，`src/payout.rs`、`src/routes/admin.rs`、`src/balance_dispatcher.rs` 保护旧发放入口 |
| 逐单审批、扫码与查账 | [原审批卡](../../../web/default/src/features/invitations/components/admin/rebate-approvals.tsx)、[经办弹窗](../../../web/default/src/features/invitations/cashout/admin-dialog.tsx)、[权限](../../../service/authz/resources_invitation_cashout.go) | `src/cashout/actions.rs` 和 `src/runtime.rs` 负责状态、经办人及超时转核对 |
| 截图、回单、预览与结算 | [凭证控制器](../../../controller/invitation_cashout_evidence.go)、[加密存储](../../../service/invitation_cashout_assets.go)、[遮盖编辑器](../../../web/default/src/features/invitations/cashout/redaction-editor.tsx) | `src/cashout/receipt.rs`、`src/cashout/actions.rs` 负责加密回单、流水去重与发布 |
| 本人查证、未到账及通知 | [本人详情](../../../web/default/src/features/invitations/cashout/user-detail.tsx)、[工单](../../../model/request_ticket.go)、[操作恢复](../../../web/default/src/features/invitations/cashout/use-command.tsx) | `src/cashout/mod.rs`、`src/cashout/actions.rs` 保存原操作结果、争议和站内事件 |
| 原充值退款 | [退款协议](../../../service/wallet_refund_invitations.go) | `src/refund_rebates.rs` 绑定来源、退款阶段和现金处置 |

默认主题在邀请返利第四个页签及普通返利审批卡内增量修改，覆盖现有七种语言。Classic 未改。用户在微信或支付宝中收款，管理员在渠道应用中人工扫码并核对收款人与金额，系统没有自动出款指令。识别收款码和上传截图均不能证明到账。

## 业务规则与恢复

1. 首期只允许主站普通邀请人申请。合格充值必须有原规则快照、来源事件与核验一致的 CNY 实付收据。实付分乘历史比例逐笔四舍五入后相加，零扣项。缺少合格实付凭证的记录沿用原余额资格，证据冲突中止报价。同一明细不能重复走余额、直发或提现。
2. 预览用 `GET /quotes/preview`。正式报价有效 10 分钟，资料草稿有效 15 分钟。按报价内全部合格明细提交，候选超过 1000 条停止报价。每人同时最多一张在途单，日限按 UTC+8 零点计算并包含在途占用。审核与付款默认分人。待审可撤回，驳回须给出用户可见原因。
3. 验证领单后，同一付款尝试的姓名和码图各限读取一次，绑定经办人会话。页面最多展示 60 秒，服务端授权上限 120 秒。关闭页面主动停码，失联时由账本后台任务检查超时。经办人可停用自己的码并转待核对，交接及未付关闭另需权限。未付关闭须查账证据、独立复核。禁止因超时、断线或反馈再次扫码。
4. 渠道成功后先申报并停码，按顺序上传付款成功截图、登记交易号、内部回单号、实际金额与时间、制作遮盖副本、核对预览、二次验证结算。更换原件需重新登记回单并复核。流水按渠道、指定付款账户和交易号去重。原件缺失、金额不符、流水重复或版本过期不得结算。
5. 本人回单含掩码姓名、渠道、人民币金额、完整交易号（保留前导零）、付款时间和结算时间。本人只能放大当前已发布的脱敏副本。原图、内部回单编号和付款账户不下发给用户。撤图不改变已付事实，文字回单和「未收到款」仍可用。
6. 反馈先在 Invitations 建立争议保全，再由 NewAPI 本地事务幂等创建关联工单。每单一张，重复请求返回已有工单。若第二步失败，按原操作号主动查证可补建。工单正文仅含申请号和问题类型，受理后只能完成。站内通知直接读取同事务写入的事件，双端使用 `GET /notifications` 和 `POST /notifications-read`，没有外部消息推送。
7. 原充值退款遇到待审或待付款单时，准备阶段暂停，提交后关闭未付申请。正在付款或待核对时阻断退款并查原账。若准备阶段与领单发生竞争，转待核对并返回冲突，核实后重报。已付款按 `cash` 留存财务跟踪，钱包扣回和预留均为零，实际追偿需财务线下处理。
8. 客户端按一次意图生成 `Idempotency-Key`。断线先用 `GET /operations/:operation`，未知时由用户主动查证，用原键 `POST /operations/:operation/resolve`。账本串行返回原结果或封存未送达意图，拦截迟到写入。直接重发可能被实时权限或版本校验拒绝，禁止据此推断付款失败。查证不会复发亮码授权，也无法替代对外部渠道账单的核对。

## 配置与启用前检查

| 所属 | 配置 | 约束 |
| --- | --- | --- |
| NewAPI | `INVITATION_CASHOUT_URL` | 指向受信内网账本，固定路径 `/private/api/internal/cashouts`，独立于公开 API 前缀。使用受保护传输，不经公开前端转发 |
| 两端 | `INVITATION_CASHOUT_SECRET` 或同名 `_FILE` | 相同的独立签名密钥，32 至 4096 字节，无空白。Rust 文件必须直接位于 `/run/secrets`。不要混用退款密钥 |
| Invitations | `INVITATION_CASHOUT_LEDGER_KEY` 或 `_FILE` | 独立 32 字节密钥的 64 位十六进制表示。用于回单加密和流水索引，已绑定指纹后不可直接替换 |
| NewAPI | `INVITATION_CASHOUT_WECHAT_ACCOUNT`、`INVITATION_CASHOUT_ALIPAY_ACCOUNT` | 可选。未配置时按微信、支付宝分别自动去重，无需在管理端填写账户标识。已有别名沿用原值，避免改变历史流水去重范围，各实例应保持一致 |
| NewAPI | `KKAI_CASHOUT_ASSET_DIR`、`KKAI_CASHOUT_ASSET_KEY_ID`、`KKAI_CASHOUT_ASSET_KEYS` 或其 `_FILE` | 专用私有绝对目录，权限 `0700`，无符号链接。多实例共享持久化 POSIX 文件系统，支持锁、原子替换与 fsync。密钥表可用逗号分隔的 `id:base64(32字节)`，保留读取历史文件所需旧密钥 |
| NewAPI | `KKAI_CASHOUT_PROFILE_RETENTION_DAYS` | 默认 30 天，可覆盖为 1 至 36500 的整数。每 15 分钟清理过期草稿，并按配置期限处理账本确认可清除、无付款尝试的撤回或驳回资料。此期限不适用于付款截图、回单、已付或待核对订单 |

- Invitations 迁移 `migrations/202612270001_rebate_cashouts.sql`，配套 `src/db/cashout_catalog.rs`、启动预检及新旧写路径保护。NewAPI 依赖原工单、验证会话、实付收据和退款服务。另有[可选扩展](../../../pkg/kkaimigrate/schema_invitation_cashout.go)创建 `invitation_cashout_feedback`，通过 [迁移工具](../../../cmd/kkai-migrate/invitation_cashout.go) 的 `--invitation-cashout-expand` 指定 `plan`、`check` 或 `apply`，要求 `--json`，写入另需专用控制器证明 `/run/invitation-cashout-expansion/proof.json`。生产迁移需另行授权。
- [网关签名](../../../service/invitation_cashout.go)对固定受众与协议、时间、随机数和原始请求体做 HMAC-SHA256。请求头为 `X-Cashout-Time`、`X-Cashout-Nonce`、`X-Cashout-Signature`。服务时钟须同步，允许偏差 60 秒。重试更换传输随机数，业务操作号不变。
- 仅主站交互会话。后台 `invitation_cashout` 下有 `read`、`review`、`pay`、`reconcile`、`audit`、`configure` 六项权限。办理订单需读取权限及对应动作权限，配置独立授权。领单、结算、未付关闭及重发使用 `admin.invitation.cashout` 作用域和 `X-Security-Proof`。授权不得放入 URL。
- 原件查证通过 `POST /:id/audit-access` 登记原因，审计令牌有效 1 分钟，读取使用 `X-Cashout-Audit`。已付后重制需审计及核对权限，并提交 `auditToken`。预览当前副本返回 `X-Cashout-Preview`，结算或重发提交一次性 `previewToken`，有效 5 分钟，绑定会话及证据版本。
- 上传限一张 PNG/JPEG，最多 5,000,000 字节，边长不超过 4096，最多 600 万像素。渠道单码仅接受[当前校验规则](../../../service/invitation_cashout_assets_image.go)中的微信 `wxp://f2f0…` 和支付宝 `https://qr.alipay.com/fkx…`。实际渠道样本适用范围、告知内容和保存期限须在开放前核定。
- 普通用户返利审批的「提现设置」首次预填 20 元起提、单笔 2,000 元、每人每日 2,000 元、间隔 24 小时。已支持的渠道预选，默认可由同一经办人审核和付款，申请人仍不得自审自付。隐私告知可展开编辑，首次保存为 v1，改文案时自动更新版本。金额按元输入，最多两位小数，间隔按小时输入。接口继续使用整数分和秒。已保存的设置优先，打开弹窗不写入。新申请和管理员接单付款分开控制，首次均关闭。停用时保留查证、补证和历史访问所需的服务与密钥。出现现金记录后仅可回退至能识别这些记录的版本。

## 本地验证

| 范围 | 结果与边界 |
| --- | --- |
| 默认前端 | 邀请、工单、通知 21 个文件共 130 项通过，其中提现交互 23 项。类型检查 2 个项目 2199 个文件通过，改动文件 lint、格式及七语言键和占位符检查通过 |
| Go | 8 个包 48 项顶层定向测试通过。两项旧工单 CLI 正向用例因缺少冻结的历史兼容产物跳过。外部数据库用例按可用连接运行，新增扩展另在 SQLite 和 PostgreSQL 15 验证唯一约束及工单幂等创建，MySQL 未配置 |
| Invitations | 24 项定向测试通过，含 PostgreSQL 15 隔离库、迁移重跑、兼容预检、并发互斥、签名防重、回单和退款。格式通过。严格 Clippy 仍报告既有的 `manual_range_patterns` 一处、`too_many_arguments` 两处，豁免这两类后通过 |
| 跨服务 | [Go 联调用例](../../../controller/invitation_cashout_integration_test.go)搭配 `src/db/tests/cashout.rs` 的 `local_gateway_fixture`。模拟 Gin 用户会话，Go 控制器、SQLite、Rust HTTP 和 PostgreSQL 实际执行。两渠道各完成一轮合成流程，10000 分和 9800 分按 5% 共 990 分。覆盖缺证拦截、前导零、预览和用户副本字节一致、撤回重发、重复反馈和现金退款预览不扣钱包额度 |

常用定向回归命令分别在对应目录运行。跨服务用例需要单独启动临时隔离环境，普通测试跳过该入口。

```sh
# web/default
bun run test src/features/invitations src/features/requests src/components/request-notification-content.test.tsx --testTimeout=9000
bun check -b
bun run i18n:check

# NewAPI 根目录
go test -timeout 120s ./service ./controller ./router ./model ./pkg/kkaimigrate ./cmd/kkai-migrate ./service/authz . -run 'Test(Cashout|InvitationCashout|WalletRefundInvitationSource|RequestTicket|RuntimeSchemaSnapshot|RuntimeReadSchemaPrewarm|ApplicationBackgroundJobsDeclareLeaderWriteBoundary)' -skip '^TestInvitationCashoutLocalLedger$' -count=1 -v

# Invitations 根目录，已备好本地依赖时
cargo test --locked --offline --bin invitations cashout
```

跨服务复测仅使用空白本机测试库，按 Rust 夹具要求设置 `TEST_DATABASE_URL` 指向 `127.0.0.1:53066/postgres`，按 Go 联调用例在 Rust 进程设置两套固定测试值 `INVITATION_CASHOUT_SECRET`、`WALLET_REFUND_INVITATIONS_SECRET` 和独立临时账本密钥 `INVITATION_CASHOUT_LEDGER_KEY`。两端设置 `KKAI_CASHOUT_LOCAL_FIXTURE=1`。Rust 端运行 `cargo test --locked --offline --bin invitations local_gateway_fixture -- --ignored --nocapture`，待回环服务 `127.0.0.1:53101` 就绪后，Go 端运行 `go test ./controller -run '^TestInvitationCashoutLocalLedger$' -count=1 -v`。默认微信，换新夹具后在 Go 端指定 `KKAI_CASHOUT_LOCAL_CHANNEL=alipay` 复测支付宝。结束后释放夹具和临时数据库。

**放行前仍需完成**　按[36 条用例](qa.md)逐项签收，补齐 MySQL、真实浏览器桌面与移动端、真实登录及角色切换、渠道样本和人工财务核账验收。核实共享存储与备份恢复、历史密钥、已付与争议证据留存、孤立保全文件核对、未结单巡检和告警责任。当前自动清理不删除付款证据、已付资料或结果未知的保全对象。未做全量回归、真实付款、生产迁移、构建或发布。
