# Codex Responses 的 HTTP 传输与恢复

## 连接

NewAPI 和 Sub2API 新生成的 Codex 配置都使用 `supports_websockets = false`。已导入的配置不会自动改写。

旧配置仍可能发起 `GET /v1/responses`。通过认证和冷却检查后，如果请求带有 `X-Codex-Turn-Metadata`、`X-Codex-Beta-Features`，或 `Originator`、`User-Agent` 以 `codex` 开头，NewAPI 会在升级前返回 `426` 和 `Cache-Control: no-store`。由 Codex 自行重建 HTTP 请求。握手不会向模型派发任务。

如果前置代理移除了全部识别信息，请求仍走原有的通用 Responses WebSocket 路径。重新导入配置可以避免握手。Realtime 和 Skydive 不受此规则影响。

## HTTP 断流

对已认证的请求，恢复逻辑需要 `client_metadata` 中完整的 `session_id`、`thread_id` 和 `turn_id`。按用户、令牌、模型和输入步骤隔离回执，核对历史、参数和工具批次。能验证已完成的回复时可补发缺失的结束事件。工具结果或派发状态不明时停止，避免再次执行。等待回执时的 SSE 保活只用于 HTTP 流。

共享存储沿用 `ws:step:` 键前缀以兼容已有回执。`KKAI_RESPONSES_HTTP_LOGS` 控制脱敏的 `responses_step` 日志，`KKAI_RESPONSES_REASONING_RECEIPTS` 控制推理回执，两项默认开启。

## 本机验证

使用 PATH 中的 `codex app-server`、临时配置和本地测试上游。

```sh
KKAI_TEST_CODEX_HTTP=1 go test -mod=readonly -count=1 -timeout=90s -run '^TestCodexResponsesHTTP$' ./controller
```
