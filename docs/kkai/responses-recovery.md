# Codex 断线恢复与验证

## 恢复条件

正常连接继续用 WebSocket 和父响应增量。能验证已完成回复时，优先在当前传输补结束帧。原请求使用父响应时，重建的完整历史必须匹配本连接预热或已结算的历史摘要，并核对原增量及选项。新摘要采用独立版本标记。新旧版本混用时，缺乏历史证明的增量回执可能无法跨版本恢复。

已完成的 Codex 回复在原有三十分钟防重记录有效期内可以立即恢复。`response.completed` 和 `response.done` 均须包含有效响应 ID、`completed` 状态和可验证的输出，并通过原有结算检查。单独的 `[DONE]` 不提供完成证明。客户端带回完整答案时，只补结束帧。若缺少最后一条文本，且之前的输出和输入都能核实，原进程还可以补发缓存的最终文本。两种情况均不再请求模型、不重发工具调用，也不刷新原记录的期限。

共享 Redis 只保留摘要和回执信息。进程内的最终文本缓存从两分钟改为最多三十分钟，仍限 512 条、每条最多 32 KiB。缓存被淘汰、进程重启或重试落到别的进程时，缺失的正文无法从摘要还原。内容有出入、输出中含工具调用或缺乏完成凭据时，不伪造完成。

普通断线或 1013 无法证明上游未收到请求。没有收到事件时保留既有单次 HTTP 接管规则。WebSocket 只收到一帧带有效 ID、`in_progress` 状态和显式空输出的 `response.created`，随后上游断线，也允许通过原有校验的完整 HTTP 请求接管一次。原模型可能已经开始计算，网关只能保证这次接管最多派发一次。收到后续帧、输出、用量或工具事件，以及客户端断开、超时、主动打断或取消，均不适用这条例外。接管方尚未派发就退出时，归还原凭据并保留首次中断的截止时间。

空创建帧的接管凭据增加 `created:` 标记，旧实例无法使用这类凭据。原始请求和接管请求仍须匹配。考虑到上游可能已执行未报出的搜索，仅在这次接管派发前移除可选的 `web_search` 和 `web_search_preview`，保留本地函数和自定义工具。强制搜索、嵌套搜索或不安全的工具无法接管。后续正常请求不沿用这次过滤。

HTTP 流在 `response.created` 后收到明确的临时 `server_error`，中间仅有零个或多个同 ID 的空 `response.in_progress`，且没有输出、用量、工具事件或策略拒绝时，允许匹配原请求的客户端重试一次。`response.failed` 还须核对响应 ID、失败状态和空输出。网关向客户端发送一次脱敏错误事件，原请求仍按失败收尾。单独的 `response.created` 后直接断流无法证明失败，不适用这条规则。

原请求、接管请求均检查入站内容与渠道处理后的出站内容。允许本地函数、自定义工具和只读搜索声明。当前工具结果批次、MCP、未知工具、后台执行及私有引用等不授予再次派发权。该限制不拦截首次正常请求，也不禁止取回已完成的纯文本回执。`interrupted-v2` 与旧版的中断凭据互不接管，混合版本下少数重试可能仍被拒绝。

Sub2API 仅在启用原生重连、已有未确认路由、持有者匹配原生绑定、新旧轮次可区分且新输入完整独立时，允许在准入内等待原持有者自然退出一次，最多 400 毫秒。须从存储读回相同版本和绑定，确认持有者为空，再按原流程原子占用并在写前复核。换主、记录变动、取消、超时、工具结果未核实均不接管。此路径只让独立的新一轮继续，不补做旧任务。父响应增量和主动打断不进入这段等待。

接管仍要求在中断后两分钟内到达。对不含本步工具结果的 Codex 流式 POST，检查时扣除本次从网关入口到开始防重检查的实测用时，最多扣除两分钟。未记录入口时刻时按原期限检查。网关收到请求后立即处理，无需等待到期。客户端重试间隔、上一次上传、等待旧请求结束的时间均不抵扣。

## 重连等待与可选的 426 兜底

仅在空创建帧断线且同一步完整 WS 重连已通过凭据核验时，网关在等待 HTTP 接管的 503 事件顶层带上 `headers.retry-after`，值为字符串 `"0"`。支持的客户端可跳过重试退避，仍按客户端自己的重试次数转到 HTTP。每次 WS 检查都不派发模型请求。该提示不需要 426，不改变普通 503、409 或健康连接。客户端仍可能报告重试，自动切到 HTTP 后，同一线程可能继续走 HTTP，无法保证下一轮有原生 WS 打断能力。

NewAPI 的环境变量 `KKAI_RESPONSES_FAST_FALLBACK` 默认关闭。设为 `true` 后，仅对使用共享 Redis 的实例启用。验证版本为 0.177.3 和 0.180.0-alpha.5.1。应在参与恢复的各实例使用相同版本和配置。没有 Redis 时仍可在单进程内防重和按原规则恢复。

1. 同一轮只观察到一个候选步骤，首次完整 WS 重连已通过输入核验，且命中等待 HTTP 接管的分支，才可准备提示。步骤含工具结果、连接已绑定活跃通道或资格不足十五秒时跳过。
2. 下一次通过鉴权的握手还须匹配租户、用户、令牌、会话、线程、轮次、客户端版本和客户端请求标识。Redis 原子核对步骤状态、凭据和有效期。提示至多保留十五秒，消费一次后返回禁止缓存的 426。握手不携带输入，也无权代替 POST 接管。
3. 完整 POST 仍要核验历史、输入、选项、无已交付输出及接管期限，再竞争一次执行权。已进入新步骤、状态已变或证据不足时不使用提示。

两个验证版本收到 426 后，同一线程后续请求可能持续走 HTTP，主动停止时旧上游可能继续收尾。关闭开关可阻止新的提示，无法把已经降级的线程强制切回 WS。正常续调、主动打断、工具次数或账务出现退化时应停用加速并按步骤复核。

## 首次 WS 503 后切换到 HTTP

这条路径和 `KKAI_RESPONSES_FAST_FALLBACK` 独立。首次符合条件的 WS 错误仍为 503。通过认证的下一次 WS 升级匹配时，网关最多返回一次 HTTP 426 和 `Cache-Control: no-store`。由兼容的 Codex 客户端重建上下文，重新发起流式 POST。网关不代发，不改变执行权和停止检查。已经转到 HTTP 的线程可能继续使用 HTTP。

### 配置与兼容性

- 默认 `observe`。仅在共享 Redis 写入匿名候选和验证结果，不因新策略发出 426。Root 可通过现有 `PUT /api/option/` 更新 `ResponsesFirst503Mode`。非空的 `KKAI_RESPONSES_FIRST_503` 环境变量优先。核对每个实例实际输出的 `first503_mode`，避免环境变量覆盖或同步延迟。无效值写入时拒绝，读取到无效配置时关闭。
- `signed` 仅启用 Sub2API 已签名确认本次未发送且已释放执行权的普通步骤，`tools` 仅启用这种未派发的工具结果。`regeneration` 仅在无法安全重复、前次中断未交付实质输出、当前回执仍匹配且在接管期内时启用。该路径仍保留执行限制。其余分支继续观察。两组合并可用 `signed+tools`、`signed+regeneration` 或 `tools+regeneration`，发出和消费提示时均须允许对应分支。`all` 启用这三组，`off` 停止新策略。既有的快速恢复开关单独管理。
- 客户端需提供唯一的 Originator、User-Agent 和 X-Client-Request-Id。完整匹配 Originator 加斜线，兼容名称含空格的宿主。当前仅验证了 0.177.3、0.180.0、0.180.0-alpha.5.1 三版 app-server。不能从旧日志的 `product_format` 推断实际版本。
- 用失败 create 帧的会话、线程和轮次核验再次握手。初次握手可缺当前轮次。禁止跨认证租户、用户、令牌、会话、线程、客户端或轮次。状态改变、并发占用、停止、部分输出、通用阻断回执、身份不明等情形不加速。候选最多保留 15 秒，按步骤 120 秒内最多登记一次。提示读取或比对失败时继续使用原有恢复逻辑。
- 关闭新策略无法撤回已发送的 426。出现错配、停止后再执行、重复工具调用或恢复率恶化时关闭新提示，保留已有执行和在途 POST。HTTP 供给不足仍可能导致失败。

### 核对真实流量

保持 `KKAI_RESPONSES_WS_SHADOW` 打开，按时间汇总所有实例的 `responses_ws_handshake`、`responses_first503`、`responses_step`、`responses_retry`，去重并保留故障前后足够的观察时间。仅在受控环境使用脱敏应用日志。以工具结果为例，分别对仅观察和真实启用的时间窗运行下列命令。

```sh
python3 -B scripts/kkai/responses_ws_shadow.py --require-first503 observe --kind tools < observe.log
python3 -B scripts/kkai/responses_ws_shadow.py --require-first503 live --kind tools < live.log
```

1. `first503.upgraded_clients` 按识别结果和握手轮次有效性计数。只包含成功升级，已返回 426 的 GET 不在其中。`recognition` 将同一次握手的旧解析结果与新判断交叉计数，含空格宿主可查 `product_format.mismatch.eligible`，原版本未列入的可查 `parsed.matched.unlisted.eligible`。旧字段 `allowed` 和 `not_dispatched.*.candidates` 只适用于原策略。
2. `first503.by_kind` 按步骤首次进入的分支去重。`affected` 包括签名未派发和等待 HTTP 重新生成的步骤。`consecutive_3`、`consecutive_5` 是这些分支的网关重试指标，不能当作客户端界面次数。`confirmed_in_3 / consecutive_3` 说明连续至少三次的步骤中，有多少在第二次拒绝前会匹配且该连接的首个实际 create 验证为同一步。`different_step` 需要排查串轮、预热和并行连接。
3. 按 `signed`、`tools`、`regeneration` 分开检查。观察时核实 `first_offered → would_switch → shadow_confirmed`。启用后核实 `switch → post_arrived → one_then_completed`。后者要求只有一次拒绝、同一步进入流式 POST 防重检查且服务端完成或写出已保存的终帧。POST 到达防重检查前就被拦截，需要另查入口日志。不要把无关的自然 HTTP 恢复算作命中。
4. 指定 `--require-first503` 和 `--kind` 时，缺少本分支有效样本、观察缺少连续失败的同连接验证、切换后未看到同一步 POST 或完成等情况返回非零。`evidence_present` 只确认出现有效样本。另按可比窗口复核覆盖率、首错率、两分钟恢复率、HTTP 容量、后续轮历史和真实客户端重连情况。未覆盖或存在错配时不扩大启用范围。

## 观察方式

- `responses_step` 记录原步骤或接管方的收尾，`responses_retry` 记录重试判定。按 `step` 对同一观察窗口的逻辑步骤去重。准备或消费提示、写出终帧都不能作为用户收到答案的证明。关注后续同一步的 `resuming_interrupted` 和 `completed`，另用客户端的回答次数、下一轮历史与账务核对。
- `responses_interrupt` 与 Sub2API 的 `ingress_ws_interrupt`、`ingress_ws_reconnect` 通过 `attempt` 关联已签名并协商控制能力的 WS 创建请求。`none` 不可关联。两端均计入预热，不计控制帧。字段仅用于诊断，不参与路由或授权。
- `body` 是进入防重检查的请求体大小区间。普通 `POST /v1/responses` 依次记录入口至开始读取、读取、模型解析及其前置处理、选路、请求校验及准备、防重、判定至首个有效上游输出的毫秒数。`total_output_ms` 从请求入口计时，`-1` 代表缺少测点。首个元数据事件和单独的完成帧不计入首个有效输出。此口径不变更计费和现有首字统计。
- 按 `age_s` 和 `receipt` 区分回执年龄与类别。HTTP 的 `output_written` 表示补发正文，`terminal_written` 表示补发结束帧。对照下一轮是否包含正确答案，分开统计两分钟内和超过两分钟的恢复。
- `unsafe_to_repeat` 表示重发安全校验未通过。Sub2API 的 `fresh_turn_released` 仅表示独立新一轮已见旧连接释放，`fresh_turn_unavailable` 表示未能确认释放。两者都须结合后续出站、完成及客户端状态判断。

### WS 未派发影子观测

NewAPI 的 `KKAI_RESPONSES_WS_SHADOW` 默认开启，设为 `false` 可关闭新连接的观测。它独立于默认关闭的 `KKAI_RESPONSES_FAST_FALLBACK`。观测只补日志，不读写 Redis、不申请或消费提示、不改变重试响应、计费或派发。这组旧观测统计的快速降级仍排除工具结果。首次 503 回退另看 `first503`。

将同一时间窗内各实例的原始应用日志按时间合并、去重，保留 `responses_ws_handshake` 和全部传输的 `responses_step`、`responses_retry`。在仓库根目录运行以下离线统计。脚本只读标准输入，输出聚合 JSON。

```sh
python3 -B scripts/kkai/responses_ws_shadow.py < responses.log
```

- `handshakes` 按成功升级的连接统计，重连也算一次。版本来自 User-Agent 首个产品，受限格式之外归为 `other`，缺失为 `missing`。`headers_ok` 要求 Originator 匹配、客户端请求标识唯一有效、轮次元数据与会话及线程头一致。`compatible` 还要求版本已列入允许列表。`handshake_gaps` 的失败项可重叠。客户端自报字段不能证明其实际行为。
- `handshake_classes` 把握手产品、版本和来源异常按固定类别分组。可选合并 Sub2 的 `ingress_ws_observe`、`ingress_ws_commit` 和 `ingress_ws_reconnect` 脱敏事件行。只用 WS 的 `attempt` 关联，`ws_join` 中未匹配数必须结合两端采集范围看。HTTP 没有该关联。只提供 NewAPI 日志时不计算跨服务命中率。
- `recovery.waits` 按步骤统计等待恢复和等待重新生成的 WS 尝试次数，遇到该步 HTTP 完成后重新计数。截断窗口只说明尚未见到完成。补发请另看 `retry` 的 `output_written`、`terminal_written` 和 `terminal_ready`。这些事件不计入未派发的候选估算。
- `recovery.rejected` 按传输和固定结构特征统计拒绝，`output` 为项数分桶和末项类别，`output_changed` 比较终帧处理前后的 output 原始 JSON，变化可能只涉及编码。`publish` 记录发布或释放是否成功，`read`、`receipt_match` 记录重试读到的类型和校验结果。
- `regenerating` 仅在同一步读到与已成功发布记录完全对应的摘要时才比较前态、历史和选项。只对至多 1 MiB 且不超过 2048 项的本次输入计算历史摘要，剔除回传的输出尾部并衔接已验证父历史。超限、缺父历史或缺任一记录都不能推断相等。大输入按 `input_size` 分桶。日志摘要只用于分析，不能授权恢复或重新生成。
- `dispatch` 和 `after_claim` 分开记录 WS 写出、收到 HTTP 响应、可能已发送及未发出。`settled_completion` 仅表示服务端成功终帧且结算确定。观察到重新生成获准不等于模型执行或发生二次收费。统计使用现有 `KKAI_RESPONSES_WS_SHADOW` 开关，日志不包含原始头、工具名、参数、结果、推理或未知字段名。
- `not_dispatched.all` 和 `not_dispatched.tools` 分别按全部未派发和本步含工具回传的 Codex WS 逻辑步骤统计。`steps` 按原有 `step` 去重，`attempts` 保留尝试数。`signed_attempts` 只统计 NewAPI 已验签且符合未发送条件的尝试，普通 1013 或本地失败不计。`first_signed` 按每步首次未派发统计。`retry_versions` 按每步第二次未派发的版本列出握手兼容数、轮次匹配数、候选数和仅版本未获验证的数量。若未派发尝试中混入无影子字段的日志，`candidate_pct` 显示为 `null`。
- `candidates / steps` 估计扩展方案可能省去第三次失败的比例。要求连续三次同一步验签未派发、无停止或断开、账务无异常且配置共享 Redis。首次允许有可信父历史的增量。第二次须在首轮收尾后重新握手，带回匹配的完整历史、选项和输入，收尾时两分钟窗口至少剩十五秒。第三次按实际升级时间距第二次收尾不足十五秒判断。后两次还要求新连接未绑定通道、握手和请求轮次匹配、客户端身份一致、版本已允许，中间没有同一轮次的其他握手。只有第三次也确认未派发才计入，以免将原本可以成功的 WS 算作收益。
- 工具回传要求完整历史里连续的本地函数或自定义工具调用与结果一一对应，最多 16 个。保持原始顺序核对历史，不相同的重建输入、已带回输出、缺少父历史、超过 1 MiB 或 2048 项的输入均不计。日志仅追加标志、时间和限定作用域的短摘要，不记录原始头、客户端标识、工具参数、调用 ID 或结果。
- `verdicts` 按每步首个不满足条件的原因分组。`unlisted_version` 单列仅版本未获验证的样本。`http_completed` 是同一步后续观察到 HTTP 服务端完成的数量，`candidate_http_completed` 是其中同时命中的数量。两者都不能证明客户端收到结果或会响应 426。缺日志、跨实例时钟偏差、窗口截断和旧版本混跑会影响估计。观测不验证 Redis 原子操作、真实切换和最终 POST 接管。

## 本机回归

- `controller/TestCodexResponsesDrainReconnect` 用本机 `codex app-server`、隔离目录、SQLite、miniredis 和环回上游。设置 `KKAI_TEST_CODEX_WS=1` 后以钱包和会员两种模式分别运行。`unsigned-1013-disabled` 和 `unsigned-1013-after-send` 使用相同的五次重试配置。核对台账、回答条数和下一轮完整历史。`disconnect-during-continuation` 核对故障前仍走父响应增量。`tools-after-fallback` 核对两次不同的工具调用、结果和后续提问。
- `controller/TestResponsesWebSocketInterrupt` 覆盖协商、回执、自然完成竞争和后续增量。`TestResponsesWebSocketStopThenDisconnect` 覆盖打断或取消后断线，重试不得再次派发。
- `relay/TestResponsesRecovery` 前缀下的用例验证重建历史、并发提示、接管归还、慢 POST 和延时回执。仅把握手 426 次数或 409 数量作为诊断信号，验收同时核对有效输出、收尾和下一轮。
- `http-only-late-terminal` 和 `http-only-late-missing-answer` 分别模拟结束帧丢失和正文也丢失。`slow-post-after-1013` 和 `slow-post-after-426` 使用模拟时钟验证第 80 秒到达、第 145 秒开始校验的请求。`http-failed-after-created` 和 `http-error-after-created` 验证两种明确的前置失败。实际上传时间和线上恢复率需另行观测。
- `http-only-done-*` 和 `http-*-after-progress` 在关闭 426 提示的条件下验证 `response.done` 和空进度后的两种失败。`disconnect-after-created*` 在关闭 426 时核对普通提问、恢复后两次不同的本地工具调用、正常增量续调中断线，逐轮核对线程、轮次、最终答案、工具 ID、派发次数和客户端重试通知。`TestResponsesRecoveryCreatedDisconnect` 覆盖工具、已有输出、用量、异常创建帧及二次接管拦截。
- Sub2API 的 `TestWSReconnectFreshTurnHandoff` 覆盖旧持有者释放、竞争占用和各类拒绝条件。`TestWSReconnectInterruptedTurn` 核对打断与后续增量，`TestWSReconnectRouteSelectionAndDelivery` 核对绑定、路由与实际发送。
