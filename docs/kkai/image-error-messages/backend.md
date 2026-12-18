# 图片错误提示后端实施

NewAPI 在一次图片尝试失败后，根据已有事实解释失败原因。三个面向用户的出口是公开图片 API、图片工作室（同步和异步）及使用日志。下表记录已登记的具体原因，现有限流、审核、额度、超时等分类继续生效。[需求评审](../image-error-messages-review.md) · [现有图片分类](../../../service/image_generation_errors.go)

## 原因与证据

在 `service` 定义原因目录和严格校验函数。公开描述为 `{reason, params?}`，例如 `{"reason":"reference_mime_mismatch","params":{"reference_index":1,"declared":"png","detected":"jpeg"}}`。Go 类型使用字符串枚举和有类型的可选字段。每项登记允许的参数和可供普通读者直接理解的消息键。公开 API 的 `error.message` 本身说明问题和可行的下一步，第三方工具可以原样显示。给用户的提示使用工具里看得见的操作，例如移除参考图、切换到图片编辑或只上传原图。字段名和请求编码写在开发者文档与管理员诊断中。机器调用方依赖原因标识，用户文案可独立翻译。表中的旧消息必须整句匹配。

| reason | 自家图片服务的旧响应证据 | 提示和机器参数 |
| --- | --- | --- |
| `chat_endpoint_unsupported` | 顶层 GPT 图片模型请求，入站路径和可信图片网关出站路径一致，返回 HTTP 400、`invalid_request_error`。`/v1/chat/completions` 严格匹配旧消息 `This model is not supported on the Chat Completions endpoint`。`/v1/responses` 要求专用码 `image_endpoint_unsupported` 和非空消息。普通 503 不匹配。 | 引导用户在工具里切换到「图片生成」模式，或使用图片工作室。无参数。 |
| `generation_image_field_unsupported` | `/v1/images/generations` 返回 `Unsupported field 'image'.`，原始 `param` 为 `image` 或由可信转发路径省略。 | 提示用户移除参考图，或切换到图片编辑后上传原图。开发者可改用 `/v1/images/edits`，以 `multipart/form-data` 上传参考图。无参数。 |
| `edit_mask_unsupported` | `/v1/images/edits` 返回 `Upload field 'mask' is unsupported. Upload reference files as image or image[].`，`param` 为 `mask` 或由可信转发路径省略。 | 提示该模型无法只修改涂选区域。可上传原图并描述想改哪里，需要限制修改范围时使用支持局部编辑的工具。无参数。 |
| `edit_style_unsupported` | `/v1/images/edits` 返回 `Field 'style' is unsupported for image edits.` | “这次编辑带了模型不支持的风格设置。请联系工具客服检查图片编辑设置。”客户端只有确认风格能清除且提交后不会由默认值补回时，才建议取消所选风格并把画风写进编辑要求。无参数。 |
| `response_format_b64_only` | 生成或编辑返回 `Field 'response_format' only accepts 'b64_json'. Use that value or omit the field.` | “当前接收图片的方式不受支持。请联系工具客服调整接收方式。”原值未知或为其他非法值时都用通用句。客户端确认工具提供能生效的选项时，可按实际控件引导用户切换到直接显示图片。只有独立确认本次选了链接，才提及“图片链接”。无参数。 |
| `reference_format_unsupported` | 编辑返回 `Reference image N has an unsupported format (X). Use PNG, JPEG or WebP.` | 提示重新导出为该服务接受的单帧格式。可带 `reference_index`、`detected`。 |
| `reference_mime_mismatch` | 编辑返回 `Reference image N has a MIME type mismatch (declared X, detected Y).` | 提示上传时标记的格式和实际文件不同，请重新导出并替换原图。可带 `reference_index`、`declared`、`detected`。 |
| `unknown` | 当前尝试既缺少可靠的细分依据，也无法归入已有公开分类 | 使用已有通用说明，提供请求 ID。无参数。 |

1. 在获取原始响应的分支绑定证据。复用 `IsImageOutcomeGateway(resp)` 对实际出站 POST 的 origin、Host、精确路径及重定向的检查，再核对具体规则适用的生成或编辑路径。旧协议要求原始 HTTP 400 和受验证的错误 envelope（图服原始 `type=invalid_request_error`、`code=invalid_request`）。经转发的等价结构只有独立验证并有脱敏夹具后才登记。原始状态读取在渠道状态码映射之前。请求里的字段名、模型名、渠道编号或地址字符串出现在错误文本中，均不足以建立信任。[实际出站身份](../../../service/image_generation_errors.go) · [图片 HTTP 响应](../../../relay/image_handler.go)
2. 先对完整原始错误运行现有 policy、关键词、取消和 unsafe 检测，保留原始消息、param、metadata 供这些分支判断。命中时沿用原有早返、屏蔽或清除行为，公开响应、任务及尝试日志都跳过本次细分描述。通过这些检查，才按可信的本地精确校验、经验证的供应商结构化原因、已登记的本渠道旧模板取证。多条校验拼接、互相冲突的字段、其他渠道返回相同英文、只有 `invalid_request`，均回到原有粗分类。旧网关 `param` 如有值，应与具体规则的 `style`、`response_format`、`image` 或 `mask` 相符。已确认会清空 `param` 的可信转发路径可凭完整固定模板和其余证据识别。供应商自报的 `metadata.image_error` 也须保留给原有检测。构造公开副本时剔除自报字段，只有本站重新验证生成的结构可占用该字段。
3. 参考图序号为从 1 开始的整数。当前图服上限 8，有可信的实际张数时同时核对。媒体类型按固定表归一为小写枚举，例如 `image/png → png` 和 `image/jpeg → jpeg`。另将图服能识别的 GIF、BMP、TIFF、AVIF、HEIF 和 ICO 等 MIME 逐个登记。固定占位语 `unrecognized format`、`unrecognized MIME type` 使该项参数缺省。其他自由文本、额外键、越界数字和不完整模板走回退。无序号的可信结构化原因使用“参考图”。本地 `ErrImageArchiveMIMERejected` 在参考图读取和生成结果归档都可能出现。调用点已确认是参考图时，仅给“无法读取参考图”的通用提示，有独立证据才能细分格式或类型不符。调用点在结果归档时，提示作品未能保存，按已有任务状态显示可查看的图片。阶段不明时沿用原分类。[图片格式校验](../../../service/image_archive_fetch.go) · [读取参考作品](../../../service/image_output_edit_source.go) · [结果归档](../../../service/image_asset_pipeline.go)
4. Sub2API 的图片兼容路径会清空 `param`，账号切换、包装或流式错误也可能改变机器码与消息。NewAPI 只采用当前尝试实际收到且有协议依据的证据。若需跨服务增加结构化协议，先使消费者兼容旧、新两种格式，再让 Sub2 白名单透传，最后启用图服生产者。首版不依赖这些组件同步发布。[跨项目职责和已知限制](../image-error-messages-review.md)

## 接入顺序

1. **给每次尝试携带描述。** 使用仅在内存传递的有类型字段或随错误携带的受控值，沿 `NewAPIError` 到达最终投影。类型放在依赖方向允许的共享包，识别策略留在 `service`。普通非 2xx 经 `ImageHelper → RelayErrorHandler → ImageStudioGatewayError`。HTTP 200 内嵌错误另经 `OpenaiImageHandler`，其原始 HTTP 状态仍为 200，不能套用仅证实于 400 的旧模板。进入 `ImageStudioGatewayError` 也可能仅因工作室 execution fence，必须独立验证来源。先按现行协议校验上游结果凭证，然后构造展示描述，避免影响严格的 429 envelope 校验。普通渠道、任务插件和流事件缺少可信证据时使用既有公开分类。[HTTP 失败](../../../service/error.go) · [嵌入错误](../../../relay/channel/openai/relay_image.go) · [网关与 429 校验](../../../service/image_generation_errors.go)
2. **公开 API 取最终失败。** `controller.Relay` 的延迟错误出口和已提交 SSE 的 `writeRelayStreamError` 都走 `kkaiPublicOpenAIError`。仅在普通公开分支内，对已通过原始载荷检查的图片错误副本写入 `error.message`，按当前请求翻译并保留请求编号。禁止在公共投影返回后无条件改写，以免覆盖策略、关键词或 unsafe 的早返。增加可选 `error.metadata.image_error`，保留已有允许公开的 metadata 对象字段。若已有 metadata 类型不允许安全合并，优先保留既有合法形态。只改 `NewAPIError.SetMessage` 会漏掉 OpenAI 序列化使用的 `RelayError.Message`。已写头的流复用当前终止事件，不再写 JSON 或改变传输状态。未被插件认领的图片请求回到标准 Relay。被认领的请求由 `serveTaskPluginImageProtocol` 处理，`respondTaskPluginImageError` 自行解析供应商消息并写 OpenAI envelope。这个出口也要先用完整原始任务错误做现有策略与安全判断，再输出受控文案。只有已登记且经验证的插件协议才提供细分，否则用既有宽泛分类。成功响应、未产生供应商失败证据的插件桥接错误、非图片接口各按原有语义返回。[插件分派](../../../controller/task_plugin_endpoint.go) · [最终错误](../../../controller/relay.go) · [公开过滤](../../../controller/kkai_public_error.go) · [插件图片出口](../../../controller/plugin_protocol_image.go) · [语言选择](../../../i18n/i18n.go)
3. **工作室同步与异步共用描述。** 同步 `imageRelayCaptureWriter` 在最终失败投影时接收已验证描述。在建任务前失败时交给即时响应，有任务时将同一描述传到 `finishImageStudioGenerationFailure`、即时 `data` 和刷新后的任务视图。异步 worker 在 `relay.ImageHelper` 返回后分别传给该尝试的日志和原有 fenced 状态事务。保持 HTTP 状态、原有 `code`、正常回执及 `Retry-After`，任务返回可选 `image_error`。在同步响应或查询列表、详情时，用当前查看请求的语言生成可直接显示的回退文案。后台 worker 只存可跨语言读取的原因及参数。[同步 capture 和响应](../../../controller/image_studio_relay.go) · [异步 worker](../../../controller/image_studio_worker.go)
4. **日志取本次尝试。** 在 `ProcessChannelErrorAfterPolicy` 处理本次图片尝试时，先依据原始错误和现有策略结果决定能否显示细分。取消沿用取消行，策略或 unsafe 命中沿用经遮蔽的摘要，这些行均跳过原因和对应的 `content_parts`。只有允许公开的普通失败行才写受控 `other.image_error` 和 `other.content_parts`。使用 `common.Message` 的英文源键、验证后的参数，并给 `RecordErrorLog` 传可导出的英文摘要。详情页根据查看者语言呈现，管理员诊断继续经 `imageGenerationDiagnostic` 脱敏、截断和角色过滤。仅展示本次失败的操作建议与允许的参数，原始请求、文件名、prompt、地址、凭据和上游自由文本均不进入描述。A 尝试失败、B 成功时只给 A 的失败行附原因，B 成功响应不带旧原因。A、B 都失败时最终响应携带 B 的原因。[按尝试记录](../../../service/relay_error.go) · [错误日志](../../../model/log.go) · [日志本地化](../../../web/default/src/features/usage-logs/lib/format.ts) · [管理员脱敏](../../../service/image_generation_diagnostics.go)

公开 API、工作室同步回复及查询时按 `i18n.T(c, ...)` 使用当前请求的查看者语言。复用已保存的用户语言、请求语言中间件或 `Accept-Language`、现有默认语言的优先级。后端本地化登记简中、繁中、英文。default 前端从结构化原因及参数渲染查看者选定的语言，按既有资源覆盖英文、简中、繁中、法文、俄文、日文和越南文。历史日志只有原安全摘要时继续展示它。仅在可选技术文档或技术详情说明 `style` 如何移除、`response_format` 如何省略或设置为 `b64_json`，以及如何读取 `data[].b64_json`。[后端语言](../../../i18n/i18n.go) · [前端语言](../../../web/default/src/i18n/config.ts)

## 保留任务历史

`KKAIImageGeneration.ErrorCode` 容量为 64，继续保存原有对账分类。`ErrorMessage` 容量为 1024，可保存由本站生成的版本前缀和紧凑 JSON，例如 `image-error:v1:{"reason":"edit_style_unsupported"}`。写前按白名单编码并核对完整长度，读取时只识别确切版本及通过校验的完整对象。无值、老英文消息、截断、未知版本或畸形数据一律按现有状态和粗分类投影视图。公开 API 不输出字段原文。[模型](../../../model/image_studio.go) · [任务视图与终结写入](../../../service/image_generations.go)

`MarkImageExecutionUnknown` 目前仅当 `imageGenerationErrorCode(failureCode)` 得到粗错误码时，才更新任务并清空错误消息。扩展原有 fence 事务。可信描述即使没有相应粗码，也可在确认当次任务仍为 `submitting` 后单独写 `error_message`。只有原有判定已得到粗码时才写 `error_code`。恢复轮询没有新证据时保留同次描述，过期 fence 的写入仍失败。

`CompleteImageExecution` 当前按交付凭证、结算和粗码终结。在原事务内，失败或最终未知时可读取同次的可信描述，成功或部分交付时清除过期描述。仍在核对或最终结果未知时，主提示引导先查本次任务，已确认的参数问题只能作为补充。同步也在原有终结事务写入。旧后端会忽略新描述，旧 worker 接管时可能覆盖描述，新版本读到后回退原文案。旧前端仍能按状态与粗错误码显示。描述永不参与再次派发、渠道禁用、重试、判断图片是否已交付、扣费和退款。状态机继续使用既有原始错误、执行状态、资产和结算记录。[核对事务](../../../service/image_async_execution.go) · [现有状态文案](../../../service/image_generation_errors.go)

## 定向验收

在新增用例中以 `TestImageErrorDescription` 为前缀。先用四个真实签名验证清洗后的枚举和参数，再加入同错异渠道、错路径、重定向、被清空的 `param`、冲突或多错误、64 KiB 以上输入、恶意占位值和既有 429。分别通过公网 JSON/SSE、插件已认领失败与未认领回落、同步即时响应加刷新、异步恢复及尝试日志的正常入口验收。构造原始 metadata 携带细分字段且命中安全过滤、输入与结果两个归档阶段，以及粗码为空但已有可信解释的核对中任务。校验 A→B 成功和连续失败、后端三种语言和前端七种语言的消息键、旧行与旧前端、既有公开字段、请求 ID、未受理和核对中等状态。沿用误判时能够观测到的派发次数、账本和退款断言，确保扩展仅影响展示。

```bash
go test ./service -run '^(TestImageErrorDescription|TestImageStudioRateLimitProofRequiresMatchingGatewayResponse|TestSyncImageGatewayRetryAfter)'
go test ./controller -run '^(TestImageErrorDescription|TestImageAsyncWorkerPolicyRejectionRefundsWithoutResubmitting)'
```

扩展若改及 `relaykit` 类型或具体协议适配器，再运行其实际受影响包的对应定向用例。协议转换、第三方供应商新增取证、空图或动画等新细分类别、额外格式支持及短期图片链接各自另行验收。
