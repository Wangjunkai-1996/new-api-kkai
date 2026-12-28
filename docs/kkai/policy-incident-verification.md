# KKAI Policy Incident Verification

This note records the accepted Policy Incident Guard behavior on the pinned
upstream baseline.

## Ownership

- NewAPI is the only writer for incidents, token/user/channel status, and the
  durable outbox.
- Local relay and task-relay policy errors call the same `RiskActionService`
  used by the signed Redis Stream consumer.
- Edge detection remains a separate pending workstream. It may publish signed
  events but never receives business-database credentials.
- Cache invalidation and root notification run after commit through the outbox.

## Detection And Evidence

- Exact client-policy markers, upstream-key state markers, and mixed evidence
  are classified separately.
- Detection stops normal and task retry fan-out before another channel is
  selected.
- Incidents store request/user/token/channel identifiers, fingerprints, rule
  version, the error-evidence digest, and request-body digest/size.
- Raw request bodies, client tokens, and upstream keys are never stored in the
  incident or outbox.
- Reusing an event ID with a different normalized input is rejected as an
  idempotency conflict.
- Token and channel actions require the locked database row to match the event
  ID/owner and current key fingerprint; a stale or mismatched fingerprint rolls
  back the complete transaction.

## Action Policy

| Causality | Default decision | Durable action |
| --- | --- | --- |
| `client_token` | `reject` | Apply the verified bearer policy below. Only its review threshold may suspend a user. |
| `upstream_key` | `reject` | Record only; shared channel remains enabled |
| `ambiguous` | `reject` | Record only; token, user, and channel remain enabled |

External recommendations cannot authorize disabling a user, token or channel.
Only the synchronous guard can escalate confirmed Cyber incidents, after the
transaction verifies token ownership and both key fingerprints. The generic
channel auto-ban path remains disabled for classified policy incidents.

## Public Contract

- A client-attributed Cyber warning is recognized when a concrete upstream HTTP
  status accompanies the exact structured `cyber_policy` code. Before response
  headers are committed, the triggering request returns HTTP 403 with code
  `request_policy_warning`, warns about suspension, and is not retried.
  The public message describes the applied restriction or pending review.
  Text relay error logs show this generated message without provider text.
  If an SSE response or WebSocket upgrade has already started, HTTP status is
  immutable; the relay terminates the active stream with the equivalent
  `request_policy_warning` error frame instead.
- `upstream_key` and `ambiguous` incidents return HTTP 503 with code
  `upstream_unavailable` and a generic service-unavailable message.
- Local sensitive-word matches return HTTP 400 with code `prompt_blocked`; only
  the current request is stopped and no cumulative cooldown is recorded.
- Existing ordinary rate-limit behavior is unchanged; Cyber cooldown behavior
  is defined below.
- OpenAI, Claude, realtime, and task response paths share the same
  classification and redaction behavior.
- Policy text, credentials, provider links, advertisements, sensitive params,
  metadata, and unsafe task data are not returned to clients.
- OpenAI-compatible responses include the incident case ID in safe metadata;
  all protocols retain the normal request ID correlation in server logs.

## Cyber cooldowns and account review

The default-on `CyberPolicyKeyCooldownEnabled` switch controls both temporary
restrictions and new suspensions. When off, requests are still rejected and
audited. Disabling it does not restore a suspended account, delete earlier
strikes or clear existing timers.

| Verified violations across a user's API keys | Strongest applicable action |
| --- | --- |
| First or below escalation thresholds | Pause the triggering key across all conversations for 60 seconds |
| 3 in 10 minutes | Pause all keys for 10 minutes |
| 5 in 1 hour | Pause all keys for 1 hour |
| 10 in 24 hours | Suspend the account until an administrator reviews and re-enables it |

- The transaction locks the user before inserting an incident. Count the current
  event plus the last nine eligible v4 actions for that user inside the rolling
  window, excluding the lower boundary. Older versions, audit-only events,
  uncertain attribution, signed stream messages, replays and local cooldown
  refusals do not add strikes. No new schema is required.
- The suspension transaction updates the user status and authentication version,
  audit decision and outbox together. It leaves individual keys and channels
  intact. Review the incident history before using the existing admin user
  enable action. Earlier incidents remain in the audit trail and the suspension
  marks a counting boundary. Admin and root accounts retain their suspension
  exemption and receive an hour of cooldown at that threshold.
- The key and account scopes use separate HMAC identifiers within one Redis
  cluster slot. Neither a conversation header nor request content is required.
  Each check uses the later expiry. A shorter penalty cannot reduce an active
  longer one. Redis stores opaque event digests and expiry times only.
- Checks run after authentication and before dispatch, rate limiting or quota
  reservation, including each Responses WebSocket turn. A blocked request
  returns HTTP 403 with `key_cooldown` and an integer `Retry-After`. The
  restriction is not extended by these requests.
- A Redis check failure fails closed. A failed cooldown write falls back to
  the same scope and duration in the local process only. If the audit
  transaction rolls back after identity validation, only the basic 60-second
  key restriction is applied. A failed transaction cannot suspend the account.
- During a mixed-version rollout only v4 instances enforce the new timers.
  Previous binaries use different Redis keys. A database suspension survives
  rollback and requires manual review.

## Structure

Fork-owned policy files are split by responsibility: classification, guard
orchestration, decision policy, input normalization, transaction records,
state mutations, public response mapping, and redaction. No new file exceeds
250 lines. The model mutation layer uses the shared cross-database
`lockForUpdate` helper.

## Verification Commands

```bash
go test ./model ./service ./controller
go test ./pkg/kkaimigrate ./service \
  -run 'Test(.*Migration.*|.*Risk.*|.*Policy.*|.*Outbox.*)' -count=1
go test -race ./model ./service ./controller \
  -run 'Test(.*KKAI.*|.*Risk.*|.*Policy.*|.*Public.*)'
```
