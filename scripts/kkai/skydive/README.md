# Skydive 媒体进程和内部租约

用户端使用普通 KKAI Key。NewAPI 负责核价、钱包预留、计时及查账。只有 NewAPI 将服务凭据发往配置的 Sub2API HTTPS 租约入口。客户端无权指定媒体对端、上游账号或账单时长。此功能默认关闭。

## 运行条件

- 先完成独立 skydive-v1 迁移。配置恢复或用户分组后，启动会核验表与回执。启用前确认 writer 已运行带领导租约的恢复任务，结清会话前保留该任务与用户分组。
- 桌面端只使用普通 KKAI Key。NewAPI 通过 `KKAI_SKYDIVE_GROUP` 指定固定分组，通过 `KKAI_SKYDIVE_TOKEN_ID` 指定唯一限额令牌的正十进制 ID，禁止跨组重试。没有 `KKAI_SKYDIVE_ADMISSION_UNTIL` 时，令牌须有到期时间且仅允许 skydive。限时模式接受原有的限额普通 Key，截止时间是未来 24 小时内的十位 Unix 秒。原模型限制已启用时须包含 skydive。用户、平台租户、令牌、组、IP、余额和有效期在预留事务内重新检查。截止时间只禁止新单，已有会话仍受原期限限制。
- 受管生产环境只在 serving 挂载 `NEWAPI_SKYDIVE_SERVICE_KEY_FILE=/run/secrets/skydive_service_key`，权限 0400。租约地址固定为受管 Sub2API HTTPS 入口。内部服务 Key 与桌面测试 Key 分离，禁止随客户端、参数、镜像或子进程分发。`KKAI_SKYDIVE_SERVICE_KEY` 仅兼容未设置节点角色的本地测试程序。生产候选槽连接生产写库，在真实业务验证授权和技术门禁满足后才能使用。
- `KKAI_SKYDIVE_QUOTA_PER_MINUTE` 按已核定的每分钟整数额度配置。正式费率须独立批准。禁止批量额度更新。消费日志须启用并配置日志库。中途关闭消费日志时，已扣额度的订单保留待补写标记。恢复后按原单补记一次，核对实际消费记录和标记清除情况。
- Sub2API 文本角色固定内部服务 Key ID（`KKAI_SKYDIVE_INTERNAL_KEY_ID`）与独占组 ID（`KKAI_SKYDIVE_GROUP_ID`）。内部服务用户须获专组访问权。使用活跃的 OpenAI standard 独占组，开启 AllowLive、仅允许 skydive 模型、无模型路由、利润控制或回退组。上游使用获准的 Plus 或 Team 订阅主账号，保留原分组优先级、并发、出口和额度策略。固定账号时，`KKAI_SKYDIVE_ACCOUNT_ID` 为指定非影子账号的正整数 ID，须明确设置布尔值 `skydive_enabled=true`。组内调度须先核验控制器的 `text-skydive-auto` 能力和现役文本版本，再显式设置 `KKAI_SKYDIVE_ACCOUNT_ID=auto`。专组须强制 OAuth 与隐私设置，且至少有一个合格订阅成员。组内调度允许省略 `skydive_enabled`，明确禁用或值不合法的账号、影子账号和合成测试账号均不可用。服务端在发起信令前复核当前成员关系，每次租约只使用一个账号，遇上游限流不重发。NewAPI 的 `KKAI_SKYDIVE_GROUP` 仍须是用户侧的固定分组。
- 仅在明确选用[受管媒体构建](../../../build/kkai-image/skydive/README.md)时包含 Python 3.12、SDK 和编解码器。镜像设置 `KKAI_SKYDIVE_PYTHON=/usr/local/bin/python3.12`、`KKAI_SKYDIVE_WORKER=/opt/kkai/skydive/realtime.py`。运行 `python -IBu realtime.py --check` 仅输出 `lease-v1` 表示本机媒体自检通过。子进程只接收固定环境及窗口类型开关，使用只读的 `HOME=/var/empty`。
- loop_worker.py、exit_worker.py 与 peer.py 仅用于本机模拟，绝不装入生产运行环境。生产应验证 WebSocket 升级、租约响应不缓冲、媒体出口及会话到期关闭。客户端语音为输入，回复由本机朗读。

## 语音传输与动作回执

- 客户端在报价响应中收到唯一的 `X-KKAI-Skydive-Audio: opus-mono-20ms` 时，可选用 `{"opus":"..."}` 逐帧传输。每帧为一个标准 Base64 编码的单声道 20 毫秒 Opus 包，解码后为 48 kHz 的 960 个有符号 16 位样本。旧版 `pcm` 保持可用。切换到新语音流前用 `mute` 清空缓冲和解码器。
- 报价成功且收到唯一的 `X-KKAI-Skydive-Reports: submission-v1` 时，客户端可为动作结果加 `"report":true`。该能力与音频格式独立。未声明或内容不匹配时，新客户端按旧格式返回结果，不等待提交回执。成功结果交给 SDK 后，媒体进程回送带同一数字 `id` 的 `received`。无编号的文本回执和其他编号不能替代本次确认。该事件只证明本地 SDK 已接受提交，远端是否收到仍需独立证据。正常结束可在会话期限内短暂等待确认，超时、停用或断线时不得重新提交。
- 网关同时至多向媒体进程写入一条消息。只有成功交付的图片才按网关原始接收时间刷新活动时间。排队、阻塞和清理不延长计费期限。`skydive.media` 只记录订单引用、终止类型、相对耗时和计数，不记录媒体、指令或心跳内容。

## Windows 练习表

普通 Windows 会话沿用 `X-KKAI-Client: windows-form-v1`。Windows 从 0.9.0 起仅在当前客户端启动的独立练习表且允许操作时声明 `windows-workshop-v1`。媒体进程只在控制模式下允许模型提出一次填写两个字段后本机预览。服务端仍按普通 Key 鉴权，字段、所属进程、按钮身份、确认和回读由客户端复核。该声明不能用于授权或指定账号。先更新服务端再使用新练习表模式，旧服务端会拒绝未知声明。普通窗口与旧客户端保留原行为。

## 结算

报价和连接前的内部探测都须返回 204 和唯一的 `X-KKAI-Skydive: lease-v2`。探测不占槽，不发送媒体。旧版租约服务会在预留前被拒绝。确认冷却时返回 429，有可信的正整数等待秒数时返回 Retry-After。账号已被调度排除且无法单独确认冷却原因时返回 503。不要自动重连。若预留后信令失败，应凭原单查询全退结果。WebSocket 升级之后不再返回 HTTP 状态码。

租约请求顶层携带 `order_id`，上游只收 offer。核对 NewAPI 的 `skydive.lease`、`skydive.settled` 和 Sub2API 的 `skydive.lease.closed`。以 `order_ref` 关联同一订单，同时匹配 `lease_ref` 和 `provider_session_ref`。订单与上游会话的引用取对应原始 ID 文本的 SHA-256 前 16 字节，转为小写十六进制。租约时间含握手。供应方未回报用量时保留 `provider_usage=unreported`，不能记为零成本。需独立核对两类并发占用和余额变化。缺任一回执、重复结算、日志待恢复或引用不符均须复核。

服务端在握手期限内成功写出 ready 后开始计费。写入失败或超时不计费。写出完成无法证明客户端已经收到消息。就绪后按服务时长计费，单场最长 60 秒。未就绪结束全退，已开始按总毫秒向上取整至秒并按报价结算。进程意外退出时依据服务端已保存的进度回收预留，未保存区间可能少计。通过同一 Key 查询已结回执。查不到记录时不得当作免费，也不得自动重开付费连接。

## 0.9.1 待查单恢复

- 在预留前明确拒绝报价变更或就绪检查失败的连接时，若按当前用户、令牌、单号在主库查无订单，409、429 或 503 响应带单个 `X-KKAI-Unreserved`，值为请求单号。已有记录、查询失败及预留结果不明时省略。为兼容旧版客户端，已有单或查库失败时将探测返回的 429 转为 503。
- 查询回执时，客户端可用 `X-KKAI-Receipt-Created` 发送该条本地记录的 Unix 秒。只在该时间已过 180 秒、鉴权范围内主库确认无单时，才在 404 返回相同的未预留标志。查询失败返回 503。创建时间不参与计费或鉴权。
- 客户端必须核对状态码、标志的唯一性和单号，查单时还要独立核对本地记录年龄。普通 404、409、503 或连接中断均不代表未预留。保留原有已结订单的金额复核。客户端可与未提供新响应头的服务端并存，此时无法自动确认旧空单。
