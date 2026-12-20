# 自定义聚合分组 · 接口与授权开发说明

配合[产品规格](api-key-custom-group-design.md)、[选择器](api-key-custom-group-picker-dev.md)、[密钥表单](api-key-custom-group-form-dev.md)、[运行时](api-key-custom-group-routing-dev.md)开发。复用 Token 的 group、auto_groups 文本列、cross_group_retry 与原有写入及缓存刷新路径，不新建策略表。

## 控制台协议

- 两个后端合约均提供可选能力 `token_custom_group`。仅主站普通 Key 使用，保留独立的 `token_group_inline` 判断。老后端、租户与无有效候选时不允许新建聚合。
- 使用保留标识 `__kkai_custom_v1__`，避免占用正常的 custom 分组。产品显示名来自 i18n，不写入组名或倍率配置。发布前须核对历史数据是否占用保留名。冲突不允许开通。新配置禁止将它用作普通倍率、渠道组或 Auto 成员。
- `GET /api/token/auto-groups?group=__kkai_custom_v1__` 沿用原响应外壳，data 返回 groups（真实组名数组）、max_count 和 models（按真实组名索引的模型 ID 数组）。可选 model_match_names 为实际模型 ID 到可识别白名单别名数组的映射，供通配和带参数模型使用。组名、描述与用户适用倍率来自已有 /api/user/self/groups。先取账号可用组与有效倍率交集，排除虚拟组和工作室专用组。一次查询 abilities 取得配置模型（含暂时停用的渠道），无可见定价模型的组排除在候选外，不按组发请求。模型定价沿用 modelListPolicy。预览与当前 Key 白名单再取交集。失败时不以空结果覆盖草稿。
- POST /api/token/ 或 PUT /api/token/ 使用完整表单。切入必须传非空有序 auto_groups，拒绝重复、空名、无权限、嵌套和超过 MaxTokenAutoGroups 的选择。省略 cross_group_retry 默认 true，显式 false 保留。编辑同模式时缺失字段沿用原顺序与开关，显式 null 或空顺序拒绝。重新校验保存时的所有成员，失效仍可停用和删除。
- 旧版表单也会默认提交空数组，切出必须附带 `confirm_custom_group_exit: true` 并明确提交 auto_groups（普通组清空，Auto 可提交新策略子集），目标组按原逻辑校验。PATCH /api/token/:id/group 双向拒绝聚合，避免绕过草稿。status_only 禁止改路由字段，重新启用需校验。保留旧 Auto 下空数组继承策略的语义。

## 请求时的授权

service.IsTokenRoutingGroup 识别两类路由，原 IsAutoGroup 继续专指管理员策略。GetRequestAutoGroupCandidates 在聚合模式只读显式序列，空、损坏或全部失效返回空。按当前可用范围跳过撤权成员，然后应用数量上限。权限增加不会扩大已有 Key。限流、价格、会员和账单只能接收已选定的真实组。

控制台单 Key 模型列表、客户端列表和单模型详情均以相同成员交集为边界。批量读取模型，使用现有定价、归一化和模型白名单规则。没有候选时返回空列表或拒绝，绝不回退。保持其他模式兼容。运行时不因渠道暂时停用改变首选顺序。SQL 使用 GORM 并检查返回的组名完全一致，避免大小写不敏感的数据库混组。

## 验收

用 SQLite 控制器测试覆盖创建、显式关闭、缺省更新、切出、PATCH 拒绝、失效和租户隔离。以不同模型和同名模型验证批量预览、Key 白名单及单模型越权。核对表单与选择器接口、列表缓存刷新、真实组倍率、失败重试及锁价测试。生产数据库冲突核对和上线验收属于发布流程。
