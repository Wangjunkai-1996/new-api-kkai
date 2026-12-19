# API Key 剩余额度增减接口

## 目标与范围

接入方使用自己的后台按订单增加或减少一个有限额 API Key 的剩余额度，无需先查询余额或回传整份 Key 配置。调额只影响此 Key 的消费上限，费用仍由原账号的余额或套餐承担。接口不划转钱包资金，不修改已用额度和历史账单。

现有 `POST /api/token/` 继续用于创建 Key 并指定初始额度，`PUT /api/token/` 继续用于设置绝对值和修改配置。接入方应避免将旧快照通过 PUT 写回正在调额的 Key，显式覆盖仍会替换该值。这里不新增前端页面、管理凭证类型或数据库表。

## 接入契约

用户在主站安全设置中创建带 `api_key:write` 的个人访问令牌，保存在接入方服务端。调用模型的 `sk-...` 密钥没有管理权限。也支持原有控制台登录会话。调用时使用目标账号所在站点的 Base URL，服务端根据认证身份及站点确定用户与租户。

1. 读取 `GET /api/status` 返回的 `data.credit_epoch` 和 `data.quota_per_unit`，使用相同额度版本完成换算和写入。金额换算应采用精确十进制算法。接口只接收系统原始额度整数。
2. 使用创建接口返回的 `data.id` 或已有 Key 的数字 ID。若需查询当前额度，请使用带 `api_key:read` 权限的 `GET /api/token/:id`。
3. 为此次调额生成唯一业务号并保存请求。发生超时或结果未知时，原样重发同一请求。

```http
POST /api/token/123/quota HTTP/1.1
Authorization: Bearer <个人访问令牌>
X-KKAI-Credit-Epoch: <data.credit_epoch>
Content-Type: application/json

{"action":"increase","quota":5000000,"request_id":"order_10001"}
```

| 字段 | 约束 |
| --- | --- |
| 路径 `id` | 本账号、本租户拥有的正整数 Key ID |
| `action` | `increase` 增加，`decrease` 减少 |
| `quota` | 正整数，两个方向均传正值，单次及调整后余额均受 Key 额度上限约束。历史消费结算可能留下负余额，接口仍按调整时数据库快照计算，减少操作只允许结果不低于零，增加操作可把负余额补回零或正数 |
| `request_id` | 必填，匹配 `^[A-Za-z0-9._:-]{1,128}$`，区分大小写，同一账号下所有 Key 共用一个业务号空间。避免填入密钥及个人信息 |

首次成功返回 HTTP 200。下面示例中该 Key 原本剩余 10000000。

```json
{
  "success": true,
  "data": {
    "token_id": 123,
    "before_quota": 10000000,
    "change_quota": 5000000,
    "after_quota": 15000000,
    "replayed": false
  }
}
```

后续请求 `{"action":"decrease","quota":2000000,"request_id":"order_10002"}` 的 `change_quota` 为 `-2000000`。如果中途无其他操作，调整后为 13000000。此时重发第一笔请求，返回第一笔的原始快照，`after_quota` 仍为 15000000，`replayed` 为 `true`。重放结果不能当作实时余额。

### 失败与重试

业务错误响应包含 `success: false`、`code` 和 `message`。程序按错误码处理，文案仅供显示。

| HTTP | code | 处理 |
| --- | --- | --- |
| 400 | `invalid_quota_request` | 检查路径、JSON、动作、正整数额度和业务号 |
| 401 / 403 | 沿用鉴权和租户中间件 | 检查凭证、授权范围和站点 |
| 404 | `token_not_found` | Key 不存在、已删除或不属于当前身份，统一处理 |
| 409 | `quota_unlimited` | 无限额 Key 不接受增减 |
| 409 | `quota_insufficient` | 调整会令剩余额度低于零 |
| 409 | `quota_overflow` | 调整会超过允许上限 |
| 409 | `idempotency_conflict` | 同一业务号已有不同请求，先对账，禁止自动换号再试 |
| 409 | `credit_epoch_mismatch` | 重新读取额度版本，核对业务是否已成功及金额单位，禁止直接跨版本重放 |
| 503 | `credit_epoch_invalid` | 系统额度配置不可用，等待恢复 |
| 503 | `quota_unavailable` | 操作暂不可确认，使用原业务号和原参数重试 |

被限流时遵循现有限流策略退避。网络中断、超时和服务器异常均可能出现在事务提交之后。成功记录长期保留，失败且完整回滚的请求不占用业务号。每次重试仍须通过身份、租户、额度版本和目标 Key 归属检查。两笔独立业务即使参数相同，也必须使用不同业务号。

## 后端实现约束

### 路由与权限

- 在 `router/api-router.go` 的 `tokenRoute` 注册 `POST /:id/quota`，沿用 `UserAuth`，在 `middleware/access_token_routes.go` 明确声明 `api_key:write`，纳入 `TenantFeatureGate` 和 `CreditEpochGuard`。
- 控制器只接受动作、额度与业务号，用户和租户从认证上下文取得。复用令牌操作审计，记录必要的 Key ID、变动和重放信息。禁止记录完整密钥、原始凭证及完整请求体。

### 事务与幂等

1. 在主库事务内按 `id`、`user_id`、`tenant_id` 查询未删除的 Key。使用 `lockForUpdate(tx)`，MySQL 和 PostgreSQL 串行化同一 Key 的调额，SQLite 依靠事务写入冲突和条件更新防止旧快照落库。遇到锁冲突时回滚并允许用原业务号重试。
2. 使用已有 `kkai_idempotency_keys`，唯一范围为 `(user_id, operation, key)`。固定 `operation=token_quota_adjust`，`key` 为业务号的 SHA-256 十六进制摘要，避免不同数据库排序规则改变大小写语义。请求摘要覆盖租户、Key ID、动作、额度及额度版本，字段采用明确且稳定的编码。成功绑定不自动过期，避免默认 24 小时回收策略导致历史订单重复入账。每个成功业务号会保留一行。
3. 请求摘要不同则返回冲突。相同且已绑定时，校验资源类型并从 `resource_id` 读取十进制原始余额，结合已校验的增减量还原响应，不再次写入额度。不要仅凭插入影响行数判断首笔请求，MySQL 的客户端选项会改变该值。损坏或不确定的记录必须中止。
4. 新请求只对有限额 Key 执行。先将额度和余额提升为 `int64` 再计算，拒绝越界结果。减少操作不得产生负余额，增加操作允许把历史负余额补足，但结果仍不得超过上限。按归属与当前状态条件更新，校验影响行数。将原余额绑定至幂等记录，与额度变更一并提交。任何一步失败均回滚。不要调用 `IncreaseTokenQuota`、`DecreaseTokenQuota` 或 `cacheApplyTokenQuotaDelta`，它们同时反向调整已用额度，适用于消费结算及退款。
5. 只更新 `remain_quota` 和符合恢复条件的 `status`。扣到零保留原状态，既有鉴权会拒绝耗尽的 Key。增加后余额为正、原状态为耗尽且未过期时恢复启用。禁用、过期状态都保持原样。未开启 Redis 时，鉴权发现耗尽或过期后写回状态须再次核对数据库当前状态和有效条件，避免旧快照覆盖刚完成的补额或禁用。

### 缓存和消费并发

数据库余额为已提交快照。使用 `model/token_cache.go` 中现有的写前失效、写后再次失效机制，撤销旧的读取代次并在保护期内走数据库。写前缓存失效失败应阻止本次变更。提交后失效失败时保留幂等结果，并允许同一业务号安全重试。不要在主库提交前向缓存发布新余额。

同步预扣在 `model/quota_reserve.go` 中执行数据库余额条件扣减。并发消费和调额以数据库实际顺序为准，调额不覆盖其他已提交增量。后续结算及退款仍遵循原有规则。当前服务启动逻辑在 `background_jobs.go` 中拒绝启用批量刷盘，异步未入库的余额无法满足这一保证，调额不能依赖该模式。

## 验收重点

实现前请对照[安全与计费审查](token-quota-adjustment-security.md)和[测试计划](token-quota-adjustment-test-plan.md)。

- 普通用户的写权限、跨用户和跨租户隔离、错误额度版本、无效参数均有明确结果。
- 增减、扣到零、余额不足、上限、无限额、禁用、耗尽恢复、已过期均覆盖。前后比对用户余额、Key 已用额度及其他配置。
- 覆盖同号重试、同号换 Key 或换参数、后续消费后的历史重放、并发扣减及事务回滚。Redis 开关两种路径都应确认后续鉴权读取正确状态。
