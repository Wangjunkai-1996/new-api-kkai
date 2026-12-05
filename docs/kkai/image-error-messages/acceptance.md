# 图片错误提示验收

实施时用本地假上游、既有测试数据库和测试账号复现下表。每组记录输入、预期的 `reason` 与参数、用户操作、HTTP 或任务状态。一次渠道尝试只允许一个原因。以下用例和命令用于未来实现验收。[需求评审](../image-error-messages-review.md) · [后端实施](backend.md)

## 首批原因样例

下表前四项使用已核验来源的原始 HTTP 400、`invalid_request` 和登记的完整消息。生成与编辑按实际出站路径匹配，测试使用一次可识别的请求 ID。四条样例分别走每个适用出口，复用同一组期望原因和允许的参数。公开主消息只展示普通用户能做的操作，接口字段写法只在开发者文档或可选技术详情中验收。

| 原因 | 命中输入和普通用户可执行的操作 | 相邻反例及预期 |
| --- | --- | --- |
| `edit_style_unsupported` | 编辑返回 `Field 'style' is unsupported for image edits.`。只有确认取消选项后提交不会再带入风格设置，才提示取消并将画风写进描述。工具会自动补入、设置隐藏或入口未知时，主提示引导把这条说明发给工具客服。 | 生成路径回同句、错误字段是 `size`，或字段名只出现在提示词中，均沿用宽泛分类。 |
| `response_format_b64_only` | 生成或编辑返回 `Field 'response_format' only accepts 'b64_json'. Use that value or omit the field.`。仅显示主消息的工具应能告诉用户收图方式暂时用不了，可以把提示交给工具客服。 | 仅请求了 URL、缺少 `data[].b64_json` 或只有 `invalid_request` 时沿用已有分类。分别用 `url`、拼错的值和未知值触发同句。只有另有证据证明请求值是 `url` 时才称“要求返回链接”。只有客户端提供选择器且选项语义吻合时才展示切换指引。 |
| `reference_format_unsupported` | 编辑返回 `Reference image 2 has an unsupported format (image/gif). Use PNG, JPEG or WebP.`。验证第 2 张、GIF，用户可重新导出该图为单帧 PNG、JPEG 或 WebP 并上传。`unrecognized format` 只呈现可确认的序号。 | 空文件、解码失败、多帧、超过字节或像素上限不得命中此项。附件名称即便以 `.gif` 结尾也不能单独确定格式。 |
| `reference_mime_mismatch` | 编辑返回 `Reference image 1 has a MIME type mismatch (declared image/png, detected image/jpeg).`。展示第 1 张、声明 PNG、检测 JPEG。普通用户在工作室或第三方工具都能根据主提示另存图片并重新上传，仍然报错时可找工具客服。 | 声明和检测相同、字段彼此冲突、后缀不同但内容类型正确，都应拒绝具体误报。通过结构化协议确认原因但缺少可选参数时，显示通用文字。 |
| `unknown` | 来源可信但协议提供全新代码、消息和无法归类的原始状态组合，现有分类也无匹配。提供可保留的请求 ID，工作室优先显示已有任务状态。 | `invalid_request`、已知限流、超时、本地额度不足、已确认审核等继续走已有分类。后置兜底不覆盖已有解释。 |

逐条变换可信条件，覆盖不同渠道的同一英文、Host 不符、重定向、错误路径、错 HTTP 状态、多条模板拼接和原始 `param` 冲突。匹配器对这些输入返回宽泛类别或 `unknown`。已验证会清空 `param` 的转发形态，单独与来源、路径和完整签名绑定。对越界序号、未登记 MIME、额外参数、超大文本和自报 `metadata.image_error` 检查白名单处理。不得显示虚构格式、用户文件名、提示词、凭据、地址或上游自由文本。已有策略拦截和取消优先于原因解释。[来源校验和分类](../../../service/image_generation_errors.go) · [诊断清洗](../../../service/image_generation_diagnostics.go)

另给同一个 `ErrImageArchiveMIMERejected` 三个调用位置。确认发生在输入参考图校验时，可提示“参考图无法读取”，单凭这个错误无法细分为格式不支持或声明不符。发生在生成结果归档时，提示交付或保存问题，保留可取的作品；阶段未知时沿用安全的宽泛说明。三种输出分别断言用户动作、费用文字和具体原因字段。[校验与归档](../../../service/image_archive_fetch.go)

## 三个用户出口

| 入口与重现方式 | 验收观察 |
| --- | --- |
| 公开 API。通过 `/v1/images/generations`、`/v1/images/edits` 请求，将假上游接到实际适配分支。覆盖普通 JSON、已开始 SSE、插件认领和未认领后回到普通 relay。认领时注入独立 `TaskError` 错误封装。 | 最终 `error.message` 按请求语言展示，`error.metadata.image_error` 只包含受控原因与参数。核对既有 HTTP 状态、机器码、请求 ID、有效 `Retry-After`。已写头的流只发既有终止事件，消费方能识别失败。插件认领时验证其公开状态、机器码和请求 ID，仅有经认可的插件证据才产生细分原因。同一输入落回普通 relay 时按实际来源重新判定。成功、多渠道成功回退、非图片请求均无残留原因。 |
| 工作室。同步 `/pg/images` 和 `/pg/images/edits` 各测建任务前失败和已建任务失败。异步 `/api/image-studio/generations` 从受理运行到 worker，再查列表和详情。 | 同步有任务时，非 2xx 响应里的 `data`、刷新后的详情、列表卡和生成结果指向同一原因。尚未建任务时，前端直接给出受控解释。异步覆盖准备失败、已派发待核对、明确失败、恢复成功、部分成功与最终未知。优先可见任务状态和现有作品，未知时显示先查记录、避免重提，已验证原因作为补充。若显示 `recovery_deadline_at`，标签明确为核对截止时间，不能称为“下次尝试”或再次派发时间。 |
| 使用日志。同一请求让渠道 A 失败、B 成功，再做 A 和 B 因不同原因均失败；以本人、另一用户和管理员打开列表、详情及复制操作。 | A 行标示该次尝试原因。B 成功时最终响应正常，B 失败时仅最终响应使用 B 的原因。公开摘要能随查看语言切换；本人只能读自己的受控信息，管理员才可见和复制经清洗、截断的诊断。并发两笔请求用不同序号与原因，行、响应和任务记录均只含各自的数据。 |

- 用含密钥、供应商地址或策略证据的错误分别走公开策略提前返回、敏感内容遮蔽、已取消请求和插件出口。即使夹带完整命中模板或伪造 metadata，也要保留原有安全响应/取消行为；公开响应、SSE、用户日志及复制文本都不出现被遮蔽的信息或附加原因。管理员受控诊断保持原有脱敏、截断和策略摘要。[公开错误过滤](../../../controller/kkai_public_error.go) · [插件图片出口](../../../controller/plugin_protocol_image.go)
- 验证服务端权限。使用同一用户两枚测试令牌、另一用户和管理员，直接请求 `/api/log/self`、`/api/log/token` 和 `/api/log/`。本人和 token 接口仅返回其授权范围，原始响应里也不能有 `admin_info.image_upstream_error`。跨用户、跨令牌、无权限请求不得取得他人的记录；有权的管理员查看脱敏字段，页面和导出/复制遵循同一权限。[日志路由](../../../router/api-router.go) · [日志读取](../../../controller/log.go)

同步实现以最终捕获的错误为准，测试应覆盖前端收到异常后采纳响应中 `data` 的分支。异步验收从接受任务后的真实 worker 入口进入，查看作品卡、详情和待核对提示。管理员权限与脱敏字段可在已有日志详情测试中复验。[同步入口](../../../controller/image_studio_relay.go) · [工作室客户端](../../../web/default/src/features/image-studio/api.ts) · [异步入口](../../../controller/image_studio_worker.go) · [日志详情测试](../../../web/default/src/features/usage-logs/components/__tests__/image-upstream-error.test.tsx)

## 并发、历史与语言

- 对所有新原因复用同一份结算基线。启用及避免触发细分提示两种情况下，记录渠道尝试次序、派发次数、账本金额、预扣、退款和已交付资产数。重复投递、相同幂等键并发、旧 worker 的过期 fence 都不能多派发、重复扣费、退款或覆盖新任务结果。已确认拒绝、本地额度不足、已派发未知和部分交付分别按原有凭证处理。仅在账本确认时展示已退费或未扣费。[幂等和扣费](../../../service/image_async_billing_test.go) · [恢复语义](../../../controller/image_studio_async_test.go)
- 构造旧记录、空值、旧英文、畸形或截断描述、无法识别的版本、接近字段容量上限的数据。完整且校验通过的描述可从任务恢复，超限、未知和损坏记录按现有状态与粗错误码显示。给 Zod 输入错误类型的 `params`、未来原因标识和未知版本。仅丢弃坏的可选描述，仍能展示 `data` 中的原任务、状态及图片；列表中的其他任务正常。同步无 `data` 的失败仍能读受控的公开消息。新旧前端及后端交叉读取时保留可理解的回退提示。成功、部分成功和恢复完成的记录按状态清除陈旧原因。旧日志缺字段时沿用原安全摘要。[存储字段](../../../model/image_studio.go) · [任务视图](../../../service/image_generations.go)
- 后端 API 用简中、繁中、英文验证用户语言、请求头和默认语言的优先级。网页将**同一条已保存的结构化历史记录**在中文、英文、日文之间切换，核对任务详情、日志摘要和复制结果中的文字、数字与参数；该语种未提供译文的键按已声明的英文回退处理。缺少结构化描述的旧任务/旧日志另走现有安全摘要或状态兜底，不从旧英文猜测新的原因。检查各受支持语言里的消息键及占位符集合、缺参模板、序号从 1 起、`PNG/JPEG/WebP` 译名、详情与复制内容。无设置入口的场景只展示工作室现有操作，原始 API 用户没有工作室任务时通过请求 ID 核对。[后端语言测试](../../../i18n/i18n_test.go) · [前端错误文案测试](../../../web/default/src/features/image-studio/image-generation-error.test.ts)

## 新手盲读演练（待执行）

实施后邀请未参与开发、不了解接口参数的体验者。提供测试页面或第三方工具实际能显示的一行 `error.message`，隐藏元数据，不解释术语、不提示按钮。每题请对方用自己的话说明发生了什么、下一步做什么，再在界面演示。只使用假任务，不发起计费请求。

| 场景 | 通过判据 |
| --- | --- |
| 风格被工具默认带入，第三方只显示一行错误，也没有风格控件 | 能说出工具带了不支持的风格设置，选择把提示与可见的请求编号交给工具客服；不反复修改描述、不寻找不存在的开关。 |
| 请求了不支持的返回方式，实际值是拼写错误，工具也没有返回格式选项 | 明白问题在结果返回方式，能找到可提供给客服的文字，不认定自己勾选过链接、不把 `b64_json` 当作需要输入的提示词。 |
| 当次提交有 3 张参考图，第 2 张格式不支持 | 能找出中间那张，在图片编辑器中另存为 JPG 或 PNG，只替换这一张并上传。只改文件名后缀不能算通过。 |
| 第 1 张图标记 PNG、内容是 JPEG，再展示同一原因但任务仍在核对 | 明白标记与内容不同，已确认失败时能演示更换原图。待核对时先查原任务。若界面显示核对截止时间，能说清该时间的意思。观察是否重复提交或据此推断扣费。 |

另给同一请求的两条记录：先有一次渠道失败，之后作品已生成。让体验者指出哪条只代表一次尝试、原图在哪里，以及出现问题时可以在哪里找到自己的请求编号。能打开已有作品且不会重新付费提交，才算通过。

记录每题第一次回答、实际点击位置、误读词及是否需要主持人提示。若误找设置、把截止时间当重试时间、重复提交或需讲解才懂，记录触发误解的原句，改写该入口文案，再请未看过修订的人重做对应场景。结果表在执行后填写，本稿尚无参与者实测结论。

## 实现后的最小验证

下列命令在仓库根执行。新 Go 用例统一以 `TestImageErrorDescription` 开头，实施者先确认报告确有新的正反例及入口用例运行。前端将新增断言放入所列的现有测试文件。若改动具体协议适配器，再运行该适配器的对应测试。本文档交付时未运行这些命令。

```sh
go test ./service -run '^(TestImageErrorDescription|TestClassifyImageGenerationErrorUsesStructuredDiagnostics|TestImageGenerationViewsExposeOnlyPublicErrors|TestImageStudioRateLimitProofRequiresMatchingGatewayResponse|TestImageAsyncErrorLogDiagnostics|TestImageAsyncUnknownErrorClassificationPreservesBillingAndFence|TestImageRateLimitRefundUsesOriginalFundingAtomically)'
go test ./controller -run '^(TestImageErrorDescription|TestKKAIPublicErrorSanitizesUnsafeUpstreamPayload|TestRelayStreamErrorAfterKeepAlive|TestImageStudioSubmissionFailureRefundsAndReplaysWithoutCallingProviderAgain|TestImageAsyncWorkerEditExecutesAndArchivesExactlyOnce|TestImageAsyncWorkerPreservesRecoveryBudgetAndRefundsUnknownAfterDeadline|TestImageStudioPartialArchiveChargesOnlyReadyAsset)'
go test ./i18n -run '^(TestLocalesRenderEveryKey|TestBackendMessageLanguage)$'
(cd web/default && bun run test src/features/image-studio/image-generation-error.test.ts src/features/image-studio/api.test.ts src/features/image-studio/components/image-creation-results.test.tsx src/features/usage-logs/components/__tests__/image-upstream-error.test.tsx)
```

## 2026-12-05 本地实施验证

四个原因已接入公开 API、工作室与使用日志。交叉审查后补了结果待核对时的外层提示、旧任务的语言回退、已知 GIF 的显示、普通 429 与已确认未受理的区别。下列验证使用本地数据。单项通过及修订后的复验结果与上面的计划分开记录。

在仓库根执行的后端定向命令均通过。

```sh
go test ./service ./controller -run '^(TestImageErrorDescription|TestImageStudioBatchKeepsExistingChannelFailover|TestImageAsyncWorkerPreservesRecoveryBudgetAndRefundsUnknownAfterDeadline|TestImageStudioPartialArchiveChargesOnlyReadyAsset|TestImageRateLimitRefundUsesOriginalFundingAtomically|TestImageAsyncErrorLogDiagnostics)'
go test ./controller -run '^(TestImageErrorDescription(APIAndStream|PublicPrecedence|PluginDataRedaction)|TestKKAIPublicErrorSanitizesUnsafeUpstreamPayload|TestRelayStreamErrorAfterKeepAlive|TestPluginProtocolImagePoll)$'
go test ./controller ./service -run '^(TestImageErrorDescriptionStudioSync|TestImageErrorDescriptionAsyncReconciliation|TestImageErrorDescriptionStoredFormat|TestImageAsyncWorkerPolicyRejectionRefundsWithoutResubmitting|TestImageStudioSubmissionFailureRefundsAndReplaysWithoutCallingProviderAgain|TestImageAsyncUnknownErrorClassificationPreservesBillingAndFence|TestPrepareImageStudioEditSubmitValidatesAndRebuildsOrderedMultipart)$'
go test ./service -run '^(TestImageErrorDescriptionGatewayValidation|TestImageStudioRateLimitProofRequiresMatchingGatewayResponse|TestSyncImageGatewayRetryAfter)$'
go test ./model -run '^(TestLogOtherStructuredContentSurvivesAccountingOutbox|TestLogProjectionProtectsTenantPricingAndStreamDiagnostics)$'
go test ./i18n -run '^(TestLocalesRenderEveryKey|TestBackendMessageLanguage)$'
git diff --check
```

在 `web/default` 用 zsh 执行以下工作室测试。首轮五个文件共 121 例通过，新增两例后分别复验表单与详情，累计覆盖 123 个用例。日志两文件共 38 例，首轮通过 37 例。新增的切换语言用例起初仍在检查页面刷新前的按钮，修正为读取当前界面后，该用例复验通过。

```sh
bun run test src/features/image-studio/{api.test.ts,image-generation-error.test.ts,components/image-generation-card.test.tsx,components/image-creation-results.test.tsx,components/image-composer.test.tsx}
bun run test src/features/image-studio/components/image-composer.test.tsx
bun run test src/features/image-studio/components/image-generation-card.test.tsx
bun run test src/features/usage-logs/components/__tests__/{detail-preview,image-upstream-error}.test.tsx
bun run test src/features/usage-logs/components/__tests__/detail-preview.test.tsx -t 'an image attempt shows'
```

改动的前端文件通过定向类型检查与 lint。七种网页语言的新增键、占位符已核对。中文错误提示组件另以 360 和 768 像素宽度观察换行和消息顺序。

```zsh
studioFiles=(src/features/image-studio/{api.test.ts,image-generation-error.test.ts,image-generation-error.ts,types.ts,schemas.ts,components/image-generation-card.test.tsx,components/image-creation-results.test.tsx,components/image-composer.test.tsx,components/image-composer.tsx,components/image-generation-details.tsx,components/image-generation-notice.tsx,components/image-reference-field.tsx,components/image-request-id.tsx,components/image-creation-results.tsx})
bun check -p tsconfig.app.json src/test-setup.ts ${studioFiles[@]}
bun x --no-install oxlint -c .oxlintrc.json ${studioFiles[@]}
bun check -p tsconfig.app.json src/test-setup.ts src/features/usage-logs/components/__tests__/detail-preview.test.tsx
bun x --no-install oxlint -c .oxlintrc.json src/features/usage-logs/components/__tests__/detail-preview.test.tsx
```

全量套件此次跳过。真实用户盲读、真实设备读屏与线上业务验收仍待执行。
