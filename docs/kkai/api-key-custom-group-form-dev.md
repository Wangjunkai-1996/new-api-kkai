# API 密钥聚合分组 · 表单和列表开发说明

面向默认主题的开发与验收人员。对照[产品方案](api-key-custom-group-design.md)、[列表](api-key-custom-group-preview.html#list)、[多选](api-key-custom-group-preview.html#members)、[编辑抽屉](api-key-custom-group-preview.html#configured)。

## 分工与状态

沿用 [ApiKeysMutateDrawer](../../web/default/src/features/keys/components/api-keys-mutate-drawer.tsx) 的 React Hook Form、Zod 和刷新机制。分组 ID 保存在 `group`，用户选定的真实组 ID 按优先级写入 `auto_groups`，开关写入 `cross_group_retry`。原 `auto_groups_mode` 只属于表单，仍用来区分 Auto 继承和改序，不能单凭该字段判断为自定义聚合。

| 入口 | 草稿处理 | 写入 |
| --- | --- | --- |
| 普通组或 Auto 快捷切换 | 保留 [ApiKeyGroupCell](../../web/default/src/features/keys/components/api-key-group-cell.tsx) 的同值拦截、pending、缓存更新和 CC Switch | 普通路径仍调用 PATCH |
| 列表点击聚合入口或编辑已有聚合 | 向 [ApiKeysProvider](../../web/default/src/features/keys/components/api-keys-provider.tsx) 传入目标行及多选意图，打开更新抽屉。按目标 ID 等待详情初始化，只打开一次多选 | 零 PATCH，取消多选返回原抽屉，关闭抽屉丢弃草稿 |
| 列表从聚合切至普通组或 Auto | 在 mutation 前分流，将目标分组带入更新抽屉，显示清除自选顺序的提示。目标组已失效则保留原值 | 仅保存时提交，从聚合切出时 PUT 必须额外传 `confirm_custom_group_exit: true`，旧客户端也可能提交空数组，不能将空数组视为确认。切出到普通组显式传空数组，目标为 Auto 可传新策略子集 |
| 抽屉点击聚合 | 已保存聚合带入当前草稿顺序，明确选择且仍可用的真实组预填一项。跟随用户、未选和 Auto 从空开始 | 多选临时顺序由选择器管理，「完成」才更新草稿。首次切入开关为开，已有聚合保留用户选择 |
| 添加、替换、重排 | 同一个多选面板，达到上限改为「调整分组」。重排、切换开关、编辑模型限制只改变表单 | 保持原创建和更新提交入口，失败保留草稿，成功后刷新列表 |

列表意图只属于本次抽屉会话，关闭即清除。初始化以目标 ID 为界，重新聚焦和后台刷新不重置表单。不要把列表旧行当成详情提交，也不要为编辑分组读取完整密钥。

## 接口与兼容

- 控制台可选能力 `token_custom_group`，内部保留标识在 `keys/constants.ts` 导出为 `CUSTOM_GROUP`，值为 `__kkai_custom_v1__`。用户可见名称通过 `t()` 翻译，不混入普通分组目录。仅站点 tenant_id 为 0 时启用。无此能力时保留既有 Auto 和真实分组流程。缺少 `token_group_inline` 时仍通过编辑抽屉配置。
- 复用 [getTokenAutoGroups](../../web/default/src/features/keys/api.ts)，传入该标识后读取 `data.groups`、`max_count` 及 `models`。后者是以真实组 ID 为键的模型 ID 数组映射。React Query 缓存区分账号和策略，列表首次打开选择器或编辑时加载，单选搜索和多选复用。倍率与显示名取自已有 `getUserGroups`，严格按 ID 关联，保留零倍率。AstrLink 导入聚合组时与 CC Switch 共用单 Key 模型列表，避免将虚拟组名当作真实分组查询，或直接导入已失效的模型白名单。
- 候选为接口结果和可见真实组的交集，排除 Auto 和虚拟标识。模型列表只用于检索与预览。加载失败可重试并保留草稿。已保存却不再可用的组保留原 ID，标记不可用并允许移除。自动回退到第一个真实组的旧逻辑必须跳过聚合标识。
- [api-key-form.ts](../../web/default/src/features/keys/lib/api-key-form.ts) 为聚合校验非空、有序、无重复、不超限、全部仍可用，禁止继承。提交按原顺序传数组和显式布尔值，关闭跨组必须传 `false`。普通组、Auto 默认继承与已失效的历史策略继续使用各自的兼容路径。服务端独立校验。

## 组件与视觉

1. 两个入口向 `ApiKeyGroupCombobox` 传入 `keyName`、`crossGroupRetry`、`custom: { groups, onEdit }`。仅支持聚合时提供 custom。普通选项以 `models?: string[]` 补充检索。已保存聚合用成员数、开关状态代替全局倍率与健康信号。
2. 抽屉渲染 `ApiKeyGroupMembersPicker`，传入 `open`、`onOpenChange`、`keyName`、`options`、`selected`、`maxCount`、`statusContent`、`onConfirm` 和返回焦点。面板打开时禁用表单保存。候选未就绪时不允许确认空数据。多选的返回、Esc 和外部关闭均只关闭当前层。
3. 复用 [AutoGroupOrderEditor](../../web/default/src/features/keys/components/auto-group-order-editor.tsx) 和 Motion 排序。自定义路径隐藏恢复继承和单项添加控件，显示优先级计数和选择入口。桌面按设计稿保留每行约 58 px、拖柄、序号、提供商图标、名称、模型数、倍率及上移、下移、移除。窄屏收起序号，倍率和操作分行，长名称可换行。移动后用 aria-live 播报次序，保留键盘排序。
4. 开关下方以浅主题色背景显示模型路由。按草稿遍历候选，对每个模型建立有序组列表，同组重复 ID 去重，应用 Key 模型白名单。除精确名称外，允许命中服务端返回的可选 `model_match_names[model]` 中的别名，前端不自行展开通配符。优先展示重名模型，可展开全部。关闭跨组时只显示每个模型的首选组。每步显示适用倍率，说明切组可能更贵和锁定例外。此处只展示候选顺序，实际选择与扣费取决于请求时的后端校验。

## 定向验收

- 表单测试覆盖空选、重复、失效、超限、切换普通组、显式关闭、原有命名 Auto、同名模型重排与白名单。验证落库 ID 独立于显示名称。
- 列表和抽屉测试覆盖从普通组进入聚合、聚合切出、取消、重新打开、延迟返回、候选请求失败、权限变更。检查网络写入次数和内容。
- 使用约 607 × 706 和 390 × 844 的视口比对暗色示例，检查浅色对比、键盘与触控、保存栏可达、表单原值和焦点返回。原模型白名单、有效期、额度与 CC Switch 仍可使用。
