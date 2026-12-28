# KKAI Group Status

`GET /api/status/groups` returns health information only for groups visible to
the authenticated user. Supported windows are `now`, `15m`, `1h`, `6h`, and
`24h`.

## Optional GPT candy check

Under Billing → Group Pricing → GPT reasoning checks, a root administrator
can select one configured GPT model per ordinary group. Checks start disabled.
Every five minutes the scheduler samples one channel for each enabled group
using the Responses API and a fixed, tool-free candy puzzle. Each enabled
group can incur up to 288 upstream requests per day. Diagnostic requests
keep a separate “GPT candy check” log entry when consumption logging is on.
They do not contribute to dashboard usage totals, group health or routing,
and do not debit the user's quota.

For enabled, visible groups, `candy_check.recent_events` contains results for
the selected model from the last 60 rounds, oldest first. The second bar under
the request history is green if the completed answer contains the number
`21` anywhere, even if another number such as `29` follows it. Both `21个`
and `9+12=21` qualify. Values such as `121`, `-21` and `21.5` do not qualify.
Otherwise, a final number of `29` is red and any other final number is orange.
Missing numbers and incomplete or failed responses are gray.
Select a bar to see the time,
model, result and original final answer. New completed checks store the
assistant's final text in the task result and expose it as `answer` to users
who can see that group. Older samples with a saved answer are reclassified
using the current rules when displayed. Reasoning, incomplete output and error
bodies are excluded.
The history is independent of the
traffic window. A single puzzle cannot establish general model quality or identity.

## Traffic samples

Each relay sample updates fork-owned minute and five-minute aggregates. Redis stores
the shared multi-instance aggregates and a bounded recent-event stream; the
same sample is kept in a bounded local fallback. Redis queries are authoritative
unless the local bucket has more requests, indicating missed Redis writes. The
overlapping snapshots are never added together; this fallback cannot reconstruct
an exact union of samples lost across multiple instances. If Redis is disabled or unavailable, the endpoint continues
with local signals and persisted `perf_metrics` rows instead of failing.

Sampling uses the known final relay result. A connection closed after a complete
response does not erase that result. Cancellation before a known result and
business-policy rejections remain excluded; explicit provider failures remain
failures. Multi-choice OpenAI and Gemini streams require every requested choice
or candidate to finish before their protocol result is complete.

Asynchronous Image Studio executions record a sample after the actual provider
call. Archival, settlement recovery and redelivery do not add another sample.

Polled asynchronous tasks, including Seedance videos, add one sample when the
task first reaches success or failure. Only the winning persisted transition
records it; pending states, transient polling errors, repeated polls, and
terminal metadata updates do not add samples. This also covers batch/Suno
polling and terminal polling failures/timeouts. Tasks do not enter the
text-request cache rate.

Tasks that return a terminal result during submission are sampled by the winning
submission claim, even when persistence later needs receipt recovery. Cross-group
retries persist the group used by the accepted attempt so later task results are
attributed to that group.

The selected window controls health, success rate, latency, TTFT, and staleness.
It does not filter `recent_events`: every visible group returns its latest 60
requests, ordered oldest to newest, even when those requests predate the selected
window. Recent-event streams and local fallbacks are retained by bounded count
rather than by age. Redis and local events share stable IDs, so a Redis recovery
can merge locally buffered outage events without duplicating successful writes.
Background maintenance removes legacy TTLs and keeps streams at the same
60-event bound, including after rollback traffic from an older release;
steady-state status reads remain read-only. A group that has never received a
request returns an empty `recent_events` array.

Long windows de-duplicate database and Redis aggregates per group and hour.
When both sources cover the same hour, the larger aggregate is retained and
the latest live sample timestamp is preserved. This avoids double-counting and
prevents a partial Redis bucket after a restart from replacing a more complete
persisted bucket.

`sampled_at` and `updated_at` represent the latest observed request timestamp,
not response generation time. Old samples are marked `stale` and classified as
`unknown` even when their historical success rate was high. This prevents an
idle or disconnected group from appearing healthy indefinitely.

The `auto` group is an aggregate of the configured auto-group members that are
also visible to the user. Each member is counted once, including legacy lists
with duplicate entries. It never exposes metrics for a hidden group.

Previously dropped samples are not reconstructed by these fixes. Realtime
WebSocket sessions still lack per-response health sampling and are excluded from
the ordinary relay completion hook; a connection closing must not be counted as
one successful request.

Cache hit rate always uses the last 24 hours, independently of the selected
health window. It is the share of eligible successful text requests with
reported, non-estimated usage whose cached input exceeds 30% of the normalized
prompt context. Recognized OpenAI GPT-4o, GPT-4.1/4.5, GPT-5/6, o-series and
Codex models require at least 1,024 normalized input tokens. The model reported
by the upstream takes precedence over its mapped request model. Models with
unknown cache requirements keep their existing eligibility.

For eligible lengths, streaming requests with zero cache-read tokens count as
misses. Non-streaming requests need a positive cache read to enter the sample.
The original client stream flag applies even when the relay streams internally.
Short requests still contribute to health and request counts.

Redis v6 counters accumulate samples under this rule. Earlier counters combine
different input lengths and cannot be converted. During a rolling update the
rate covers requests sampled by updated instances. It covers a full window
after all traffic has used the new rule for 24 hours. The card hides the rate
when Redis is unavailable or there are no hits.
