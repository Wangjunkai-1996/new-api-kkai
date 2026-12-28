# 01 · 检测、分组保障与事件证据

**交付边界**　检测侧输出经版本固定、可复核的分组保障时段。账户是否实扣、退多少由账务模块核对。NewAPI 不调整渠道、权重或上游账号，沿用 Sub2API 的上游处理。以下路径相对应用仓库根目录。第一节列出当前工作树，其余涉及新增表、接口字段和函数的内容均为开发方案。

## 1. 从现有实现接入

| 当前入口 | 已有行为 | 本次需要补足 |
| --- | --- | --- |
| `router/api-router.go`、`model/kkai_group_candy.go` | Root 通过 `GET /api/option/group_candy_models` 读取候选。全局选项 `GroupCandyModels` 为分组键到抽测型号的映射。`validCandyTarget` 排除自动、自定义虚拟组，要求存在倍率并符合 GPT 抽测命名规则。 | 保留检测开关，返还资格单独持久化。`model/custom_group.go` 的 `ConfiguredGroupModels` 会包含临时禁用的渠道，目录存在不能证明探测可用。抽测正则也不能直接用作消费型号归属。 |
| `controller/system_task_handlers.go`、`service/system_task.go` | `RegisterScheduledSystemTasks` 注册 `groupCandyHandler`。`runSystemTaskScheduler` 对 `group_candy` 从上轮任务的 `CreatedAt` 起算 5 分钟，已有活动任务就跳过。任务锁 60 秒，心跳间隔 20 秒。 | 复用原调度，保留跨实例租约。五分钟是调度目标，轮次并非在整五分钟精确完成。不得用轮次创建时间计算保障。 |
| `controller/kkai_group_candy.go` | `Run` 最多并行 8 组，`checkGroupCandy` 单组超时 60 秒。每组返回时设置秒级 `CheckedAt`，最终收集成一个 map。上下文取消可能丢掉已完成结果。 | 每组单独存完成证据，避免一组超时拖掉其他组的资格。继续输出原任务摘要。 |
| `controller/channel-test.go` | `runChannelDiagnostic` 走 Responses，检查最终请求不带工具。诊断写入名为 `GPT candy check` 的消费日志，设置 `SkipQuotaData`。 | 仅独立抽测形成证据。诊断日志的名义额度不进入用户返还，普通请求失败、手动渠道测试和真实对话均不能触发事件。 |
| `model/kkai_group_candy.go`、`service/kkai_group_candy.go` | `RecentGroupCandyResults` 取最近 60 个成功任务。`recentCandyRounds` 缓存 15 秒。`groupCandyChecks` 按当前配置过滤并重判有原文的旧记录。任务可经 `DeleteFinishedSystemTasks` 清理。 | 这套历史仅供兼容展示，不能用于日结、补退或重算历史资格。 |

## 2. 固定判题语义

保留 `gradeCandyResponse` 的 JSON 与 SSE 完成校验。只接受完整 `completed` 响应中的 assistant 消息 `output_text`。流式只在确有成功完成事件且最终 `Output == nil` 时沿用现有文本增量兜底。显式空列表、仅推理输出、拒答、流错误、完成后追加增量、超时或中断均为 `failed`。不要把工具内容、推理过程或报错中的数字送进判题。

当前工作树 `service.ClassifyCandyAnswer` 已有**未提交**的独立数字 21 优先修正。开发时核实它及关联回归用例都进入交付版本，避免仅依赖 HEAD。建议固定为首个判定版本，按现有正则 `[-−]?[0-9]+(?:\.[0-9]+)?` 提取数字串并依序执行。

1. 无数字返回 `failed`。仅对完整有效文本继续。
2. 任一数字串等于 `21` 返回 `passed`。例如「正确答案是 21，并非 29」正常。`021`、`121`、`210`、`-21`、`−21`、`21.5` 均不匹配。
3. 其余只看末个数字串，等于 `29` 返回 `degraded`，否则为 `suspected`。故「23，最终 29」为红，「29 或 22」为橙。

在判题前保留独立抽测的完整最终文本供受控归档，无数字时不改变现有公开失败响应的空回答语义。拒答、缺失、无完整终态只记录失败枚举。不要存整包 SSE、密钥、用户内容、推理过程或上游错误正文。题目或解析规则变化须生成新版本，既有凭证按归档结果显示。

## 3. 数据模型与分组身份

主库采用以下逻辑字段，毫秒时间均为 UTC 的有符号 64 位整数，旧 `checked_at`、`ts` 继续返回秒。拟在 `model/quality_detection.go` 管理事务，在 `service/quality_detection.go` 放纯状态转移。DDL 走仓库迁移契约，禁止运行时临时建表。

| 表 | 最小数据与约束 |
| --- | --- |
| `quality_policies` | 每个分组有一条当前记录和只追加的历史版本。当前记录用固定版本槽 0，另存实际 `policy_version`，历史槽使用正版本号。唯一键 `(tenant_id,group_uid,version_slot)`、`(tenant_id,group_key,version_slot)`。保存抽测模型、判题版本、`mode`、生效时间、操作者、变更原因。仅当前槽维护事件指针、最新处理轮次、证据状态和乐观锁修订号。变更时同一事务写入新历史槽并更新当前槽。 |
| `quality_probes` | `probe_id`、租户、组、来源 `task_id` 与原任务数值 ID、发起时配置版本、抽测模型、题目版本、判定版本、计划与完成时刻 `checked_at_ms`、执行状态、四态结果、原始最终回答、失败原因、适用版本。唯一键 `(tenant_id,group_uid,task_id)`，判定版本随证据冻结，换版不能生成第二笔事实。索引 `(tenant_id,group_uid,checked_at_ms,probe_id)`。 |
| `quality_events` | `event_id`、租户、组、起始版本、首红及首绿的 `probe_id`、`start_at_ms`、可空 `end_at_ms`、修订号与证据状态。按租户、组和首红探测唯一。每组至多一个开放事件，使用同一事务内的当前槽指针和条件更新保障。按 `(tenant_id,group_uid,start_at_ms)` 检索，结束时刻必须晚于开始。 |

分组配置使用真实路由键，显示名、页面位置、渠道 ID 都不能当身份。遵循 `model/membership_compatibility.go` 的 `syncMembershipGroupKeysTx` 语义，同一键恢复原身份，另一个同名显示组使用不同键。首次登记生成稳定 `group_uid`，与租户和原始键一一对应，停用后保留映射。不要依赖可选的会员表。写入时精确比对分组键，数据库排序规则导致大小写冲突时拒绝歧义绑定。删除再恢复必须重新开启保障，不恢复旧的启用状态。

现有抽测配置为全局主站配置。使用服务端识别的 `model.PlatformTenantID`，不能把主站证据复制到同名分站组。分站或代理账务尚未能完整核对的范围禁止开启和展示保障。Auto 和自定义组仅在实际路由落到已保障物理组时获得相应资格。

## 4. 配置变更与事件状态机

检测是否配置由原选项表达。返还模式仅有 `off`、`covered`、`closing`。试算在独立试算上下文重放探测证据，不修改正式事件指针，也不因正式启用而把试算时段变为真实资格。

| 当前状态 | 输入 | 原子结果 |
| --- | --- | --- |
| 无记录或 `off` | 任何样本 | 有检测就保留样本，不开正式事件。已有检测组升级后默认仅检测。 |
| `off` | 明确开启 | 核实抽测目标、实扣覆盖、试算结果及日结能力后写 `covered`，记生效时间。只接受启用后发起、适用该版本的抽测，不追溯旧红点。 |
| `covered` 无开放事件 | 首次 `degraded` | 立即创建事件，起点取该组检测完成时刻。无须复测。其他结果不开事件。 |
| `covered` 有事件或 `closing` | 红、橙或灰 | 原事件持续，保留各轮证据，不挪动起点。 |
| `covered` | 管理员关闭 | 无事件则直接 `off`，有事件则写 `closing` 并保持原抽测。已确认资格保留。 |
| 有开放事件 | 首次 `passed` | 以本轮完成时刻作为排他终点，清空事件指针。`closing` 同事务转 `off`，其余仍为 `covered`。旧事件关联起始版本，不因关闭丢失。 |

**所有写入口共用同一校验。** `model/option.go` 的 `UpdateOption` 对 `GroupCandyModels` 存在单写路径，`GroupRatio` 走 `UpdateOptionsBulk`。改造为事务内校验合并后的目标快照，保留会员键同步。批量更新、换模型、组删除、虚拟组定义变化都要检查受影响的当前槽。保障有效时不能绕过关闭流程停测、删除组或换掉抽测目标。需要变更时先关闭并在事件恢复后再操作。物理配置异常消失则标记缺口并告警，不能据此当作恢复。

按固定顺序锁定相关选项及当前槽，批量操作按租户和组排序，要求调用方提供预期版本。若存在尚未归档的在途探测，配置写入返回可重试冲突，不能让抢先提交的关闭操作吞掉已完成首红。遗留失租探测先转缺口核对。提交后再调用现有同步机制刷新选项，内存旧值只能用于发现候选，不能决定保障生效。关闭请求重复提交不重复加版本。

## 5. 写入与故障恢复

1. 在 `groupCandyHandler.Run` 发起每组诊断前，短事务校验最新配置，按任务和组登记待完成探测。相同任务已完成则返回归档结果，正在执行则不重复调用。沿用 8 路并发，不在外部请求期间持有数据库锁。
2. 每组返回时立即捕获 `checked_at_ms`，不等待其他组。在主库短事务中验证 `SystemTask` 仍为 running、任务和持有者匹配、同类型 `SystemTaskLock` 未过期，遵循 `model/system_task.go` 的 `FinishSystemTask` 条件。租约字段单位为秒。只允许同一待完成记录转终态一次，单组终态、事件、指针和修订号同事务提交。数据库失败须上报，不能把写失败标成正常检测或成功空轮。
3. 使用 `model/locking.go` 的 `lockForUpdate(tx)`，所有读写使用调用方事务。SQLite 依赖条件更新、唯一键和受限重试，校验修订号与受影响行数。重复提交相同样本无副作用，冲突样本留痕转复核。JSON 通过 `common` 封装。
4. 整轮仍调用 `finishSystemTaskHandler`。整轮失败不能撤销已提交的单组事实。失租或任务被取消后拒绝旧执行者迟到写入，扫描待完成记录及未生成轮次，按组识别缺口。新一轮重新抽测只能产生当前时刻证据，不能补造过去的绿点。任务摘要失败可从归档查询，无需重复调用上游。
5. 同组按完成时刻排序，同毫秒用来源任务数值 ID 再按探测 ID 排序，时间倒退、同毫秒冲突判定、跨版本歧义均转复核。迟到证据从受影响的前一个已确认边界开始按冻结版本重放到下一稳定边界。生成修订与差额记录，历史已入账凭证不可覆盖或自动扣回。

## 6. 缺口、日结与页面

`evidence_state` 与返还模式分离。正常为 `ok`，预期轮次缺失或进度滞后标 `gap`，长时间缺失、乱序冲突或证据不全标 `review`。延迟判别阈值应可配置并记录版本，按实际任务创建、排队和完成情况计算，不能把 5 分钟整当作恢复或缺失证据。单次明确记录的橙灰仍按状态机处理，不能把每个灰点都当作缺轮停付。持续失败达到中断条件时只复核不确定区段。

用 [日结与复核](05-settlement.md)中的 `quality_reviews` 维护可追踪的争议区间，记录起止、原因、关联探测、审核人、结论及修订号，允许同一事件有多个不连续缺口。缺轮从最早无法确认的应检边界起保留，后续有效样本恢复连续证据，不能直接核销历史缺口。日结先取事件与北京时间自然日的交集，再剔除争议区段。未结束事件只结连续已确认部分，跨午夜且次日有连续证据时可结至零点。未闭合缺口不能用当前时间填满。复核后补扫原消费日，仅补余额差额。

用 `quality_charges` 的同租户、同 `group_uid` 和 `sent_at_ms >= start_at_ms && sent_at_ms < end_at_ms` 判定区间，未闭合时使用本次已确认截止界限。输出事件 ID、起始规则版本、证据修订号和可结区段。入账前按修订号确认区段仍有效，冲突只重算受影响部分。账务侧再校验 GPT 归属及最终实扣。

`router/kkai_routes.go` 的 `GET /api/status/groups` 由 `controller.GetKKAIGroupStatus` 组装可见组，`service.GetKKAIGroupStatuses` 将普通请求和 `candy_check` 分开。保留两排、秒级字段与可见组过滤，增量提供 `groups[].quality.mode` 和 `evidence_state`。正式检测点优先从归档读冻结判定，旧点只能兼容展示，同一任务去重，按当前抽测型号、可见物理组最多展示 60 点。历史凭证从归档按本人权限查。不得向共享 15 秒缓存加入个人账单，保障读取失败时显示暂不可用，不把查询失败伪装为正常。

## 7. 定向验证

现有测试可作为改造前后对照。在应用根目录按变更范围运行，下列命令不覆盖拟新增的场景。

```sh
go test -timeout 90s ./controller ./service ./router -run '^(TestGroupCandyOnlyGradesCompletedAnswers|TestGroupCandyFinalAnswer|TestGroupCandyInstructionsByEndpoint|TestGroupCandyScheduledCheck|TestClassifyCandyAnswer|TestGroupCandyRecentHistoryForVisibleGroups|TestGroupCandyScheduleDoesNotDriftWithInferenceTime|TestGroupCandyCatalogRequiresRoot)$'
```

新增测试用注入时钟和固定 Responses 样本，分别覆盖纯转移、主库事务与真实路由。断言如下。

- 10:05 红、10:07 申请关闭、10:10 橙、10:15 绿、10:20 红，只产生一个 `[10:05,10:15)` 事件，恢复后为 `off`。10:14:59.999 算，10:15:00.000 不算。
- 同轮 A 已提交，B 超时后失租，A 仍可查，B 迟到写入被拒绝，重复执行不重复开事件。旧任务清理、切换当前规则后凭证不变。
- 23:55 红、00:00 橙、00:05 灰、00:10 绿，无缺轮时按 5 分钟和 10 分钟拆日。改成真正缺轮后仅争议区段延后，复核重跑无重复入账。
- 并发关闭和首红、批量删组和单写停测、同键恢复及同名异键、跨租户同名、切换抽测型号、只检测组及自动组分别验证权限、身份与历史隔离。SQLite、MySQL 和 PostgreSQL 分别覆盖乐观冲突与唯一约束。
