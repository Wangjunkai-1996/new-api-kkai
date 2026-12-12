# 图片工作室参考图上传验收

本页包含已批准原型对应的验收矩阵，以及本地实现的验证记录。

## 验收夹具

- 同一隔离环境准备支持异步编辑的模型、仅支持同步编辑的模型和一个已有成品的普通账号。第二个模拟账号用于验证取消及账号隔离。图片夹具包括三个不同内容、一个字节相同但异名的副本、一个声明有效 MIME 的坏图、空文件及字节边界。
- Vitest 用可控 Promise、模拟时钟和固定 multipart 响应推进阶段。上传回归保留真实上传函数和 Uppy，仅替换网络传输。浏览器运行本地 default 前端，通过文件选择器和模拟上传端点验证。百分比来自浏览器字节事件或测试注入的受控上传事件。需要验证浏览器真实进度时让本地测试上传端点限速读取 PUT 请求体。只延迟响应的拦截器适合控制阶段和记录请求，无法模拟逐步送达的文件字节。
- 从模型能力取限制，分别测张数、单图和总字节上限及上限加一。另保留原型的 2 / 8 双图夹具用来对照布局。

## 验收矩阵

| 编号 | 操作和条件 | 预期结果 | 证据与主责 |
| --- | --- | --- | --- |
| AC01 | 从空状态选图，停在一张可用、另一张到 42% 的状态，再走完上传。 | 计数区分「已添加 2 / 8」和「1 张可用」。每行有序号、缩略图、文件名和状态。首选时及时显示「正在准备」，控制请求等待期间无百分比，收到有效字节事件才显示「上传中 · 42%」和进度条。最后一个分片确认后进入「已上传，正在校验」，complete 和后端校验的等待期间都只显示阶段文案，服务端确认后显示「可用」。格式提示和上移、下移、移除入口与原型对应。 | RTL 状态断言和桌面截图，前端和产品 |
| AC02 | 在有、无提示词两种情况下选图。准备、上传、校验时继续输入和选择历史结果，最后提交。 | 参考图状态留在左侧。右侧保留当前作品及其可用操作，提交计时保持未启动。全图可用、提示词及参数有效且当前估价可用才启用「开始编辑」。提交后右侧显示「正在提交编辑任务」，随后进入既有生成和显影流程。 | 页面行为和网络时序，前端和 QA |
| AC03 | A 的第一片已确认，第二片保持在途。分别追加 B、排序 A/B、移除 B。另测直接删除准备中、上传中和校验中的 A。 | 保留图的进度与在途任务连续，已确认分片无新 PUT，追加或排序不会重新预约 A。调序更新序号和提交顺序。删除只停止被删除素材的本地操作，迟到响应无法复活，其他图继续完成。 | 上传 hook 可控网络测试和浏览器分片日志，前端 |
| AC04 | 同次选择异名同内容图，再跨次选择同内容副本。加入合法新图与重复图的混选，覆盖已有 7 / 8 时同时选 1 张重复图和 1 张新图，以及去重后仍超限。另测同名不同内容。 | 相同内容只占一行、产生一个上传任务和一个素材 ID，显示「这张图已添加」。合法新图在去重后继续，计入 8 / 8。去重后仍超限的添加批次按既有预检原子拒绝，已有素材的顺序和进度保持。同名不同内容分别校验。 | 分片 PUT 计数与估价 ID，前端 |
| AC05 | 输入不支持的 MIME、空文件、各项限制边界。另为 MIME 合规的坏图返回明确的不可恢复校验失败。 | 本地拒绝的文件不创建上传会话，已有图片可继续。坏图显示行级原因和「更换图片」，替换保留其他参考图、提示词及既有输出设置。数量或字节提示按当前能力展示。 | 边界表驱动测试、行状态及请求约束，前端和 QA |
| AC06 | 分片中断后点「继续上传」。单独模拟 complete 响应丢失而服务端已接受、校验超时和短暂状态查询失败。 | 有效会话只补存储端未确认的分片。complete 已接受时按服务端状态收敛。校验超时显示「校验暂未完成」和「重新检查」，只查该素材状态。不因单张失败停止其余图片上传或校验。 | Uppy 与 API 响应夹具、逐素材请求序列，前端 |
| AC07 | 在报价前或报价后、任务接受前，让本地参考资产过期或进入终态。另测只有历史素材 ID 的情况。 | 过期资产退出可用集合，旧估价失效。有原始 File 时按行给恢复入口，终态会话需要新会话的场景一次恢复操作即可取得新会话。恢复后按当前素材集合重新估价。无原文件时按既有历史素材规则提示重新选择参考图。 | 过期响应、恢复后的 ID 及估价断言，前后端 |
| AC08 | 两批文件并发准备。试调序、移除并重选同一图、换模型后切回、切生成模式、换账号或离开页面，随后放行旧请求。上传中切换界面语言。 | 迟到的摘要、上传和校验响应不能恢复旧行，也不能写入新作用域。文件预览与本地操作随作用域释放。重选同内容按当前会话状态恢复，只有新行能采纳结果。语言切换只重译状态。 | hook 竞态测试和账号、模型切换测试，前端 |
| AC09 | 图片可用后调序、移除或替换。延迟旧报价，模拟估价过期后变价、提交响应丢失、双击提交、刷新和回执查询。 | 估价及提交绑定相同的有序素材、提示词和参数。迟到估价不得启用提交，变价沿既有流程重新确认。已接受任务用回执恢复，结果未知时提示检查。确认可重试后沿用现行提交幂等流程。上传恢复不创建任务或计费，重复操作至多接受一个任务。 | 请求快照、回执、任务及扣费证据，前后端 |
| AC10 | 复用历史编辑的有效素材、删除历史项、换新整组，验证失效和不兼容素材。从作品点「编辑此图」，分别取消、确认替换或模拟源图读取失败及迟到。 | 可复用的历史素材沿既有顺序传 ID，零文件 PUT。取消或读取失败时保留草稿。确认后通过既有授权源图路径进入参考图区，保持既有提示词、尺寸和模型规则。准备和上传反馈在左侧，右侧仍是当前作品，直到用户主动提交。 | Composer、源图和页面回归，前端和 QA |
| AC11 | 使用同步兼容模型编辑一张及多张图，再切回异步触发估价失败。另测文生图。 | 同步选图仅本地准备，估价发有序摘要，点击编辑才发一次 multipart 文件体和既有字段。异步报价失败保留异步路径的错误提示。文生图沿既有估价及提交路径，选图组件不产生上传会话。 | API 和 Composer 回归、请求记录，前端和 QA |
| AC12 | 检查 1440、1024、390、320 CSS px 及工作台单栏切换两侧。分别查看深浅主题、长文件名、长译文、键盘及减少动态。验证未生成过作品时的右侧空态，并以触屏模拟检查最长译文。 | 工作台沿用现有宽屏双栏、窄屏单栏和组件样式。空、上传、校验、失败和可用五态可与批准稿逐项对照。未生成过作品时，参考图准备、上传或校验期间持续显示右侧已有空态。窄屏长文案自然换行，避免遮挡进度、恢复按钮和行操作，无横向溢出，触屏目标沿用 44px 规则。键盘可操作全部行控件，移除和调序后焦点可追踪。读屏识别行、阶段和进度，礼貌播报阶段变化。应用页面只显示实际业务控件。 | 浏览器截图、键盘、无障碍树和翻译核对，产品和 QA |

## 浏览器网络断言

- 异步路径选图后先出现 `POST /api/image-studio/uploads` 元数据请求。列片、签名、complete 和状态查询传控制信息。原图字节只通过对象存储的分片 PUT 发送。估价 `POST /api/image-studio/generations/quote` 和创建 `POST /api/image-studio/generations` 均为 JSON，其中 `asset_ids` 顺序与参考图一致。「开始编辑」前没有创建任务的 POST。
- 按素材及分片号统计 PUT、取消和完成，确认追加或排序不取消保留图、去重不发第二组 PUT、断点恢复跳过已确认分片、校验恢复只查询状态。同步兼容路径分别检查 `POST /pg/images/edits/quote` 的摘要及 `POST /pg/images/edits` 的 multipart 文件字段和顺序。
- 在通过本地校验的两图批次中，延迟 B 的会话响应，确认已取得会话的 A 可以发出首个分片。多图并行时记录实际在途 PUT 数，核对现有分片并发上限。超过单次原始选择限制的批次保留已有图片，且未发新增会话请求。
- 如需评估提速，分别记录选图到首个 PUT、最后分片到素材可用、点编辑到收到任务响应。模拟耗时标明夹具条件。验收记录保留方法、脱敏路径、字节数、事件时间及请求计数，去除签名查询、Cookie、令牌及私有内容。

## 实现后的定向验证

结果区现有测试将人为 42% 传给右侧并断言上传遮罩。实现时更新为上传期间仍保留既有结果，并将进度断言移到真实参考图组件。保留原测试中的站点币种断言。Composer 的现有 mock 可验证接线，真实上传进度、重复 PUT 和取消需要分别由 hook、组件或浏览器集成覆盖。 [结果区测试](../../../web/default/src/features/image-studio/components/image-creation-results.test.tsx#L686) · [Composer 测试](../../../web/default/src/features/image-studio/components/image-composer.test.tsx) · [上传测试](../../../web/default/src/features/image-studio/image-upload.test.ts)

以下在 `web/default` 执行。测试列表当前均存在。如另建参考图组件或直传 hook 的测试文件，将新文件显式加入同一组。Lint 参数按实际改动的 TS 和 TSX 补齐。类型检查覆盖图片工作室及其导入。

```sh
bun run test \
  src/features/image-studio/image-upload.test.ts \
  src/features/image-studio/image-reference-metadata.test.ts \
  src/features/image-studio/hooks/use-image-references.test.ts \
  src/features/image-studio/hooks/use-image-edit-references.test.ts \
  src/features/image-studio/components/image-reference-field.test.tsx \
  src/features/image-studio/components/image-composer.test.tsx \
  src/features/image-studio/components/image-creation-results.test.tsx \
  src/features/image-studio/components/image-submission-recovery.test.tsx \
  src/features/image-studio/image-create-page.test.tsx \
  src/features/image-studio/image-output-reference.test.ts \
  src/features/image-studio/api.test.ts

# zsh，从当前改动中取参与检查的 TypeScript 文件，并加上新测试。
paths=(${(f)"$(git diff --name-only --relative -- src/features/image-studio | rg '\.tsx?$')"} src/features/image-studio/components/image-reference-field.test.tsx)
bun run oxlint -c .oxlintrc.json "${paths[@]}"

bun check -p tsconfig.app.json src/features/image-studio
```

逐一核对新增或替换的翻译键、插值和复数。检查现有 `en`、`zh`、`zh-TW`、`fr`、`ru`、`ja`、`vi` 中有对应翻译，页面无键名裸露。用最长文案复验 320 CSS px 的折行。 [Locale 文件](../../../web/default/src/i18n/locales) · [前端规范](../../../web/default/AGENTS.md)

后端契约另有改动时，从仓库根目录按影响执行对应过滤命令。上传状态和契约对应第一条，报价和任务接收对应第二条。新增后端回归覆盖所改契约，可复用现有隔离数据库夹具。

```sh
go test ./service -run '^TestImageUpload(CreateReplayAndOwnership|CompleteFreezesManifestAndDoesNotReadObject|ValidationAndLostCompleteResponseRecovery|ValidatorCannotPublishChangedContentOrReviveAbortedAsset|CleanupProtectsReferencesAndFinishesAfterLateObjectSweep|SignatureBindsExactLengthWithoutBrowserForbiddenHeaders)$' -count=1
go test ./controller -run '^TestImageAsync(AcceptanceRollbackLeavesNoReservationOrDebit|ReplayPrecedesQuoteTokenAssetAndFeatureValidation|WorkerEditExecutesAndArchivesExactlyOnce)$' -count=1
```

## 签收

QA 按用例记录环境、版本、实际结果、定向命令或截图路径及缺口。产品核对 AC01、AC02、AC12 的原型一致性，前端核对操作与网络证据，后端复核素材 ID、续传及幂等契约。上传中断影响其他图片、同一分片无故重传、未就绪素材可提交、旧报价或回执造成重复任务、切换账号露出旧素材均阻断签收。记录全量验证是否运行，并核对未覆盖原因。


## 本地实现验证记录

- 11 个定向测试文件共 173 项。首次执行有 172 项通过，1 项因测试模型缺少两张参考图的能力声明而超时。补齐夹具后，Composer 与参考图组件复验 68 项全部通过。另执行图片工作室定向类型检查、改动文件 Lint、七语言同步及 `git diff --check`，均通过。
- 桌面 Chrome 1440 CSS px 用本地接口夹具和实际浏览器 PUT 验证。B 的预约暂停时 A 已发出 PUT。在限速传输 B 的实际请求体期间观察到行内百分比。两张图各发送一次原图，重复内容未增加 PUT，调序后报价及唯一一次任务创建都使用 `[42, 41]`。上传与服务端校验期间保留此前作品。
- 触屏 Chrome 在 390 CSS px 复验单图中断、继续上传、校验失败和更换入口。继续上传期间只恢复对应参考图。390 与 320 CSS px 检查横向溢出，恢复按钮高度达到 44 px。
- 全量套件未运行。线上对象存储和真实网络延迟未测。浅色、多桌面宽度、长译文及读屏实机尚未逐项验收。

```sh
# 从 web/default 运行的复验及语言同步
bun run test src/features/image-studio/components/image-composer.test.tsx src/features/image-studio/components/image-reference-field.test.tsx
bun run i18n:sync
git diff --check
```
