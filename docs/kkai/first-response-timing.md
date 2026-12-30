# First Response Timing

## HTTP streaming

NewAPI requests Sub2API's own first-token measurement on OpenAI streaming
requests with `X-Sub2-TTFT: 1`. This header is set after header overrides;
nonstreaming requests and other provider types do not opt in.

Sub2API returns the winning upstream attempt's logged measurement as an SSE
comment, for example `: sub2-ttft-ms=1180`. It sends the comment only when the
existing response path commits output, before terminal data, without an
independent flush. Failed attempts that can still retry must not send a comment.
Comments inserted within an SSE event use one terminating newline so they do
not end the surrounding event.

NewAPI keeps the first valid nonnegative integer measurement per relay attempt.
Zero is valid; malformed, negative, and overflowing values are ignored.
`ResetAttemptTiming` clears this value before each controller retry. Reading the
comment does not invoke the data handler, increment response counts, or record
the first SSE timestamp.

## Responses WebSocket

Each accepted `response.create` starts a new measurement on a reused socket.
NewAPI requests `X-NewAPI-WS-TTFT: 1` only on signed Responses handshakes.
Sub2API strips the header and enables the extension only after verifying that
handshake. Both sides derive a connection-specific JSON field name from the
handshake nonce. Keep the two `wsttft/protocol.go` files and wire fixtures in
sync.

Sub2API measures arrival at the upstream reader using its per-turn clock.
Native and HTTP bridge attempts start at upstream dispatch. Passthrough uses
the accepted create time. Only the first committed content frame carries the
measurement. This adds no frame, flush or model request. NewAPI removes the
field before routing events to plugins or the client. It accepts timing only
on the current turn's first valid output, after checking stream and response
identity. A positive fractional millisecond rounds up to the next millisecond.

Nonempty output includes text, reasoning summaries, tool arguments, refusals
and media. Empty items, encrypted-only reasoning, lifecycle events, heartbeats,
`generate:false` warmups and terminal events do not establish a first token.
The first model output can precede text visible in the chat window.

NewAPI also times that same frame locally from its own request start. It uses
this duration if the gateway is older, the extension is absent, or the received
value is invalid, nonpositive or greater than the local interval. Sub2API skips
the extension on frames larger than 1 MiB minus 128 bytes to avoid exceeding the
smallest configurable read limit. Without qualifying output the WS log omits
`frt`. Neither a faster lifecycle frame nor total request time substitutes for it.

## Consume log fields

All timings are in milliseconds.

| Field | Measurement |
| --- | --- |
| `frt` | Valid Sub2API measurement, falling back to local WS first output or HTTP header latency |
| `sub2_ttft_ms` | Sub2API measurement from a valid SSE comment or WS output frame |
| `ws_first_output_ms` | NewAPI's per-turn time to receiving the first content-bearing WS frame |
| `upstream_header_ms` | NewAPI's elapsed time from request start to upstream HTTP headers |
| `first_sse_ms` | NewAPI's original first event timing, which may include lifecycle metadata on WS |

HTTP requests still omit `frt` without a valid comment or header latency.
Historical logs stay unchanged. Timing instrumentation does not change model
generation speed.

## Focused Verification

```bash
go test -race ./pkg/wsttft ./relay ./relay/channel -run 'Test(WSTTFT|ResponsesWSTTFT|ApplyInternalAttributionWSTTFT)' -count=1 -timeout=120s
go test -race ./relay/common ./relay/helper ./relay/channel ./service -run 'Test(DoRequestNegotiatesSub2TTFTForOpenAIStreams|DoRequestRecordsUpstreamHeaderTime|StreamScannerHandler_Sub2TTFT|GenerateTextOtherInfo|RelayInfoResetAttemptTiming)' -count=1 -timeout=120s
scripts/kkai/check-frt-header-patch.sh
```
