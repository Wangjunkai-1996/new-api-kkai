# 自定义聚合分组开发与验收记录

[产品设计](api-key-custom-group-design.md) · [交互稿](api-key-custom-group-preview.html) · [选择框](api-key-custom-group-picker-dev.md) · [抽屉与列表](api-key-custom-group-form-dev.md) · [接口](api-key-custom-group-api-dev.md) · [路由计费](api-key-custom-group-routing-dev.md)

## 开发前交叉审查

| 参与范围 | 核对的问题 | 落地约束 |
| --- | --- | --- |
| 选择框、表单 | 行内切换会直接写库，如何允许多选后取消 | 共用原触发器。进入、编辑、退出聚合统一进抽屉，完成只回填草稿。多选关闭后焦点回到触发器 |
| 表单、接口 | 旧表单默认发送空数组，默认打开跨组可能覆盖主动关闭 | 跨组字段区分省略和 false。退出聚合需要显式确认字段。二次提交重新校验授权，状态变更单独更新 |
| 接口、选路 | 管理员 Auto 可继承，撤权后可能扩大自选 Key 的可用范围 | 独立保留标识和显式顺序。请求取当前权限交集。控制台预览与客户端共用模型范围和别名规则 |
| 选路、计费、界面 | 同名模型首组故障，改用更贵的分组时如何保护余额 | 区分未配置与暂不可用。开关默认开启，报价或会话锁定后限制在原组。补扣失败阻止发送。日志记录实际组和切换来源 |

## Go 定向验证

从仓库根目录执行。最终相关用例通过。没有改数据库结构。

```sh
go test ./controller -run 'Test(CustomToken|UpdateTokenGroup|AddToken|UpdateTokenAutoGroups|GetTokenAutoGroups|TokenAutoGroups|ListModels)' -count=1
go test ./common ./setting ./model ./controller -run 'Test(ConsoleContract|AutoGroup|TokenCache|UpdateGroup|CustomToken|UpdateTokenGroup|AddToken|UpdateTokenAutoGroups|GetTokenAutoGroups|TokenAutoGroups|ListModels)' -count=1
go test ./controller -run 'Test(CustomToken|AutoGroupAuthAndDistributionRespectAccess|AutoGroupModelListsRespectProfileAndTokenLimits)' -count=1
go test ./controller -run '^TestCustomTokenAccessAndDistribution$' -count=1
go test ./controller -run 'Test(CustomToken|TenantTokenGroup|TenantTokenStatus|UpdateTokenGroup|AddToken|UpdateTokenAutoGroups|GetTokenAutoGroups|TokenAutoGroups|AutoGroup|ListModels)' -count=1
go test ./model ./controller -run 'Test(CustomToken|UpdateGroup|AutoGroupAuthAndDistributionRespectAccess)' -count=1
```

- 创建、更新、切换、拒绝空配置或嵌套成员、显式关闭、保留原顺序、撤权后停用、租户隔离、模型权限、热缓存和失效保护均通过。初次运行修复了测试中 SQLite 列初始化和请求 URL 缺失的问题。
- 第二条命令中的 common、setting、model 通过。controller 中两个原有 Auto 断言预期 503，实际返回 404。用本地 HEAD 文件覆盖被修改的 Go 文件重现了相同结果。与已有分发契约核对后，改为断言 404 和 model_not_found，保留首组选中但没有可用渠道的 503 测试。后两条命令覆盖修正后的用例。
- 本地基线对照命令为 `go test -overlay "$BASE_OVERLAY" ./controller -run '^TestAutoGroupAuthAndDistributionRespectAccess$' -count=1`。BASE_OVERLAY 指向临时文件 base-go.json，仅用于排查，复跑修正后的用例无需使用。

```sh
go test ./controller ./relay -run '^Test(CustomTokenModelScope|CustomGroupRetryBilling)$' -count=1
go test ./controller -run '^TestCustomGroupRelayRetry$' -count=1
go test ./controller -run '^TestCustomGroupWebSocketRechecksLockedGroup$' -count=1
go test ./model ./service ./middleware ./relay ./controller -run 'Test(CustomGroup|ChannelSatisfiesFilters|ExhaustedPoolAutoGroupRetryBoundaries|AutoGroupSelectionKeepsProfilesAndRequestStateIndependent|ModelRateLimit|ModelMemoryRateLimit|ModelRedisRateLimit|ResolveModelRequestRateLimit|GetChannelClears|RelayExhaustedPool|ShouldRetry|GetPreferredChannelByAffinity|ResponsesWebSocketReusesConnectionAndSettlesEachRequest|ResponsesWSRequestRunnerRejectsRevokedCredentials|SubmitPreparedTaskMarksTransportFailureUnknownWithoutRetryOrRefund)' -count=1
```

四条均通过。WebSocket 首轮成功后移除连接已锁定的组，第二轮返回 403，上游只收到一次，账单只扣一次。未定价模型从可选范围排除，用户专属价格覆盖普通倍率。HTTP 模拟上游覆盖 503 切换成功、关闭跨组、额度不足时目标组零请求、502 不重放、失败退款及实际消费组记录。SQLite 钱包和 Key 额度覆盖高低倍率和免费互转。覆盖了两种渠道缓存模式、内存和模拟 Redis 限流、锁组、亲和与重试预算。

## 默认主题定向验证

以下命令均在 `web/default` 执行。

```sh
bun run test src/features/keys/components/api-key-group-combobox.test.tsx src/features/keys/components/__tests__/api-key-group-combobox.test.tsx src/features/keys/lib/api-key-group-family.test.ts
bun run test src/features/keys/components/__tests__/api-key-listing.test.tsx
bun check src/features/keys/components/api-key-group-{combobox,combobox.test,family-picker,family-menu,trigger}.tsx src/features/keys/lib/api-key-group-family.ts
bunx --no-install oxlint src/features/keys/components/api-key-group-{combobox,combobox.test,family-picker,family-menu,trigger}.tsx src/features/keys/lib/api-key-group-family.ts
bun run test src/features/usage-logs/components/__tests__/usage-facts.test.tsx
bun check -p tsconfig.app.json src/env.d.ts src/tanstack-table.d.ts src/features/usage-logs/{types.ts,components/dialogs/details-dialog.tsx,components/__tests__/usage-facts.test.tsx}
bunx --no-install oxlint src/features/usage-logs/{types.ts,components/dialogs/details-dialog.tsx,components/__tests__/usage-facts.test.tsx}
```

选择器 28 项、密钥列表 33 项、消费详情 14 项通过，相关类型与 lint 检查通过。

```sh
bun x --no-install vitest run src/features/keys/components/{__tests__/{api-keys-mutate-drawer,auto-group-order-editor,api-key-listing}.test,api-key-group-cell.test}.tsx
bun x --no-install vitest run src/features/keys/lib/{api-key-form.test,__tests__/auto-group-form.test}.ts
F=(src/components/auto-group-order-item.tsx src/features/keys/{api,constants,types}.ts src/features/keys/components/{api-key-group-cell,api-keys-provider,api-keys-dialogs,api-keys-mutate-drawer,auto-group-order-editor,custom-group-routes}.tsx src/features/keys/lib/{api-key-form,use-custom-group-catalog}.ts src/features/keys/components/data-table-row-actions.tsx src/features/keys/lib/api-key-form.test.ts src/features/keys/components/api-key-group-cell.test.tsx src/features/keys/components/__tests__/api-keys-mutate-drawer.test.tsx src/features/keys/components/__tests__/api-key-listing.test.tsx)
bun check -p tsconfig.app.json $F
bun x --no-install oxlint $F
git diff --check -- $F
bun x --no-install vitest run src/features/keys/components/__tests__/api-keys-mutate-drawer.test.tsx -t 'custom group drafts'
bun x --no-install oxlint src/features/keys/components/{custom-group-routes,auto-group-order-editor,__tests__/api-keys-mutate-drawer.test}.tsx
bun check -p tsconfig.app.json src/features/keys/components/{custom-group-routes,auto-group-order-editor,__tests__/api-keys-mutate-drawer.test}.tsx
```

在 zsh 中执行。抽屉、表格、编辑器和分组列合计 67 项通过，其中列表已增至 34 项，包含 AstrLink 导入有效模型范围的回归。表单逻辑 17 项通过。相关类型、lint 和差异检查通过。新增取消多选的回归后，草稿 5 项通过。扣除重复用例，前端共 127 项。

### 组件与翻译检查

下列 Chromium 隔离挂载脚本和翻译辅助脚本为本次本地检查的临时文件，未随业务代码提交。页面使用实际 React 组件和设计稿示例数据，未连接生产账号。

```sh
bun /tmp/kkai-picker-react/render.ts
node /tmp/kkai-picker-react/check.cjs
bun /tmp/kkai-form-react/render.ts
node /tmp/kkai-form-react/check.cjs
bun run i18n:sync
node scripts/find-missing-keys.mjs
node scripts/find-untranslated.mjs
node scripts/add-missing-keys.mjs
```

- 在 607 × 706 窗口内，30 组单选结果区 526 px，完整 11 行。去掉两个 Auto 后多选 28 组，结果区 466 px，完整 10 行。切换提供商、搜索、只看已选后返回保留滚动位置。桌面列表浮层 620 × 840。
- 抽屉在 320 × 585、390 × 844、607 × 706 和 1440 × 1024 下无水平溢出。桌面排序行 58 px，多选完成归还触发器焦点。
- 同步七份语言资源，每份增加 37 个翻译键。同步后扫描未发现缺失的英文源键。清理同步产生的无关格式改动。

仓库根目录执行 `git diff --check` 及 `gofmt -l $(git ls-files -mo --exclude-standard -- '*.go')`，均无输出。

## 独立发布时的入口验收

`token_custom_group` 是可选能力。主站使用 format 2 时，`/api/status` 描述当前后端，浏览器按 `/console-runtime.json` 中当前版和回退版共同支持的能力显示入口。仅当前版支持时，普通分组和 Auto 仍可用，聚合入口暂时隐藏。两版都需要能读取已保存的聚合密钥。

1. 按发布手册完成兼容后端的灰度和晋级，核对当前及回退 manifest 中两个槽位都声明了 `token_custom_group`。首次引入时，若回退版仍缺该能力，需再发布一个兼容后端版本，使首个支持版本成为回退版。
2. 在后端事务结束后，按手册 21 激活包含新版选择器的前端。核对 [密钥页](https://api.kkai.win/keys) 的资源版本、主站 `tenant_id = 0`，以及公网运行时同时提供 `token_group_inline` 和 `token_custom_group`。保持聚合能力可选，避免旧版回退时阻断整个控制台。
3. 主站登录后，点列表“分组”列的“用户分组”，检查标题栏右侧的“自定义聚合分组”。在创建和编辑密钥的分组选择器复验同一入口，确认多选、排序、默认开启跨组及取消无写入。

## 本地开发阶段的验证范围

本轮按范围跳过全量测试、整站构建和部署。数据库使用 SQLite，Redis 使用模拟服务。未在真实 MySQL、PostgreSQL、Redis、上游或移动设备上联调。长连接只在本地模拟上游核验，异步任务未做完整端到端验证。正式发布前需核查历史分组、渠道和 Key 是否占用保留名，并按项目交付流程验证前后端能力和实际账单。
