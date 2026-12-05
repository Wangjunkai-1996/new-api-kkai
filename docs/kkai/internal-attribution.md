# KKAI Internal Attribution

NewAPI attaches authenticated request attribution only when the final upstream
origin is explicitly allowlisted. Private address ranges, localhost, and DNS
suffixes are not trusted implicitly.

## Sender Configuration

Both variables must be set together:

- `KKAI_ATTRIBUTION_ORIGINS`: comma-separated absolute origins.
- `KKAI_ATTRIBUTION_SECRET`: a shared secret of at least 32 bytes.

Example:

```text
KKAI_ATTRIBUTION_ORIGINS=https://guard.internal.example:8443,wss://guard.internal.example:9443
KKAI_ATTRIBUTION_SECRET=<random secret with at least 32 bytes>
```

For Sub2 Responses deployments, set `KKAI_SUB2_RESPONSES_ORIGINS` to the
subset of signing origins that run the trusted Sub2 gateway. The file-based
equivalent is the optional `sub2_responses_origins` array alongside `origins`
and `secret`. An empty list disables trust in Sub2-specific billing and retry
signals. A listed origin must also appear in the signing allowlist.

Origins are matched by normalized scheme, host, and effective port. Paths,
queries, fragments, and user information are forbidden in allowlist entries.
`https` and `wss` are distinct schemes. An omitted default port is equivalent
to its explicit form, such as `https://host` and `https://host:443`.
WebSocket handshakes first match their `ws`/`wss` origin; when it is not listed,
they may use the corresponding listed `http`/`https` origin for the signed GET.
The receiver must configure the same origin used for signing.

When all three sender settings are unset in the environment, NewAPI reads
`KKAI_ATTRIBUTION_CONFIG_FILE`, which defaults to `/data/kkai-attribution.json`.
The file must be a regular file readable by its owner only (for example, mode
`0600`). If the default file is absent, NewAPI strips incoming attribution
headers and runs with signing disabled. A partial environment configuration,
an invalid file or origin, or a weak secret stops NewAPI during startup.

## Signed Envelope

The envelope contains request ID, numeric user/token/channel identifiers,
multi-key index, model, source, version, Unix timestamp, random nonce, and an
HMAC-SHA256 signature. It never contains the token name, API key, request body,
or upstream credential.

The signature binds the HTTP method, exact origin, escaped path, raw query, and
all attribution claims. A `Host` override that differs from the allowlisted URL
origin is rejected.

For an allowlisted relay, NewAPI also forwards a valid client-provided
conversation header as `X-Session-Id`. This header is a selector within the
verified user and token identity, not a signed identity claim. Requests without
an explicit conversation header cannot acquire a persistent Cyber session block.
`prompt_cache_key` and request text are not conversation identifiers.

NewAPI's 60-second Cyber cooldown uses the same original client conversation
header, scoped with the authenticated user and token IDs. Requests without a
valid explicit conversation header have no persistent NewAPI cooldown. Older
token-wide cooldown keys are not read. WebSocket `response.create` turns reuse
the handshake's conversation header; a handshake without one cannot acquire a
persistent cooldown.

## Receiver Contract

Receivers must use `pkg/kkaiattribution.Verifier` or implement the same
canonical envelope. The provided `NonceStore` must reserve each nonce atomically
until the signed envelope leaves its accepted time window. A process-local map
is insufficient when more than one receiver instance is running.

Every redirect strips all current and legacy attribution headers before the
next request. Redirected requests are not re-signed, so an allowlisted service
must expose its final endpoint directly.
