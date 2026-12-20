# 分组选择器开发说明

适用于默认主题的[抽屉单选](api-key-custom-group-preview.html#edit)、[列表快捷切换](api-key-custom-group-preview.html#list)和[聚合多选](api-key-custom-group-preview.html#members)。布局与交互以[产品方案第 3 节](api-key-custom-group-design.md)为准。

## 组件边界

| 位置 | 选择 |
| --- | --- |
| [ApiKeyGroupCombobox](../../web/default/src/features/keys/components/api-key-group-combobox.tsx) | 仅 `byModelFamily` 分支切换到 Base UI Dialog。旧 Popover 的可用高度受触发器位置影响，无法容纳全高面板。保留 Auto 排序编辑器的普通 Command 单选。复用原触发器，透传 ref、表单和无障碍属性 |
| [ApiKeyGroupFamilyMenu](../../web/default/src/features/keys/components/api-key-group-family-menu.tsx) | 两种模式共用搜索、分类、行、状态和键盘导航。沿用现有提供商解析、别名、分组排序和健康组件。使用可控列表焦点和独立有序选择，避免 cmdk 把当前光标当作多选值，或在恢复滚动位置时自动跳顶 |
| [ApiKeyGroupTrigger](../../web/default/src/features/keys/components/api-key-group-trigger.tsx) | 仅在有聚合能力且当前值为 `CUSTOM_GROUP` 时显示聚合名称、组数及跨组开关状态。省略统一倍率、健康和 Auto 特效。保留旧服务端的同名真实组 |
| [选择器样式](../../web/default/src/features/keys/components/api-key-group-picker.css) | 复用 `kgrp` 变量和图标。新增面板样式限定在新容器，保留 HTML 稿引用的旧样式。两个入口共用内容，位置由容器决定 |

## 与表单的契约

- 在 `ApiKeyGroupOption` 中增加可选的 `models: string[]`。表单层批量加载可见模型，选择器只消费数据。按组 ID 比较和提交，显示名仅用于展示。
- 单选增加 `keyName?: string` 和 `custom?: { groups: string[], onEdit: () => void }`。未开放功能时省略 custom。普通模式传空的 groups，聚合传当前顺序。普通选择仍走 onValueChange。标题栏操作关闭单选并独立触发 onEdit，允许点进当前已选的聚合。列表由调用方把编辑意图传给抽屉，避免快捷 PATCH。
- 同文件导出 `ApiKeyGroupMembersPicker`。调用方提供 open、onOpenChange、keyName、options、selected、maxCount、onConfirm，可传 statusContent 和 returnFocus。selected 在打开时由表单预填。有效普通组预填一项，已有聚合按原顺序，Auto 和跟随用户为空。候选只包含有效真实组。禁用或已撤权的选项禁止加入，已撤权旧值可从摘要移除，禁止静默丢弃。
- 每次打开建立独立的临时顺序，刷新候选不重置。完成时调用一次 `onConfirm(ids)`，随后 `onOpenChange(false)`。加载、错误、空选、越限或仍有失效组时禁用完成。取消、Esc、点击外部只关闭。切换跨组开关、提交表单和错误处理归表单层。

## 尺寸与导航

- 复用 Dialog Portal 与模态焦点锁，确保底层表单不可误提交。抽屉靠右，宽度上限 620 px，可视区全高。列表模式在宽 ≥ 660 px 且高 > 500 px 时对齐触发器并夹在两侧 12 px 安全区内，垂直居中，高度取 88% 与 840 px 较小值。监听可视区变化适应软键盘。
- 标题、搜索、列名和操作栏固定。中间双列独立滚动，不随结果数量收缩。提供商栏 137 px，标准行 46 px。宽度 ≤ 520 px 时切成横向分类栏并支持展开，已选摘要最多显示两行。实测基线为 607 × 706、默认字号、30 组样例，单选 11 行、多选 10 行。
- 按提供商顺序平铺结果，行内提供商标识、名称、副标题、倍率、健康和选中标记对齐。保留 16 次请求与 5 分钟成功率说明。健康数据来自已有共享上下文，租户无权限时收回整列。健康变化不影响顺序。
- 首次输入搜索跨分类匹配，支持按提供商、别名、组名、说明、倍率和模型 ID 分词。二次筛选限定分类。清空搜索、切回分类、退出「只看已选」恢复对应浏览位置。勾选只改草稿，取消后重选排末尾。达到上限只禁止新增。
- 桌面初始聚焦搜索，触屏避免弹键盘。使用 combobox、listbox、option 和活动后代关联，区分键盘光标和已选项。方向键、翻页、Enter、Esc 支持连续操作。输入法组词期间保护回车和退出。关闭后归还触发器焦点。

## 验收

用现有 Combobox 测试验证普通组、Auto、别名搜索、迟到选项、禁用和键盘回退。补充聚合分流、跨分类多选、顺序、候选刷新、限额、取消与失效项回归。用浏览器核对窄屏、607 × 706、桌面列表、少量结果高度、滚动恢复、触屏和暗色稿。所有文案用 i18next 英文源键。此组件不发密钥写请求，保存和计费另行验收。

## 交叉审查与还原结果

与[接口](api-key-custom-group-api-dev.md)和[表单](api-key-custom-group-form-dev.md)开发说明核对后，确定以服务端能力和内部保留名共同判断聚合，模型索引来自授权候选。分组名与显示名都无法识别提供商时，按候选模型补充分组分类，例如 `IMG` 仅含 `gpt-image-2` 时归入 OpenAI。名称有冲突或模型无法识别时保留「其他分组」。分类不改变真实组 ID、倍率或选路。

多选接收可选的 `returnFocus`，抽屉传入分组按钮的 ref。取消、完成或 Esc 均归还焦点。刷新时已撤权项仍能从摘要移除。仅持有临时顺序期间不调用表单保存。列表启动聚合配置先退出单选，避免两个面板争抢焦点。

使用设计稿 30 组样例和模拟状态数据局部挂载实际选择器，Chromium 在 607 × 706 下测得单选候选区 526 px、完整 11 行，多选 466 px、完整 10 行。390 × 844 触控模拟下分别显示 12 行和 9 行。1440 × 960 列表浮层为 620 × 840。该检查覆盖组件布局和浏览行为，真实账号、后端与移动设备需另行联调。
