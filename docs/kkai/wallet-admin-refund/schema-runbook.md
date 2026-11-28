# 主站钱包退款扩展与回退

适用扩展为 `wallet-refund-v1`。交付物包括 NewAPI 钱包批次与冻结表、余额变化捕获触发器、管理员退款记录，以及 Invitations 独立的奖励占用。首版原渠道人工付款。本文定义实施窗口，现场状态由执行窗口重新观测。[开发总纲](./README.md) · [钱包规则](./wallet.md) · [Invitations 协议](./invitations.md)

## 进入窗口前

1. 确认精确的本地应用提交、编译产物和匹配的控制器 pin。在已确认的相邻基础设施仓库执行 `make newapi-status`。按基础设施手册 05、33、36 的同类扩展流程取得生产 PostgreSQL 身份、canonical 版本和摘要、相关扩展回执、实际 serving／writer／回退镜像的运行契约。用本次不可变产物执行 `/kkai-migrate --describe-contract --dialect postgres --json` 比对。控制器必须另行交付并通过本扩展的证明生成、自检及安装验收。视频 webhook 的控制器子命令仅用于其自身的扩展。
2. 核实 NewAPI 主库与 Invitations 财务库的新鲜备份、加密清单和异地校验和，在隔离实例还原并对订单、结算、钱包、邀请发放和 outbox 对账。保留当前与回退镜像、源码、构建清单、账务开关和恢复凭据。记录预计写锁窗口和实际演练耗时。
3. 本次生产 schema 写入须有针对扩展、目标库和实施窗口的单独授权。使用已确认的控制器固定挂载和数据库身份，不在 shell 参数或日志中展开 DSN/密钥。应用日常发布与 schema 扩展分别记录。

## 主机控制器

在 Mac 按正常生产流程构建一次外置前端的 `feature` 应用工件。由同一次构建的元数据生成退款 schema 工件计划，`INFRA_SHA` 必须是已安装控制器的完整提交。将工件计划、原元数据和原归档通过受控私网路径一起交付。后续应用发布继续使用这份不可变工件。

```sh
python3 scripts/kkai/prepare-maintenance-release.py create --metadata METADATA.json \
  --planned-infra-sha INFRA_SHA --planned-deployment-protocol wallet-refund-v1
sudo kkai-newapi-schema-migrate wallet-refund prepare --release-plan RELEASE.online.json
sudo kkai-newapi-schema-migrate wallet-refund plan --artifact-receipt RECEIPT.json
```

核对导入回执、数据库名、schema 名、canonical 版本与摘要、两个必需扩展回执、`plan_checksum`、控制器 SHA、进程证据与 `state`。出现部分对象或结构冲突时，先核对数据库及审计记录。收到该次生产 schema 授权并核实备份可恢复后，使用最新只读计划返回的 `confirmation_sha256`。

```sh
sudo kkai-newapi-schema-migrate wallet-refund apply --artifact-receipt RECEIPT.json \
  --confirm-plan-sha256 CONFIRMATION_SHA256
sudo kkai-newapi-schema-migrate wallet-refund plan --artifact-receipt RECEIPT.json
```

控制器临时开启受限迁移角色，在固定挂载递交 120 秒有效证明。二进制在 schema 锁内用单个事务安装退款表及捕获触发器。控制器确认角色已恢复为 `NOLOGIN`，再通过 standby 执行 `check`，要求 `ready`。保存最终计划和审计记录。本地开发沿用运行时迁移。退款表与旧版应用共存时，捕获触发器会记录已纳管账号上未归类的主钱包变化。

## 逐步启用

在主站以 Root 权限通过现有 `PUT /api/option/` 分别写入两个选项。请求体使用 `key` 和字符串 `value`。每次检查主库和操作响应后再继续。

1. 首次交付时，在主库显式保存 `WalletRefundEnrollmentEnabled=false` 和 `WalletRefundNewEnabled=false`，并保持所有进程的 `WALLET_REFUND_TRACKING_ENABLED`、`WALLET_REFUND_NEW_ENABLED` 关闭。按标准灰度先交付识别这两个数据库选项的代码，同时升级 Invitations 的协议、权限和 writer。较早的版本会忽略建账选项，部分版本还将缺失的受理选项视为允许。
2. 第二次蓝绿交付配置资金写入进程的 `WALLET_REFUND_TRACKING_ENABLED=true`、`BATCH_UPDATE_ENABLED=false`，业务启用所需的 `WALLET_REFUND_NEW_ENABLED=true` 可在两个数据库选项均为 false 时准备。逐个核实实际 serving、回退槽和 writer 的镜像、环境、健康以及数据库选项，确认三者均识别建账开关。任何旧版仍会写账、旧式批量模式仍开或退款扩展尚未就绪时，停止启用。回退到忽略选项的版本之前，排尽该版本无法恢复的资金操作，将其进程的两个环境开关显式关闭，并复核实际容器环境。进入窗口前再次确认首启账本没有既有纳管账户、冻结和未完成退款；有存量时按恢复流程核对其处理进程与状态。
3. 先单独打开 `WalletRefundEnrollmentEnabled`。此后成功注册的主站用户在注册事务内建账，切换前已注册的账号继续作为历史账户。最终版本的同步 Relay 从进程启动起将主钱包预扣与请求收据一起提交，包括零额预扣和发送前追加。已有请求跨越建账时点后，继续按同一收据结算或释放。异步任务可能换进程完成；建账开启前按原业务记录跟踪。开放旧账户签名建账、邀请扣回或退款受理前，按下节核实旧进程排空、钱包收据及原业务记录。核实公私网 Invitations 协议和回退后，显式设置 `WalletRefundNewEnabled=true`。两项都从主库读取，缺行默认为关闭。日常暂停新受理使用 `WalletRefundNewEnabled=false`，保留建账和在途单恢复能力。
4. 在新账号、不同币种和多批次的验收夹具运行 PRD R02–R15，含邀请人只有自充、收款超时、过早重放与晚到消息。核对源端原入账、邀请准备、两方实际钱包冻结、出款回单及放弃额。先择低交易量账号验收后台，按数据库锁等待、Relay 延迟、未归类变动数与在途恢复结果扩大。
5. 旧账户的首次建账由财务独立核对。输入按 `top_up_id` 排列的完整历史充值清单，以及已证实的独立赠额 `gifts`，每笔注明原来源键、原始到账时间、核实到账额度、净消耗及证据，附原单、归属、消费、当时条款、近期排空证据以及过期时间，核对已验交易号、商户及环境。若建账前曾直接扣回邀请奖励，按字典序在 `legacy_reward_hold_ids` 包含每一笔已核销扣除的操作编号，金额计入各批次的净消耗。有在途预扣或邀请奖励冻结时先结清。管理员接口接收 `kind=opening` 与 `opening` 的完整证据。原始签名是标准 Base64 Ed25519，消息为 `wallet-refund-opening-v1\n` 的 UTF-8 字节紧接 `common.Marshal(WalletRefundOpening)` 的字节，序列化时签名字段为空并由 omitempty 忽略。服务只装载标准 Base64 验证公钥 `WALLET_REFUND_OPENING_PUBLIC_KEY`，财务私钥由出具核对文件的一方持有。无原交易、价格无从证明、无法分摊已用、独立赠送无法查明等无法对平时保存原因和资金，继续原账户业务。
6. 经授权发布和回退操作仍由对应正常发布手册执行。切换后记录即时、延迟健康和脱敏 Relay 窗口，保留正常业务验收、每笔退款的办理号、付款证据和回退就绪情况。

## 启用时核对仍会改动余额的业务

通过受控只读身份连接 PostgreSQL 主库，在只读会话中用 `psql -X -v ON_ERROR_STOP=1 -v cutover_epoch=实际启用秒 -f activation-audit.sql` 留下聚合快照。脚本只返回计数和固定队列分类。记录各 serving／writer 实际容器身份以及旧实例停止接收新请求的时点。开放退款前核实原进程的同步 Relay、长连接、预扣和批量写已完成，或旧进程已退出且其业务结算已核对。旧实例关闭 HTTP 服务后可能仍有异步退回预扣，须检查强制退出、结算／释放失败及对应资金对账。开放后，最终版活跃请求由退款事务按账户检查收据。[只读核对脚本](./activation-audit.sql)

在检查付款人、邀请人的实际资金事务内，仍可修改其主钱包的异步任务、歧义任务、图片、旧 Midjourney 和钱包来源的会员预扣会暂缓该笔退款。任务即使标为计费完成，仍可能处于 `UNKNOWN` 并收到迟到的上游结果。订阅及纯会员额度按独立资金来源判断。签名历史建账也检查同一组业务凭据。历史交易的退款条款、现金实付、赠额来源和已消耗分摊仍由财务逐账户出证。

逐项追踪待认领回单和未完成的发放队列，核对原渠道及订单归属。退款只占用确认时的原订单与批次，之后成功入账的充值保持可用。身份或归属不明的回单不可补入某个客户的退款。聚合计数用于定位待办；审批个案时以付款人、邀请人、原订单和事务内复核为准。

## 中断及回退

- **确认前故障。** 暂停新建单，按原办理号查询双方准备结果。确实未完成的准备按原来源释放，结果未知继续核验。恢复发放前先验证原操作和取消决议。
- **有在途出款。** 财务先查原渠道，记录已付／待查。已付部分继续按原冻结核销，确认未付的明细才可释放。保持能认识原办理号的 NewAPI 钱包、Invitations 和 outbox worker 运行，直到所有未决项已交接或结清。重放使用原 ID 与版本。
- **应用回退。** 先关闭新办理和旧版无法识别的写路径；保留能恢复在途单的运行版本。必须滚回不识别账本的版本时，先排尽资金操作并记录对账快照，之后的未归类写由捕获触发器标记，重新核证后再开退款。保留原表、触发器、签名验证资料和业务凭证。Invitations 侧在解除占用前先核实对应现金退款、逐奖励终态和已发事实。
- **数据库恢复。** 从两端备份优先恢复到隔离副本。按原渠道与原发放凭据重建两端时间差内的已付、冻结和放弃事实，再核对每批守恒、退款去重、未领取出款及待投递事件。数据库回退不会撤销渠道的真实付款。恢复真实写入须依独立灾备授权与实际恢复手册执行。
