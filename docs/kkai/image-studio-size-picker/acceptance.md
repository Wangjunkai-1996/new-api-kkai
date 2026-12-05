# 尺寸弹窗验收

验收入口为本地默认主题的「图片工作室 → 创作 → 输出设置 → 分辨率预设」（`/image-studio/create`）。用测试模型和模拟报价、提交响应完成业务回归。设计对照材料为同目录的[可操作原型](./index.html)、[桌面稿](./desktop.png)、[手机稿](./mobile.png)和[参考插画](./harvest.webp)。

## 对齐设计稿

已有证据为独立原型在桌面 Chrome 上的验收。7 种画幅缩略图和 10 个预设均使用这幅 1536 × 1024 插画。原型的 10 个预设已核对画布像素尺寸和非空内容，也验过自定义输入、交换、应用、Esc 以及 390 和 320 CSS px 宽度。产品可共用一份 WebP 并用 CSS 裁切，验收看最终构图、像素标注和真实表单值。下列场景待产品实现后单独记录。

| 对照视图 | 操作与通过条件 |
| --- | --- |
| 桌面基准 | 1056 × 660 CSS px、缩放 100%、DPR 1.5、深色主题，打开 16:9 的 3840 × 2160。与 1584 × 990 桌面稿并排，对齐左侧画面与标尺、右侧选项、底部摘要及按钮。横幅里女孩的脸、远山和右下的小狗可辨。 |
| 手机基准 | 390 × 750 CSS px、DPR 1.5，打开 9:16 的 2160 × 3840，与 585 × 1125 手机稿并排。预览在选项上方、面部完整且保留菜篮，底部操作条可达。另在 320 × 568 输入自定义值、触发错误并滚动确认。真实软键盘展开后仍可编辑、取消和应用。 |
| 画幅切换 | 用有完整预设的测试模型依次点击 3:2 → 16:9 → 1:1 → 9:16，再快速切回 16:9。3:2 完整展示插画。其余取景按各自画幅裁切，人物比例自然。对照每张卡片与大图中面部、菜篮、狗的位置，确认同一比例取景一致。停止点击后，大图、勾选、标尺和底部摘要对应最后一次选择。 |
| 档位与动效 | 同一画幅从 2K 切 4K 时只更新尺寸和选中项，原取景范围稳定。横竖切换录制一段，画框约 240 ms 到位，输入可连续操作。启用系统减少动态后立即定位。680 CSS px 为底部面板，681 CSS px 为居中弹窗，两侧临界宽度都能读到标尺和完整按钮。 |

下表是视觉对照模型的输入数据。逐格选择时检查缩略图、大图的实际宽高比、横纵标尺、输出摘要，以及点击应用后表单中的精确像素值。4K 示例源自同一张插画重采样。

| 画幅 | 档位与目标像素（宽 × 高） |
| --- | --- |
| 1:1 | 1K 1024 × 1024，2K 2048 × 2048 |
| 4:3 | 2K 2048 × 1536 |
| 3:2 | 2K 1536 × 1024 |
| 16:9 | 2K 2048 × 1152，4K 3840 × 2160 |
| 3:4 | 2K 1536 × 2048 |
| 2:3 | 2K 1024 × 1536 |
| 9:16 | 2K 1152 × 2048，4K 2160 × 3840 |

## 功能与数据回归

| 场景 | 操作与通过条件 |
| --- | --- |
| 选择事务 | 先记下已选尺寸和报价。打开、试选两个画幅、改自定义值。表单值、已保存草稿和报价请求保持一致。分别用取消、关闭、Esc、点击遮罩退出，再打开时还原已提交值。点击应用后只写一次当前模型声明的字段，例如 `parameters.dimensions = "2160x3840"`。旧报价随尺寸变化失效，生成按钮等待新报价。 |
| 模型规格 | 用只支持两个预设、支持自定义、无尺寸字段三种模型分别打开。选项与模型声明一一对应。自定义入口仅在模型配置了 `custom_size` 时出现，无尺寸字段时隐藏整个入口。补入模型声明的非标准比例及两个同标签的像素选项，均能按原值选择。若模型声明合法的非像素选项，能按原标签和原值选回，不展示虚构的取景和标尺。 |
| 自定义合法值 | 在 `step=16`、`max_edge=3840`、总像素 655360–8294400、长短边比上限 3 的测试模型上，输入 1600 × 1024、交换为 1024 × 1600 并应用。另试 1024 × 640（最小面积）、3840 × 2160（最大面积）、3072 × 1024（最大长短边比），边界均可应用。 |
| 自定义非法值 | 分别输入半空、0、负数、小数，以及 2049 × 1536（步长）、3856 × 2048（单边）、1024 × 624（面积太小）、3840 × 2176（面积太大）、3088 × 1024（过长）。出现可理解的字段反馈，应用禁用，已提交值保留。改为合法尺寸后，提示消失且能应用。换用限制更严的模型重新验证。 |
| 空值、旧值与换模型 | 必填为空时可打开修正，选填未指定时保留省略字段的语义。旧草稿中已停用的尺寸仍可识别并修正。换到不兼容模型时保留原值并按现有规则阻止报价与生成。兼容模型使用其当前参数键。弹窗打开期间外部模型、规格或已提交值被替换后，应用操作不能覆盖新的表单状态。 |
| 与创作流程联动 | 在提示词中写入明确尺寸，打开弹窗核对选中值。应用不同尺寸，再改不含新尺寸的普通文字，手选值应保留。之后输入新的明确尺寸，应按现有解析逻辑更新。在生成与编辑模式分别核对模拟报价和提交的像素字符串，质量、数量、参考图与提示词也要与应用前的设置一致。选尺寸、交换和取消均不会发出生成或上传请求。 |
| 提交中与作品库 | 提交期间尺寸入口禁用。恢复后打开看到当前任务对应的表单值。作品库的「重新生成」面板回填原尺寸，取消后返回原任务。弹窗中的插画仅用于说明画幅。反复试选后检查结果区和编辑参考图仍属于原任务。 |
| 异常与无障碍 | 模拟示例图慢载、加载失败，仍可通过文字选择并应用合法尺寸。用键盘打开、选择、切换档位、输入宽高并按 Esc，焦点留在弹窗内并在关闭后回到入口。用读屏软件核对弹窗标题、选中项、宽高和错误提示，标尺装饰不重复播报。对浅色和深色主题、中文及较长译文核对文字、焦点环和选中态。 |

## 定向验证

实现阶段从 `web/default/` 运行以下命令。第一组覆盖真实参数校验、尺寸字段及其相邻分组。第二组按现有用例名称筛选报价、提示词与跨模型回归。改版时将旧的原生下拉框操作改为实际的「打开 → 试选 → 应用」，保留字段名、参数值和报价请求断言，并在尺寸字段的测试中补上「取消不写入」。

```sh
bun run test src/features/image-studio/image-parameters.test.ts src/features/image-studio/components/image-resolution-field.test.tsx
bun run test src/features/image-studio/components/image-composer.test.tsx -t 'prompt dimensions|workbench estimate|selected size across|rejected dimensions'
```

用浏览器在本地创作页完成视觉矩阵。交付时附与基准同视口的横幅和竖幅截图、横竖切换短录屏，写明设备或模拟视口、减少动态设置、命令返回结果与未覆盖环境。软键盘和屏幕阅读器须注明实际使用的设备和软件。

## 本地实现验收 · 2026-12-05

在本机 Chrome 加载真实的 `ImageCreatePage`、表单、翻译与主题样式，使用测试账号状态、本地模型夹具与模拟报价接口。在中文深色主题下，桌面 1056 × 660、手机 390 × 750 两个视口共比对 22 组几何数据。弹窗、标题、主体、预览板、底板、取景框、画幅网格及卡片、分辨率网格及卡片、页脚的位置和大小在取整到 CSS 像素后均与对应原型一致。[桌面截图](./implementation/desktop.png) · [手机截图](./implementation/mobile.png) · [原速切换录屏](./implementation/switch.mp4)

- 逐一切换 7 种画幅、10 个预设，核对素材地址、取景锚点、卡片外框比例、大图比例和宽高标注。实际表单从横幅切换到竖幅，试选期间只有初始报价，应用后新报价收到 `parameters.dimensions = "1152x2048"`。已验证自定义输入、越界、宽高交换、Esc、遮罩取消和焦点恢复。
- 在 320、390、680、681 CSS px 及桌面宽度检查按钮可达和横向溢出，覆盖浅色、深色、减少动态及插画请求失败。俄语 320px 视口模拟键盘将可视区域缩至 380px，页脚底部随之移到 380px，键盘仍可从自定义输入导航到按钮。
- 两组定向 Vitest 分别通过 17 项和 14 项。定向 TypeScript、lint、格式、国际化同步和 diff 检查均通过。手机通过桌面 Chrome 模拟，真机软键盘与读屏听测待验。本次跳过全量测试。

下列命令在 `web/default/` 执行。浏览器实测使用本机临时夹具，页面测试数据及可复核的操作步骤见上文。

```sh
bun run test src/features/image-studio/image-parameters.test.ts src/features/image-studio/components/image-resolution-field.test.tsx
bun run test src/features/image-studio/components/image-composer.test.tsx -t 'prompt dimensions|workbench estimate|selected size across|rejected dimensions|opens an output directly|preserves the edit draft on cancellation|parameter-only edits'
bun check -p tsconfig.app.json src/env.d.ts src/features/image-studio/components/{image-resolution-field.test.tsx,image-composer.test.tsx}
bunx --no-install oxlint -c .oxlintrc.json src/features/image-studio/{image-size-options.ts,image-parameters.ts,components/{image-custom-size-inputs.tsx,image-size-dialog.tsx,image-size-preview.tsx,image-resolution-field.tsx,image-composer.tsx,image-resolution-field.test.tsx,image-composer.test.tsx}}
bunx --no-install oxfmt --check src/features/image-studio/{image-size-options.ts,image-parameters.ts,components/{image-custom-size-inputs.tsx,image-size-dialog.tsx,image-size-preview.tsx,image-size-picker.css,image-resolution-field.tsx,image-resolution-field.test.tsx,image-composer.test.tsx}} src/styles/image-create.css
bun run i18n:sync
git diff --check
```
