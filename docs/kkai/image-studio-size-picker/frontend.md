# 图片工作室尺寸弹窗 · 前端集成

> 本文是前端实现文档。视觉 token、布局、裁切锚点和动效以 [视觉设计稿](design.md) 为准，浏览器回归矩阵和通过标准以 [验收计划](acceptance.md) 为准。

## 挂载位置

在默认主题的 `/image-studio/create`，用户从「输出设置 → 分辨率预设」打开弹窗。生成和编辑共用一个字段。入口保留当前尺寸、表单错误以及提示词识别尺寸后的高亮。实际图片继续由创作结果区管理，尺寸示意图只用于取景比较。[创作页](../../../web/default/src/features/image-studio/image-create-page.tsx) · [ImageComposer](../../../web/default/src/features/image-studio/components/image-composer.tsx)

| 位置 | 开发处理 |
| --- | --- |
| 工作台的 `ImageResolutionField` | 在已有 React Hook Form `Controller` 内接入触发器，保留 `control`、`profile`、`disabled`、`appliedSize`。用现有 Base UI Dialog 承载桌面弹窗与手机底部面板。 |
| 作品库「再次生成」 | `ImageRegenerationSheet` 调用普通样式的 composer，尺寸由 `ImageParameterFields` 渲染。此入口作为历史设置与提交兼容回归。 |
| 管理页、Classic | 管理页负责编辑模型规格。当前 Classic 源码中未找到对应图片工作室创作入口。此次组件归属 `web/default`。 |

字段、通用参数和作品库抽屉分别由下列文件维护。[尺寸字段](../../../web/default/src/features/image-studio/components/image-resolution-field.tsx) · [通用参数](../../../web/default/src/features/image-studio/components/image-parameter-fields.tsx) · [再次生成](../../../web/default/src/features/image-studio/components/image-regeneration-sheet.tsx) · [Dialog](../../../web/default/src/components/ui/dialog.tsx)

## 从模型规格生成选项

`useImageModels` 通过 `GET /api/image-studio/models` 提供当前 token 可用的模型。沿用 `getImageSizeParameter(profile)`，仅在模型存在 `request_key === 'size'` 的 select 时渲染。选项类型只有 `{ value, label }`，规格另含 `required` 和可选的 `custom_size`。表单路径为 `parameters.${parameter.key}`，如配置 `key = dimensions` 时，选择预设应写入 `parameters.dimensions = '2048x1152'`。[模型类型](../../../web/default/src/features/image-studio/types.ts) · [模型接口](../../../web/default/src/features/image-studio/api.ts) · [字段识别与校验](../../../web/default/src/features/image-studio/image-parameters.ts)

1. 可解析为正安全整数宽高的标准 `WxH` 值按最大公约数约分并分组。按设计稿顺序显示模型声明的 1:1、4:3、3:2、16:9、3:4、2:3、9:16，其余可解析比例按首次出现顺序接在其后。分辨率卡片提交原始 `option.value`。设计稿的七种比例、十个尺寸是验收配置。对只有两个预设的真实模型，只显示这两个预设所覆盖的画幅和分辨率。
2. `2K | 16:9 landscape` 等带明确档位的标签可提取开头的档名，宽高取自 value。标签没有可识别的档位时展示模型原标签及真实像素。同档名的不同尺寸使用原始 value 作为选中依据。切换比例时优先保留可匹配的档位，无法匹配则使用目标分组的首个配置选项。费率和价格由已有报价流程决定。[管理端的档位标签示例](../../../web/default/src/features/image-studio/admin/image-admin-forms.test.ts)
3. 模型声明的非像素值（如 `auto`）提供可选的文字项，沿用配置标签。选中时省略无法确定的预览和像素标尺。表单初始空值显示「请选择」；可选参数可以清空，沿用解析器省略该键的行为。必填字段须选择有效值才能应用。
4. 仅当 `profile.specification.custom_size` 存在时显示「自定义」。约束来自该模型的 `step`、`max_edge`、`min_pixels`、`max_pixels` 和 `max_aspect_ratio`。预设按配置精确匹配，自定义组装小写 ASCII `x` 分隔的规范串，例如 `1600x1024`。沿用 `validateImageParameterValue` 和 `isValidImageCustomSize` 的语义；若需细分错误原因，在同一校验模块集中计算，让既有布尔校验与新提示使用同一判定。展示用乘号 `×`。

进入自定义时，从弹窗内选中的像素尺寸填入宽高；若当前是空值或模型的非像素选项，先留空，待两边都合法时显示取景。确认前保留用户输入的两边文字。关闭后重新打开以表单值匹配选项，同一像素值命中预设时可重新显示对应预设。

服务端同样先匹配已声明选项，再校验允许的自定义尺寸。此交互使用现有模型规格、请求和响应。[后端模型校验](../../../service/image_model_spec.go)

## 选择、应用与恢复

| 事件 | 本地预览与表单 |
| --- | --- |
| 打开 | 从当前字段值创建一次临时选择。命中预设时选中对应卡片，合法自定义值回填宽高，空值保留待选态。默认来自当前表单，原型初始的 16:9／4K 只是截图状态。 |
| 选比例、换档、输入或交换宽高 | 仅更新弹窗本地值。宽高输入暂存字符串，允许用户先删空一边再输入。有效时同步裁切及标尺，无效时给出字段内原因，隐藏无效预览，禁用应用；交换要求两边均为可解析的正整数。 |
| 应用 | 以当前模型规格再次校验，成功才一次写入目标字段并关窗。所有内部操作按钮设为 `type="button"`，避免触发外层生成表单。应用后，入口、当前尺寸、已有的草稿与报价订阅读同一字段。 |
| 取消、右上关闭、Esc、点遮罩 | 丢弃临时值并恢复触发器焦点。验证已确认尺寸和生成请求参数均保留打开前的值。 |
| 模型、规格版本或表单值被外部替换 | 弹窗打开时若编辑基准发生变化，撤销这次临时选择。重新打开时读最新字段，避免把旧模型的草稿写进新参数键。提交、载入设置等已有禁用期覆盖触发器及 portal 内的应用按钮。 |
| 历史尺寸失效 | 保留原值用于用户核对，标明不可用，允许挑选当前模型支持的替代值。合法但未列入预设的自定义值按当前规格回填。 |

提示词解析、模型切换、样例载入、恢复草稿和重用历史均沿用 composer 的 `setValue`／`reset`。显式输入的尺寸可能与新模型不兼容，原值应交给现有校验。应用新尺寸后走已有的参数解析、400 ms 报价防抖及请求指纹比对；浏览或放弃弹窗草稿不会产生尺寸变更报价。编辑用的参考素材、数量、提示词和各模式参数由原表单负责。[表单初值与回填](../../../web/default/src/features/image-studio/image-domain.ts) · [提示词尺寸解析](../../../web/default/src/features/image-studio/image-prompt-size.ts) · [表单校验](../../../web/default/src/features/image-studio/hooks/use-image-composer-schema.ts)

## 图像、样式与无障碍

- 使用已确认的 1536 × 1024 WebP。实现时将该资源放入前端资产目录并通过模块导入，随 Rsbuild 的资源前缀发布。弹窗打开时才挂载预览，所有缩略图和大图复用同一 URL。素材加载失败时仍可凭比例外框、数值和选中标记完成操作。[参考素材](harvest.webp) · [资源前缀](../../../web/default/rsbuild.config.ts)
- 输出宽高只决定裁切框比例、标尺与最终表单值。可用 CSS `aspect-ratio`、`object-fit: cover` 及同一裁切锚点还原原型；缩略图和大图的取景边界一致。可见预览按屏幕区域绘制，避免每次切换档位或键入数字都分配 4K 位图。桌面与手机复用同一份临时选择。比例、标尺、方向及校验由当前选择派生。[交互稿](index.html) · [原型计算](picker.js)
- Dialog 的内容通过 portal 挂载。弹窗与遮罩样式使用该组件自己的作用域，颜色取当前主题变量，检查明暗主题。默认 Dialog 的关闭文字是英文，尺寸弹窗提供带本地化名称的唯一关闭按钮。宽度较小、软键盘展开或翻译较长时，主体可滚动，用户仍可触达确认和取消。[项目 Dialog](../../../web/default/src/components/ui/dialog.tsx)
- 触发器关联可见标签与表单错误并接收 `field.ref`、`field.onBlur`；弹窗关联标题，打开后焦点在弹窗内。每组选择暴露组名、唯一选中状态及可读的画幅或档位与像素。使用键盘可完成选择与应用，焦点轮廓在选中态仍可辨；采用 radio 语义时支持方向键。宽、高、交换与关闭有独立名称。标尺和缩略图作装饰，结果摘要集中播报，错误关联输入；系统减少动态效果时直接切换构图。
- 在组件使用 `useTranslation`，复用 Width、Height、Swap width and height 等现有键。新增界面文字、状态、读屏名称及动态错误都覆盖 en、zh、fr、ja、ru、vi 六种语言并依项目流程同步。后台配置的选项标签按原文渲染，选中与提交以配置的原始 `value` 为准。[前端约定](../../../web/default/AGENTS.md) · [国际化工作流](../../../.agents/skills/i18n-translate/SKILL.md)

## 交付评审

先更新现有尺寸字段测试中「立即改表单」和原生下拉的操作，验证选择前后提交值、取消原值、模型能力和历史兼容。复用现有 composer 用例测提示词、模型切换、报价与提交，针对新交互补足临时选择与外部回填冲突的断言。用浏览器对照桌面横幅与手机竖幅，核对每个选项的大图构图、真实尺寸标注、弱网占位、焦点和低动态模式。组件测试以操作和最终字段值为准。[字段测试](../../../web/default/src/features/image-studio/components/image-resolution-field.test.tsx) · [表单集成测试](../../../web/default/src/features/image-studio/components/image-composer.test.tsx) · [桌面稿](desktop.png) · [手机稿](mobile.png)
