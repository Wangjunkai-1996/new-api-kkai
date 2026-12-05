# 图片工作室 v3 · 生成动效状态契约

适用入口为默认主题的图片创作页。后端给出当前用户的任务、交付、错误与账务事实。浏览器负责提交活动、媒体可见性和解码。v3 的暗房光效、显影、计时及重播只消费这些信号。原型中定时切换的分镜用于评审，接入产品时由下表中的事件驱动。[交互原型](./motion.js) · [创作页](../../../web/default/src/features/image-studio/image-create-page.tsx)

## 请求与查询

| 用户动作 | 现有接口与判定 |
| --- | --- |
| 提交生成或编辑 | 根据令牌和模型的异步能力复用现有表单分支。异步使用 `POST /api/image-studio/generations/quote` 和 `POST /api/image-studio/generations`，编辑时传已上传的参考资产 ID。同步文生图使用 `POST /pg/images/quote` 和 `POST /pg/images`，同步编辑使用 `POST /pg/images/edits/quote` 和 `POST /pg/images/edits`。提交携带报价令牌与原有 `Idempotency-Key`。异步 202 携带任务视图和 Location，后续分镜读取该任务的状态。错误 HTTP 响应若携带通过 schema 校验的任务，也按任务处理。[请求封装](../../../web/default/src/features/image-studio/api.ts) · [异步受理](../../../controller/image_studio_async.go) |
| 查已知任务 | `GET /api/image-studio/generations/:id` 读取当前选择，列表使用 `GET /api/image-studio/generations`。状态刷新复用详情或最近列表查询；请求中禁用查询按钮。详细输入另经 `GET /api/image-studio/generations/:id/input`，用于回填参数和参考图。[API 路由](../../../router/kkai_routes.go) · [查询配置](../../../web/default/src/features/image-studio/queries.ts) · [任务选择](../../../web/default/src/features/image-studio/image-create-page.tsx) |
| 受理响应丢失，尚无任务 ID | 用同一用户、原 `Idempotency-Key` 做 `GET /api/image-studio/submissions/lookup`。`found` 打开原任务，`pending` 保留回执继续查询，`not_found` 仅说明当次查询没有读到绑定。有效回执可在用户主动再提交时沿用原键并复核报价，过期回执引导查看历史或联系支持。[服务端只读查询](../../../service/image_submission_lookup.go) · [回执恢复](../../../web/default/src/features/image-studio/components/image-submission-recovery.tsx) · [表单提交与报价复核](../../../web/default/src/features/image-studio/components/image-composer.tsx) |

## 画布状态映射

| 信号与归属 | v3 画布 | 下一步 |
| --- | --- | --- |
| 浏览器初始加载历史、空历史或表单空闲 | 使用原有载入或空态 | 已有可见作品优先呈现，保留现有灵感和参数入口 |
| 浏览器 `activity.phase` 为 `preparing / uploading / validating / submitting` | 按活动显示准备参考图、上传、校验或正在提交。只在上传有有限数值时展示 0–100% | 活动按实际分支出现。准备参考图也可能源于加载编辑输入，提交文案只跟随提交动作 |
| 服务端 `status=submitting`，且未在核对结果 | 等待模型，播放光带。可以显示已等待时长 | 查询当前任务。时间、循环次数与光带位置只用于反馈等待 |
| 服务端 `status=submitting` 且 `execution_state=unknown` | 转入「结果待确认」，停下生成光带。可展示受控原因及可选 `recovery_deadline_at` | 保留作品和草稿，查询当前任务。到点后仍以查询结果为准。内部 `recovering` 映射为公开 `submitting`，仅以上组合进入核对态 |
| 服务端 `succeeded` | 读取 `succeeded_count / requested_count`。媒体准备好后开始首次显影 | 当前选中资产有可访问原图才展示成片。直接看原图和减少动态都可跳过显影 |
| 服务端 `partial` | 已交付图片逐张可看，保留「已获得 X/Y 张」和部分失败说明 | 成片可选、编辑、下载。归档类错误提示联系支持，按原设置再生成需要用户主动提交 |
| 服务端 `failed` | 结束等待，以明确原因和恢复动作取代光效，保留输入 | 走现有「重试生成」回填设置，用户复核、提交。优先展现与原因匹配的操作 |
| 服务端 `archive_failed` | 说明生成结果未能交付，同时保留可访问的旧作品 | 显示联系支持及请求编号提示。当前结果操作栏只对 succeeded、partial、failed 提供再次生成或重试 |
| 服务端终态 `unknown` | 说明结果无法确认并结束自动轮询 | 手动查询或带请求编号联系支持。回执对该任务保留恢复路径，有意另开创作使用现有显式操作 |
| 浏览器正在加载、签名失败或图片解码失败 | 已返回任务保留原状态。准备预览时保持画布占位，预览不可用时展示重新加载 | 仅刷新媒体签名或递增本地预览尝试。成功解码后再进入显影 |

状态优先匹配「核对结果」，然后区分本地提交活动、已受理等待和各类终态。任务反馈与预览属于两个维度，一张图加载失败只影响这张图的预览。过期的详情或列表响应不可让终态倒退到生成中。产品文案复用当前 i18n 与公开状态映射。[服务端视图](../../../service/image_generations.go) · [前端类型](../../../web/default/src/features/image-studio/types.ts) · [状态判定](../../../web/default/src/features/image-studio/image-domain.ts) · [活动来源](../../../web/default/src/features/image-studio/components/image-composer.tsx) · [画布与操作条件](../../../web/default/src/features/image-studio/components/image-creation-results.tsx)

## 业务错误与账务提示

- 已知的结构化 `image_error.reason` 优先使用现有白名单映射。参考图格式不支持或 MIME 不符可指出第几张并提示重新导出 JPG/PNG。编辑风格或返回格式不兼容时提示联系支持核对配置。缺少结构化描述时使用现有 `error_code` 映射，覆盖内容安全、限流、模型服务不可用、超时、参数、参考图、额度、归档及通用异常。老记录缺请求编号时显示提交时间和模型的支持指引。[原因与动作](../../../web/default/src/features/image-studio/image-generation-error.ts) · [任务提示](../../../web/default/src/features/image-studio/components/image-generation-notice.tsx)
- `billing_outcome=refunded` 或 `no_charge` 由服务端终态账务证据决定，分别展示已退预扣或未扣费。历史记录缺少该字段时省略账务陈述。后台负责结果核对、归档、结算和退款，画布的失败、超时或关闭动作均不触发账务写入。[公开投影与账务判断](../../../service/image_generations.go) · [后台执行与恢复](../../../service/image_async_execution.go)
- 上游限流若出现在核对中的任务，可呈现「图片服务限流，正在检查已保存的图片」。发起提交遇到裸 HTTP 429，发送过请求则保留回执、用原键查询；刷新任务状态遇到 HTTP 429，只提示稍后查询并保留最后一次成功快照。两种查询错误均不触发第二次生成。[提交恢复](../../../web/default/src/features/image-studio/components/image-composer.tsx) · [刷新失败提示](../../../web/default/src/features/image-studio/image-create-page.tsx)

## 实施边界

1. **轮询和退避。** 最近列表和详情按各自数据中最新活动任务的开始时间计算间隔，缺时间或不足 30 秒每 3 秒查一次，30 秒到不足 120 秒每 5 秒一次，之后每 10 秒一次。仅公开 `submitting` 是活动状态，含核对中；页面隐藏或无活动任务时停止定时轮询，窗口获得焦点可重新读取。异步 202 的 `Retry-After: 2` 是接口响应提示，当前 React Query 间隔由前述规则决定。全局查询对 401、403、429 关闭单次请求的自动重试；仍有活动快照时，后续正常轮询可以继续。动效帧和「重播」只走本地流程。[轮询计算](../../../web/default/src/features/image-studio/image-domain.ts) · [查询配置](../../../web/default/src/features/image-studio/queries.ts) · [查询重试](../../../web/default/src/lib/query-client.ts)
2. **上一张与新图解码。** 当前资产按 `state=ready` 筛选，按 position、id 排序。服务端只给已结算且 succeeded/partial 的 ready 资产提供原图与下载路径，缩略图另受 thumbnail_state 和存储对象条件限制。当前任务尚无就绪图时，可展示本用户最近另一笔 succeeded/partial 的就绪作品并标注「上一张」。准备替换时保留同用户上一张已呈现图，直到所选图片 `decode()` 完成并核对 DOM 节点与 src 仍匹配。按用户及资产记录已显影集合，查看历史、进入详情或重签同图时直接看原图。只有当前资产的操作可以作用于当前结果。[任务资产投影](../../../service/image_generations.go) · [上一张选择](../../../web/default/src/features/image-studio/image-create-page.tsx) · [解码、光箱与复用](../../../web/default/src/features/image-studio/components/image-creation-results.tsx)
3. **媒体授权与账号隔离。** 保护路径经 `POST /api/studio/media-urls` 换短期签名链接。401 或退出登录清除可展示的旧身份数据，单路径 403/404 移除对应旧图；临时网络错误尊重同用户现有快照及逐路径拒绝结果。切换用户时工作台按 userId 重新挂载，查询、回执、选择和显影记录各按用户隔离。切换任务或原图后，迟到的签名、解码和动画回调只更新原来那张图；撤权时也须撤掉还在过渡的图层。[签名服务](../../../controller/studio_media_urls.go) · [签名更新与拒绝处理](../../../web/default/src/lib/studio-media.ts) · [账户边界](../../../web/default/src/features/image-studio/image-create-page.tsx)
4. **按钮与幂等。** 「查询状态」读取已有任务。「重新加载预览」重取媒体。「直接看原图」本地结束显影。「用原设置重试」先取原输入、等待用户复核。真正点击生成时，复用表单已有的用户作用域回执、内容指纹、同键查询和报价检查。异步 worker、计费与归档保持现有调用关系。原型各恢复按钮定时演示目标画面，接入时以这些真实动作的返回结果更新 UI。[回执与幂等键](../../../web/default/src/stores/image-studio-draft-store.ts) · [表单流程](../../../web/default/src/features/image-studio/components/image-composer.tsx) · [只读查询](../../../service/image_submission_lookup.go) · [评审演示](./motion.js)

本轮属于展示层接入。服务端沿用现有接口、鉴权、幂等和公共错误字段。QA 可用「部分成功后切换资产」「待核对时查询遭限流」「预览刷新后被拒」「切换账号后旧图才解码」分别验证任务状态与媒体状态的组合。[画布现有用例](../../../web/default/src/features/image-studio/components/image-creation-results.test.tsx) · [提交恢复用例](../../../web/default/src/features/image-studio/components/image-composer.test.tsx) · [媒体签名用例](../../../web/default/src/lib/studio-media.test.tsx)
