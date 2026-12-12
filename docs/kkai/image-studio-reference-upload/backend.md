# 图片工作室参考图上传 · 后端与存储开发约定

首版沿用现有异步上传、估价、任务提交 API 和同步编辑兼容路径。后端负责核对契约与验收观测，本版所需的逐图进度、去重、单图续传和失败恢复可由前端复用现有接口实现。分片签名、后台校验、计费、任务回执和清理仍由原链路负责。源码基线为本地提交 `94f490231`。

## 上传与续传接口

除对象存储 PUT 外，以下路径都以 `/api/image-studio` 为前缀，并经过用户认证与工作室访问校验。异步路径按用户能力和模型启用，限制来自 `GET /token` 与模型规格。保留单文件大小、总大小、数量和服务端容量检查。 [路由](../../../router/kkai_routes.go) · [上传控制器](../../../controller/image_studio_upload.go) · [提交归一化](../../../service/image_studio_submission.go)

| 请求 | 成功结果 | 前端对接约定 |
| --- | --- | --- |
| `POST /uploads` | `201`，返回 `asset`、`upload_mode`、`part_size`、`expires_at`、`max_size_bytes` | 请求仅含 `size_bytes`、`mime_type`、`sha256` 及 `Idempotency-Key`。只有明确需要新会话时才创建新键。同一用户用相同键和同一内容重试会复用原记录。 |
| `GET /uploads/:id` | `200`，返回预约结构，资产状态位于 `asset.state` | 按已知 ID 重新检查。仅 `ready` 表示可提交，`failure_reason` 是可选机器码。 |
| `GET /uploads/:id/parts` | `200`，返回已确认分片的编号、长度和 ETag | 仅在有效的 `pending_upload` 会话调用。以存储端返回为准继续缺失的分片。浏览器曾显示的字节进度不能证明分片已持久化。 |
| `POST /uploads/:id/parts/:part_number` | `200`，返回 `method`、`url`、`headers`、`expires_at` | 按服务端返回的分片大小计算每段 Blob。签名绑定分片长度，浏览器根据 Blob 自行设置 `Content-Length`。使用签名剩余有效期，过期时为原分片重新签名。 |
| 预签名 URL 的 `PUT` | 返回分片 ETag | 浏览器只在这里发送图片字节。保留浏览器和存储现有的 CORS 与 ETag 配合。勿记录签名 URL 或签名请求头。 |
| `POST /uploads/:id/complete` | `202`，返回资产视图，带 `Retry-After: 2` | 请求只含编号和 ETag。相同分片清单可重试，变更清单会冲突。收到 `202` 后按资产状态校验或直接复用 `ready`。遇到响应丢失时先查状态，只有仍待上传才对同一会话续传或重发同一清单。 |
| `DELETE /uploads/:id` | `202`，未引用资产进入清理流程 | 接口用于明确废弃。如果仅离开页面、暂停或从草稿移除，取消浏览器请求并保留已有分片及恢复凭据。后台按保留规则回收未引用数据。已被创作引用的资产受保护。 |

以接口返回的分片大小和过期信息为准。当前服务实现使用 5 MiB 分片、1 小时会话、最长 15 分钟分片签名，校验成功后开始计算 24 小时的未引用素材保留期。已被任务引用的素材会获得清理保护，`ready` 回包里的上传会话截止时间不可作为素材可用期。浏览器缓存的上传凭据也只用于找到原会话。去重范围限于当前草稿中的同内容，同账户的恢复凭据保持隔离，不建立全站按摘要查找素材的路径。 [上传服务](../../../service/image_upload.go) · [校验与清理](../../../service/image_upload_pipeline.go) · [浏览器上传实现](../../../web/default/src/features/image-studio/image-upload.ts)

## 状态与失败恢复

| 观察结果 | 处理 |
| --- | --- |
| `pending_upload` 且会话有效 | 本地准备与启动请求期间展示阶段文字。收到实际传输事件后展示百分比。中断后用户点「继续上传」，在同一会话查已确认分片并续缺失部分。 |
| `validating` 或客户端等待达到上限 | 保留原 ID 和文件，显示「已上传，正在校验」或「校验暂未完成」。点「重新检查」只发状态 GET。无期限等待和重复启动轮询都应避免。 |
| `ready` | 复用现有资产 ID，取消该图轮询。只有资产真实失效才进入恢复流程。 |
| `failed` 且原因为 `image_validation_failed`、`image_size_limit` 或 `image_content_mismatch` | 内容、当前限制或完整性校验未通过。保留其余图片，标出失败行，引导检查或更换图片。服务端只有统一失败码时用「图片校验失败」等通用文案，避免声称已定位具体格式或尺寸。 |
| `failed` 且原因为 `image_validation_unavailable`、`invalid_upload_manifest`、`invalid_upload_parts`、`upload_parts_changed` | 原校验已终止。清理该图的旧恢复凭据，用户明确重试且本地文件仍存在时新建会话。 |
| `410 image_upload_expired`，或 GET 明确给出 `upload_expired`、`deleting`、`deleted` | 当前会话不可恢复。仅清理该图的旧凭据，用户明确继续时有本地文件则新建会话，无本地文件则要求重新选择。未知失败码按安全通用文案展示，保留对用户有用的恢复路径。 |
| 上传接口返回 `409 image_upload_conflict` | 冲突可能来自完成请求已被接受、原键与请求内容冲突或清单冲突。若已有资产 ID，先 GET 区分已完成、仍校验、仍待上传及终止。按确认的状态恢复，避免把所有冲突都解释成过期。 |
| `404 image_studio_resource_not_found` 或权限相关响应 | 结束对不可访问素材的轮询，核对当前用户与草稿范围。同一 404 同时用于资源不存在和不属于当前用户。历史资产走「更换参考图」可控路径，单凭 HTTP 404 不自动重新上传。 |
| 创建、签名、列分片、完成或查询遇到连接失败、`429 image_upload_capacity`、`503 image_upload_unavailable` | 提示稍后按原阶段恢复。已开始上传时保留会话，校验查询失败时只重查状态。请求失败期间不重复发起并行重试，不用新的键绕过容量限制。 |
| `400 invalid_image_upload` | 参数、媒体声明或分片清单被拒绝。前置校验能判定的情况提示用户修正，协议异常使用可诊断的通用错误并保留错误状态。 |

验证失败码来自现有 `asset.failure_reason` 字段，界面使用本地化文案。服务端错误优先匹配 `code` 与操作阶段，避免依赖错误消息或只按 HTTP 状态分支。删除行、账号切换和草稿替换必须取消相关客户端工作，旧请求回包不得写入新草稿。 [控制器错误映射](../../../controller/image_studio_upload.go) · [通用错误映射](../../../controller/image_studio_response.go) · [校验失败原因](../../../service/image_upload_pipeline.go)

## 估价、提交与数据一致性

- 只有全部素材为当前用户可用的 `ready` 参考图时，才调用 `POST /generations/quote`。编辑估价与 `POST /generations` 使用同一份有序 `asset_ids`，提交沿用 `quote_token` 和独立的任务 `Idempotency-Key`。排序、替换或删除后重新绑定估价，过期估价沿现有流程刷新。提交仅传素材 ID 和设置。 [异步控制器](../../../controller/image_studio_async.go) · [报价签名与校验](../../../service/image_submission_integrity.go)
- 后端按 ID 顺序读取由当前用户拥有、类型为参考图、已就绪且未删除的资产，拒绝重复或无效 ID。接单事务在与清理共享的容量锁下再次验证素材归属、状态和报价，持久化相同顺序的引用、任务及执行记录。若收到引用冲突，有已知素材 ID 时逐张确认状态后再决定修复范围，界面需保留未失效图片和编辑要求。 [异步提交服务](../../../service/image_async_submission.go)
- 若提交回包丢失或结果未知，沿用 `GET /submissions/lookup` 和现有任务回执恢复。服务端提交幂等指纹包含有序 ID，同一键兼容同一原请求。即使本地文件内容相同，重新上传得到的新 ID 也会改变服务端指纹。恢复期间先核对旧提交，确认原请求未被接单后再进入现有新提交路径，避免自动换任务键重复提交或扣费。 [提交回执路由](../../../router/kkai_routes.go) · [异步提交服务](../../../service/image_async_submission.go)
- 上传完成接口只提交分片清单。校验任务在工作节点确认分片长度与 ETag，合并对象后读取并核验内容类型、长度、解码尺寸和 SHA-256。任务的 leader 与 outbox fencing、锁内状态转换和引用保护维持现状。校验和生成节点读取 R2 的流量单独统计，生成节点仍按顺序构造上游的图片编辑请求。 [校验管线](../../../service/image_upload_pipeline.go) · [执行节点](../../../controller/image_studio_worker.go)
- 同步兼容模型保持 `POST /pg/images/edits/quote` 的摘要估价和 `POST /pg/images/edits` 的 multipart 编辑提交。历史任务通过 `GET /generations/:id/input` 提供有序引用和可用性，兼容时直接复用引用 ID。成品「编辑此图」在首版继续按既有下载成品并转为本地参考图流程工作。 [前端 API](../../../web/default/src/features/image-studio/api.ts) · [工作室编辑入口](../../../web/default/src/features/image-studio/image-create-page.tsx)

## 性能观测与后续提速

首版用本地浏览器请求时序与已有后端日志做阶段基线。对单图、多图和弱网上传分别统计以下阶段，优先记录样本量、中位数和尾部耗时。计时以浏览器 `performance.now()` 或请求事件为准，统计对象使用张数和大小分档。日志保留阶段、结果码、耗时及已有请求关联 ID，避免记录图像内容、文件名、SHA-256、签名 URL、请求授权头与上传凭据。

| 指标 | 用途 |
| --- | --- |
| 选图至首个实际分片 PUT | 判断瓶颈在本地读取与摘要、预约还是签名。批次通过本地校验且文件进入队列后，验收首个可传分片可以在其他图的会话额外等待期间发出。 |
| 最后一次成功 PUT 至 complete 受理 | 区分传输重试和完成请求等待。同步记录分片实际 PUT 次数，识别增删排序是否干扰保留项，断线时是否只续缺失部分。 |
| complete 受理至 `ready` 首次被客户端观察 | 区分上传与校验等待。计时含轮询间隔，如果有进一步测量需求，再从后端 outbox 时间拆分等待和实际校验。 |
| 点击「开始编辑」至接单 `202` | 验证编辑提交带 JSON 而无参考图字节，沿用已有 `image_async_accepted` 日志关联接单耗时。 |

本地已知调度为每 2 秒取一个校验事件，浏览器按约 1.5 秒间隔查询。若受控样本确认等待主要来自事件排队，再单独评估复用现有 `BackgroundJob.Wakeup` 或小批量处理。跨进程唤醒、leader 与 fencing、容量上限、临时磁盘和 R2 负载需一起评估。若耗时主要来自对象读取与校验，先完善阶段测量，保留校验强度。 [校验调度](../../../service/image_upload_runtime.go) · [背景任务调度](../../../service/background_job.go) · [接单日志](../../../controller/image_studio_async.go)

若「从成品编辑」的浏览器下载和再上传占比显著，可另立任务支持同账户成品在服务端转为参考素材。现有估价/提交与执行节点只认已就绪的参考图类型。设计时需核对成品所有权、可用状态、真正媒体格式与尺寸、当前模型与单图/总字节限制，以及原成品删除后的引用和保留期。保留旧同步流程，按兼容要求设计扩展接口。 [成品读取约束](../../../service/image_output_edit_source.go) · [异步素材读取](../../../service/image_async_submission.go)
