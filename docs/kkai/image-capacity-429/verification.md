# 测试、观测与交付

适用于基于图服 `f00ad6708051`、Sub2API `ad07bede6`、NewAPI `8c646a43b` 的本地改动。下表给出验收口径，实际执行的命令及其结果记录在后文。

## 可执行的验收场景

QA 复用本地假 SSE、轮询 GET、伪时钟、临时账号存储及 Go 的测试上游。分别计数客户端请求、图服准入尝试、真正的生成提交、结果查询、租约释放和资金流水。同一客户端请求可以产生多次准入尝试。用量或 HTTP 事件的数量不能直接当作提交次数。

| 责任方与阶段 | 输入与动作 | 必须观察到的结果 |
| --- | --- | --- |
| 图服，轮询 | 在图片工具结构化参数中原样回显含 `policy` 的提示词，后续轮询得到本次图片。分别测试普通生成、携参考图编辑、明确拒绝及超时。 | 每笔只提交一次。GET 使用同一会话及原截止时间，排除输入图，交付本次生成结果。上游拒绝或工具错误仍按原审核路径结束。 |
| 图服，已提交但不确定 | 分别模拟提交后的空数组、仅普通 message、截断、超时、worker 受信号退出。worker 已退出时发第二笔请求。 | 账务记录有扣额证据记 used，证据不足记 unknown。前一租约有效期间同账号不能被新任务领取，有其他独立可用账号时可承接新任务。重启后本地状态维持，租约到时可重新竞争。 |
| 图服，确认终态 | 从脱敏真实样本构造匹配本次任务的明确终止，对照缺字段、其他任务、仍有子任务、只有文本或仅有 SSE 结束。加入已有输出或部分结果的场景。 | 仅有可信终态时提前释放当前租约，下一单可领取。已提交的任务继续按独立证据记 used/unknown，有可交付结果时先处理实际结果。负例沿有界轮询及保守路径。缺可靠样本时记录本项待验证。 |
| 图服，并发与恢复 | 重复 finish、撤销、旧 worker 延迟返回、租约到期后被新 worker 占用、完成持久化时失败并接管。 | 最多一条用量终结记录，旧回调不能清除新租约或覆盖其结果，存储失败可恢复。未提交且确定未发生扣额的失败独立记 unused。保留别名去重与同账号排他。 |
| 图服，容量及脱敏 | 单独触发 worker 上限、账号因未知租约被占、其他账号不可用、显式超分并发冲突、编辑上传校验繁忙。放入假密钥、假提示词与假账号身份。 | 内部能分辨实际命中的条件。仅在执行过的筛选阶段记录相应计数，采样不到的值保持缺失。公共 429 仍可被旧网关验证。用户响应与新增日志都无敏感内容或内部租约标识。 |
| Sub2API，重试 | 可信图服准入 429，`Retry-After: 10`，同入口允许重试，第二次成功或再次 429。对照禁用重试、预算不足、客户端取消、请求已写出、响应头非法或过长。 | 按[Sub2API 等待规则](sub2api.md)执行。允许补试时，同入口最多一次且不早于Retry-After 指定的时间。取消后零新增调用。相似的普通供应商响应不能触发新增的私有图服补试。已派发且结果未知或响应截断时，原图服请求无额外生成调用。 |
| 图服、两层网关，兼容 | 以新图服＋旧 Sub2API 和新 Sub2API＋旧图服穿过真实编解码。覆盖关键字段重复、额外未约定字段、部分输出、HTTP 200 保活后的错误、其他供应商返回相似文本。 | 既有私有准入响应仍通过证明验证。只有完整、来自可信端且全部尝试有证据时才可生成整单拒绝标记。HTTP 头已提交走已有保活契约。单次未知后出现 429 不能洗去前次未知。 |
| NewAPI，同步与工作室 | 同步生成/编辑验证 HTTP 头与码、普通上游同名错误、已写出情况。工作室分别输入可信整单拒绝、裸 429、部分结果和陈旧 worker 结算。 | 公网延迟提示仅按已实现的信任范围传递。工作室零交付且获可信证明时原路退预扣一次。部分结果按实际交付结算，未知保留核对，账图矛盾沿既有恢复处理。刷新、接管、旧回调均不能再次派发同一任务。 |

代码评审同时核查图服正常生成/编辑入口、原有审核和账号资格约束、跨进程提交标记与持久化租约、保活写出后的重放门禁。图服 `AGENTS.md` 规定的 VERBATIM 文件通过本地适配层扩展。新增回归要让本地 hook 真实命中协议路径，防止 vendor 更新后悄然失效。Go 用例使用项目现有 require/assert 与可控制的测试上游。涉及等待的用例注入时钟或等待行为，直接断言时间预算与调用次数。

## 本地实施与定向验证

三仓在现有工作树使用模拟上游完成定向回归。图服工作树还包含此前的请求追踪等未提交改动，新容量事件沿用其中的 UUID 校验。下列命令均通过。全量套件、不同版本容器混部、生产发布及真实付费生图未执行。四笔历史任务缺少绑定本次生成的可信终态，新实现继续让结果未知的租约按原时限到期。

**新旧协议兼容**　本地隔离账号目录放入四个额度为正、租约有效的合成账号。分别调用基线和当前图服的 FastAPI 生成及编辑路由，四次均在派发前返回 429 和 10 秒提示，worker 启动次数为零。新诊断显示四个 worker 全部空闲，四个候选账号均被旧生成租约占用，可用数为零。按路由比对新旧响应正文逐字节相同。把这些原始响应交给基线和当前 Sub2API 的实际解析器，四种版本组合共八项通过。此次命令为 `bash /tmp/kkai-wire-compat.2araYn/rerun.sh`。脚本与夹具位于临时目录，使用文首的 Git 基线、图服 TestClient 和 Go 的 `-overlay`。

**图服**　在仓库根目录执行。前四组分别为 124、44、50、2 项通过。收紧工具消息状态判断后单独复验 6 项通过。部分用例报告既有 Starlette 弃用提示。

```sh
uv run --frozen pytest -q tests/test_http_admission_diagnostics.py tests/test_http_capacity.py tests/test_http_dispatch.py tests/test_http_api.py tests/test_http_edits.py
.venv/bin/pytest -q --tb=short tests/test_http_image_poll.py tests/test_http_web_models.py tests/test_http_rejected_stream.py tests/test_http_web_gif_stream.py
.venv/bin/pytest -q --tb=short tests/test_http_managed.py tests/test_http_managed_usage.py tests/test_http_dispatch_failures.py
.venv/bin/pytest -q --tb=short tests/test_vendor_contract.py
.venv/bin/pytest -q --tb=short tests/test_http_image_poll.py
```

**Sub2API**　在 `backend/` 执行。模拟时钟验证按 10 秒提示等待、预算不足、零秒、取消和别名。槽位等待失败保留先前已证实的 429；切换后实际收到的 502 带整单停止信号，其响应中没有旧等待值或拒绝证明。

```sh
go test -tags=unit ./internal/handler -run '^Test(OpenAIGatewayHandlerImages_WebImage(AdmissionRetrySlotExhausted|AdmissionRetry|ReplayBoundary|AdmissionAfterKeepalive)|OpenAI429ImagesWaitPlanPreservesRecoveryAttempt|SameAccountRetryDelayFor|SameAccountRetryAllowedRequiresCountAndDeadlineBudget)$' -count=1 -timeout=60s
go test -tags=unit ./internal/handler -run '^TestOpenAIGatewayHandlerImages_(RateLimitProofAcrossDispatches|FailureMarkerAfterCommittedJSONWhitespace)$' -count=1 -timeout=60s
go test -tags=unit ./internal/service -run '^Test(ForwardOpenAIImagesAPIKey_(FailureContract|IncompleteFailureBodyCannotReplay)|OpenAIImagesKeepaliveForwardsConfirmedRateLimit)$' -count=1 -timeout=60s
```

**NewAPI**　在仓库根目录执行。普通 API 和同步工作室的生成及 multipart 编辑均验证最外层 HTTP 响应。在受信网关读完 POST 后于响应头前断开，以及写出 200 保活后截断两种情形中，外层重试预算设为 2，四条入口均由每笔派发 3 次降为 1 次。另验证带幂等头的复用连接、建连失败后的安全切换、整单证明、原资金来源、任务幂等、部分交付与会员模式。冲突的错误类型与错误码无法取得等待提示或立即退款。

```sh
KKAI_MEMBERSHIP_ENABLED=false go test ./service -run '^Test(SyncImageGatewayRetryAfter|UpstreamPoolRetryAfter|ImageStudioRateLimitProofRequiresMatchingGatewayResponse|ImageRateLimitRefundUsesOriginalFundingAtomically|ImageAsyncUnknownErrorClassificationPreservesBillingAndFence)$' -count=1
KKAI_MEMBERSHIP_ENABLED=false go test ./service -run '^Test(SyncImageGatewayRetryAfter|ImageStudioRateLimitProofRequiresMatchingGatewayResponse)$' -count=1 -timeout=60s
KKAI_MEMBERSHIP_ENABLED=false go test ./service -run '^Test(ImageAsyncMalformedResponseOmitsBodyFromSystemLog|RelayErrorHandler.*|SyncImageGatewayRetryAfter|UpstreamPoolRetryAfter)$' -count=1 -timeout=60s
KKAI_MEMBERSHIP_ENABLED=false go test ./controller -run '^Test(TrustedImageAdmissionRetryAfterReachesCaller|ShouldRetryKeepsImageStudioChannelFailoverEnabled|ImageAsyncWorkerPolicyRejectionRefundsWithoutResubmitting|ImageStudioIdempotentReplayStatusContract|ImageStudioSubmissionFailureRefundsAndReplaysWithoutCallingProviderAgain)$' -count=1
KKAI_MEMBERSHIP_ENABLED=false go test -v ./controller -run '^TestTrustedImageEditAdmissionRetryAfterReachesCaller$' -count=1
KKAI_MEMBERSHIP_ENABLED=false go test -v ./controller -run '^Test(TrustedImageTruncatedKeepaliveDoesNotReplay|TrustedImageEditAdmissionRetryAfterReachesCaller|ImageStudioBatchKeepsExistingChannelFailover)$' -count=1
KKAI_MEMBERSHIP_ENABLED=false go test -v ./relay/channel ./controller ./service -run '^Test(ImageGatewayTransportRetryBoundaries|TrustedImageDisconnectBeforeHeadersDoesNotReplay|TrustedImageTruncatedKeepaliveDoesNotReplay|TrustedImageEditAdmissionRetryAfterReachesCaller|ImageStudioBatchKeepsExistingChannelFailover|ImageStudioRateLimitProofRequiresMatchingGatewayResponse)$' -count=1
KKAI_MEMBERSHIP_ENABLED=false go test ./relay/channel ./controller ./service -run '^Test(ImageGatewayTransportRetryBoundaries|TrustedImageDisconnectBeforeHeadersDoesNotReplay|TrustedImageTruncatedKeepaliveDoesNotReplay|ImageGatewayProofRequiresOriginalVirtualHost|ImageStudioRateLimitProofRequiresMatchingGatewayResponse)$' -count=1 -timeout=60s
KKAI_MEMBERSHIP_ENABLED=true go test -v ./controller -run '^TestMembershipImageAsync(RecoveryUsesOriginalSourceAndFence|WorkerEditFundingAndPartialDelivery)$' -count=1
```

三仓均执行 `git diff --check`。上线后的成功率、429 分布与租约占用需使用发布版本的实际流量核验。

## 效果观察及回退

1. **容量原因。** 对一个拒绝事件取决定当刻的受信请求关联标识、拒绝分支及该次实际扫描得到的账号计数。按原因统计图服拒绝次数。按外层请求去重统计最终 429 请求数。多个重试事件共享一个外层请求时只算一次用户失败。没有输出相应事件的版本保留为原因未知。双层计数分别给出分母与样本数。
2. **质量与资金。** 用自然流量统计取得有效图片的去重请求比例、提交后进入未知状态的次数、每次请求的准入尝试数、已确认终止后下一单可领取的情况。把并发等待、可用账号数量、已退出 worker 的保留租约与成功率放在同一时间窗查看。旧版本缺少分支或身份的项注明无法比较。HTTP 200 保活需核验业务终态。账务口径沿用既有图服 usage 与工作室预扣、退款、结果凭证。
3. **兼容发布。** 各服务独立交付。按图服 `deploy/README.md` 保留旧不可变镜像标识、原配置以及数据，采用当前维护的更新流程。Sub2API 按实际 image 角色范围沿用既有蓝绿发布。仅在 NewAPI 有实际后端变更时执行相应后端发布。发布观察使用正式运行手册规定的状态、自然样本和脱敏错误窗口，区分无样本与已通过的情况。真实付费验收按已有分工由用户决定。
4. **回退。** 确认出现同一任务重复生成或重复结算、未获终态即释放、旧回调清除现行租约、新版本把合法 busy 误解为结果未知后，记录关联版本与脱敏证据，按受影响服务既有路径回退到已核实的版本。保留当前账号数据、已提交标记、有效租约和业务账本。历史 429、unknown、余额及租约按原有逐单恢复语义处理。回退后复核实际路由、协议兼容、租约排他与账务记录。
