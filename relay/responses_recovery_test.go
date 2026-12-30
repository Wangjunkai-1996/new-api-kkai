package relay

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const recoveryUser = `{"role":"user","content":"same question"}`
const recoveryHistory = `{"role":"developer","content":"original history"}`
const recoveryAnswer = `{"type":"message","id":"msg_fixture","role":"assistant","status":"completed","content":[{"type":"output_text","text":"synthetic reply"}]}`

func recoveryRequest(t *testing.T, turn, input string, delta bool) responsesWSCreateRequest {
	t.Helper()
	parent := ""
	if delta {
		parent = `"previous_response_id":"resp_parent",`
	}
	body := []byte(`{"type":"response.create","model":"m",` + parent + `"client_metadata":{"session_id":"test-session","thread_id":"test-thread","turn_id":"` + turn + `"},"input":[` + input + `]}`)
	req, _, err := normalizeResponsesWSTestMessage(body)
	require.NoError(t, err)
	return req
}

func recoveryContext() (*gin.Context, *httptest.ResponseRecorder) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Set("id", 71)
	c.Set("token_id", 23)
	c.Set(string(constant.ContextKeyTenantID), int64(3))
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	return c, w
}

func recoveryRedis(t *testing.T) *miniredis.Miniredis {
	t.Helper()
	server := miniredis.RunT(t)
	old, enabled := common.RDB, common.RedisEnabled
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	common.RDB, common.RedisEnabled = client, true
	t.Cleanup(func() { require.NoError(t, client.Close()); common.RDB, common.RedisEnabled = old, enabled })
	return server
}

func TestResponsesRecoveryDeltaHistory(t *testing.T) {
	server := recoveryRedis(t)
	for _, completed := range []bool{true, false} {
		name := "interrupted"
		if completed {
			name = "completed"
		}
		t.Run(name, func(t *testing.T) {
			c, _ := recoveryContext()
			orig := responsesRetryStep(c, recoveryRequest(t, name, recoveryUser, true))
			var history []any
			require.NoError(t, common.UnmarshalJsonStr("["+recoveryHistory+"]", &history))
			orig.historyDigest = responsesHistoryDigest(history)
			prior, err := orig.claim()
			require.NoError(t, err)
			require.Empty(t, prior)
			orig.interrupted = !completed
			orig.finish(true, completed, &responsesWSMessage{body: []byte(`{"type":"response.completed","response":{"id":"resp_final","status":"completed","output":[` + recoveryAnswer + `]}}`)})
			assert.NotContains(t, server.Dump(), "original history")
			for _, prefix := range []string{"", strings.Replace(recoveryHistory, "original", "different", 1) + ",", recoveryHistory + ","} {
				input := prefix + recoveryUser
				if completed {
					input += "," + recoveryAnswer
				}
				retry := recoveryRequest(t, name, input, false)
				retry.Request.Stream = common.GetPointer(true)
				ctx, w := recoveryContext()
				info := &relaycommon.RelayInfo{}
				done, e := BeginResponsesHTTP(ctx, info, &retry.Request, retry.Body)
				if prefix != recoveryHistory+"," {
					require.Nil(t, done)
					require.NotNil(t, e)
					assert.Equal(t, 409, e.StatusCode)
					assert.Empty(t, w.Body.String())
					continue
				}
				require.Nil(t, e)
				if completed {
					require.Nil(t, done)
					assert.True(t, info.ResponsesRestored)
					assert.Contains(t, w.Body.String(), "response.completed")
					assert.NotContains(t, w.Body.String(), "synthetic reply")
				} else {
					require.NotNil(t, done)
					info.ResponsesPossiblySent = true
					done()
				}
			}
		})
	}
}

func TestResponsesRecoveryDeadlineAfterUndispatchedAttempt(t *testing.T) {
	run := func(t *testing.T, advance func(time.Duration)) {
		c, _ := recoveryContext()
		req := recoveryRequest(t, "deadline", recoveryUser, false)
		req.Request.Stream = common.GetPointer(true)
		orig := responsesRetryStep(c, req)
		prior, err := orig.claim()
		require.NoError(t, err)
		require.Empty(t, prior)
		orig.interrupted = true
		orig.finish(true, false, nil)
		advance(118 * time.Second)
		done, e := BeginResponsesHTTP(c, &relaycommon.RelayInfo{}, &req.Request, req.Body)
		require.Nil(t, e)
		require.NotNil(t, done)
		// Giving back an unused attempt must preserve the last second.
		advance(time.Second)
		done()
		done, e = BeginResponsesHTTP(c, &relaycommon.RelayInfo{}, &req.Request, req.Body)
		require.Nil(t, e)
		require.NotNil(t, done)
		// Cross the original deadline while this new owner holds the step.
		advance(2 * time.Second)
		done()
		done, e = BeginResponsesHTTP(c, &relaycommon.RelayInfo{}, &req.Request, req.Body)
		require.Nil(t, done)
		require.NotNil(t, e)
		assert.Equal(t, http.StatusConflict, e.StatusCode)
	}
	t.Run("redis", func(t *testing.T) { server := recoveryRedis(t); run(t, server.FastForward) })
	t.Run("local", func(t *testing.T) {
		enabled := common.RedisEnabled
		common.RedisEnabled = false
		t.Cleanup(func() { common.RedisEnabled = enabled })
		synctest.Test(t, func(t *testing.T) { run(t, func(d time.Duration) { time.Sleep(d); synctest.Wait() }) })
	})
}

func recoveryHandshake(turn string) *gin.Context {
	c, _ := recoveryContext()
	c.Request.Method = http.MethodGet
	h := c.Request.Header
	h.Set("Connection", "Upgrade")
	h.Set("Upgrade", "websocket")
	h.Set("Originator", "fixture")
	h.Set("User-Agent", "fixture/0.177.3 local")
	h.Set("X-Client-Request-Id", "fixture-request")
	h.Set("Session-Id", "test-session")
	h.Set("Thread-Id", "test-thread")
	h.Set("X-Codex-Turn-Metadata", `{"session_id":"test-session","thread_id":"test-thread","turn_id":"`+turn+`","request_kind":"turn"}`)
	return c
}

func interruptRecoveryStep(t *testing.T, turn string, req responsesWSCreateRequest) {
	t.Helper()
	orig := responsesRetryStep(recoveryHandshake(turn), req)
	orig.ws = true
	prior, err := orig.claim()
	require.NoError(t, err)
	require.Empty(t, prior)
	orig.interrupted = true
	orig.finish(true, false, nil)
}

func waitForHTTPRecovery(t *testing.T, c *gin.Context, req responsesWSCreateRequest) {
	t.Helper()
	step := responsesRetryStep(c, req)
	step.ws = true
	prior, err := step.claim()
	require.NoError(t, err)
	require.NotEmpty(t, prior)
	e := step.resume(t.Context(), prior, req, &responsesWSCallState{})
	require.NotNil(t, e)
	if step.tools {
		require.Equal(t, http.StatusConflict, e.StatusCode)
		return
	}
	require.Equal(t, http.StatusServiceUnavailable, e.StatusCode)
}

func TestResponsesRecoveryHintAfterVerifiedReconnect(t *testing.T) {
	server := recoveryRedis(t)
	t.Setenv("KKAI_RESPONSES_FAST_FALLBACK", "true")
	const turn = "single"
	req := recoveryRequest(t, turn, recoveryHistory+","+recoveryUser, false)
	req.Request.Stream = common.GetPointer(true)
	interruptRecoveryStep(t, turn, req)
	assert.False(t, ConsumeResponsesHTTPHint(recoveryHandshake(turn)))
	drift := recoveryRequest(t, turn, strings.Replace(recoveryHistory, "original", "wrong", 1)+","+recoveryUser, false)
	drift.Request.Stream = common.GetPointer(true)
	wrong := responsesRetryStep(recoveryHandshake(turn), drift)
	wrong.ws = true
	prior, err := wrong.claim()
	require.NoError(t, err)
	e := wrong.resume(t.Context(), prior, drift, &responsesWSCallState{})
	require.NotNil(t, e)
	require.Equal(t, http.StatusConflict, e.StatusCode)
	assert.False(t, ConsumeResponsesHTTPHint(recoveryHandshake(turn)))

	waitForHTTPRecovery(t, recoveryHandshake(turn), req)
	for _, change := range []func(*gin.Context){
		func(c *gin.Context) { c.Set("id", 1) },
		func(c *gin.Context) { c.Set("token_id", 1) },
		func(c *gin.Context) { c.Set(string(constant.ContextKeyTenantID), int64(1)) },
		func(c *gin.Context) { c.Request.Header.Set("Session-Id", "other") },
		func(c *gin.Context) { c.Request.Header.Set("Thread-Id", "other") },
		func(c *gin.Context) { c.Request.Header.Set("X-Client-Request-Id", "other") },
		func(c *gin.Context) { c.Request.Header.Set("Originator", "other") },
		func(c *gin.Context) { c.Request.Header.Set("User-Agent", "fixture/0.177.4") },
		func(c *gin.Context) { c.Request.Header.Add("X-Codex-Turn-Metadata", "{}") },
		func(c *gin.Context) { c.Request.Header.Del("Upgrade") },
		func(c *gin.Context) { c.Request.Method = http.MethodPost },
	} {
		c := recoveryHandshake(turn)
		change(c)
		require.False(t, ConsumeResponsesHTTPHint(c))
	}
	assert.False(t, ConsumeResponsesHTTPHint(recoveryHandshake("other")))
	t.Setenv("KKAI_RESPONSES_FAST_FALLBACK", "false")
	assert.False(t, ConsumeResponsesHTTPHint(recoveryHandshake(turn)))
	t.Setenv("KKAI_RESPONSES_FAST_FALLBACK", "true")
	for _, raw := range []string{"same question", "fixture-request", "original history", "test-session", "test-thread"} {
		assert.NotContains(t, server.Dump(), raw)
	}
	results := make(chan bool, 2)
	for range 2 {
		c := recoveryHandshake(turn)
		go func() { results <- ConsumeResponsesHTTPHint(c) }()
	}
	require.NotEqual(t, <-results, <-results, "two concurrent handshakes must consume exactly one hint")
	waitForHTTPRecovery(t, recoveryHandshake(turn), req)
	assert.False(t, ConsumeResponsesHTTPHint(recoveryHandshake(turn)))
	c, _ := recoveryContext()
	done, e := BeginResponsesHTTP(c, &relaycommon.RelayInfo{}, &drift.Request, drift.Body)
	require.Nil(t, done)
	require.NotNil(t, e)
	assert.Equal(t, http.StatusConflict, e.StatusCode)
	info := &relaycommon.RelayInfo{}
	done, e = BeginResponsesHTTP(c, info, &req.Request, req.Body)
	require.Nil(t, e)
	require.NotNil(t, done)
	info.ResponsesPossiblySent = true
	info.StreamStatus = relaycommon.NewStreamStatus()
	done()
	done, e = BeginResponsesHTTP(c, &relaycommon.RelayInfo{}, &req.Request, req.Body)
	require.Nil(t, done)
	require.NotNil(t, e)
	assert.Equal(t, http.StatusConflict, e.StatusCode)
}

func TestResponsesRecoveryHintVeto(t *testing.T) {
	t.Setenv("KKAI_RESPONSES_FAST_FALLBACK", "true")
	for _, kind := range []string{"tool", "parallel_before", "parallel_after", "other_model", "other_request", "persistent_hint", "old_client", "hint_expired", "too_late", "slow_post", "handback", "settled", "store_unavailable"} {
		t.Run(kind, func(t *testing.T) {
			server := recoveryRedis(t)
			const tool = `{"type":"function_call_output","call_id":"fixture_call","output":"ok"}`
			input := recoveryUser
			if kind == "tool" {
				input = tool
			}
			req := recoveryRequest(t, kind, input, false)
			req.Request.Stream = common.GetPointer(true)
			interruptRecoveryStep(t, kind, req)
			parallel := func() {
				other := recoveryRequest(t, kind, tool, false)
				if kind == "other_model" {
					other = req
					other.Request.Model = "other"
				}
				step := responsesRetryStep(recoveryHandshake(kind), other)
				step.ws = true
				prior, err := step.claim()
				require.NoError(t, err)
				require.Empty(t, prior)
				step.finish(true, false, nil)
			}
			c := recoveryHandshake(kind)
			switch kind {
			case "parallel_before":
				parallel()
			case "old_client":
				c.Request.Header.Set("User-Agent", "fixture/0.150.0")
			case "too_late":
				server.FastForward(106 * time.Second)
			}
			waitForHTTPRecovery(t, c, req)
			switch kind {
			case "parallel_after", "other_model":
				parallel()
			case "other_request":
				other := recoveryHandshake(kind)
				other.Request.Header.Set("X-Client-Request-Id", "other-request")
				waitForHTTPRecovery(t, other, req)
				assert.False(t, ConsumeResponsesHTTPHint(other))
			case "persistent_hint":
				server.SetTTL(handshakeTurn(c), 0)
			case "hint_expired":
				server.FastForward(15 * time.Second)
			case "slow_post":
				require.True(t, ConsumeResponsesHTTPHint(recoveryHandshake(kind)))
				server.FastForward(120 * time.Second)
				post, _ := recoveryContext()
				done, e := BeginResponsesHTTP(post, &relaycommon.RelayInfo{}, &req.Request, req.Body)
				require.Nil(t, done)
				require.NotNil(t, e)
				require.Equal(t, http.StatusConflict, e.StatusCode)
			case "handback", "settled":
				post, _ := recoveryContext()
				info := &relaycommon.RelayInfo{}
				done, e := BeginResponsesHTTP(post, info, &req.Request, req.Body)
				require.Nil(t, e)
				require.NotNil(t, done)
				assert.False(t, ConsumeResponsesHTTPHint(recoveryHandshake(kind)))
				if kind == "settled" {
					info.StreamStatus = relaycommon.NewStreamStatus()
					info.StreamStatus.MarkCompleted()
					info.ResponsesSettled = true
					info.ResponsesCompleted([]byte(`{"type":"response.completed","response":{"id":"resp_final","status":"completed","output":[` + recoveryAnswer + `]}}`))
				}
				done()
			case "store_unavailable":
				server.SetError("ERR offline")
			}
			assert.False(t, ConsumeResponsesHTTPHint(recoveryHandshake(kind)))
		})
	}
}

func TestResponsesRecoveryLateHTTPText(t *testing.T) {
	server := recoveryRedis(t)
	c, _ := recoveryContext()
	const input = recoveryHistory + "," + recoveryUser
	orig := recoveryRequest(t, "late", input, false)
	orig.Request.Stream = common.GetPointer(true)
	info := &relaycommon.RelayInfo{StreamStatus: relaycommon.NewStreamStatus()}
	finish, e := BeginResponsesHTTP(c, info, &orig.Request, orig.Body)
	require.Nil(t, e)
	require.NotNil(t, finish)
	info.StreamStatus.MarkCompleted()
	info.ResponsesSettled = true
	info.ResponsesCompleted([]byte(`{"type":"response.completed","response":{"id":"resp_final","status":"completed","output":[` + recoveryAnswer + `]}}`))
	finish()
	const full = input + "," + recoveryAnswer
	// Even a hot local answer must not be replayed against a changed
	// input, partial answer, or unverified tool output.
	server.FastForward(120 * time.Second)
	for _, tc := range []struct{ name, input string }{
		{"partial", strings.Replace(full, "synthetic reply", "synthetic", 1)},
		{"history", strings.Replace(full, "original history", "different", 1)},
		{"options", full},
		{"progress", strings.Replace(full, `"status":"completed"`, `"phase":"commentary"`, 1)},
		{"tool", input + `,{"type":"function_call","call_id":"x","name":"lookup","arguments":"{}"},` + recoveryAnswer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			retry := recoveryRequest(t, "late", tc.input, false)
			retry.Request.Stream = common.GetPointer(true)
			if tc.name == "options" {
				retry.Body = []byte(strings.Replace(string(retry.Body), `"model":`, `"temperature":0,"model":`, 1))
			}
			c, w := recoveryContext()
			c.Set(common.ResponsesTimingKey, &common.ResponsesTiming{Arrival: time.Now().Add(-60 * time.Second)})
			result := &relaycommon.RelayInfo{}
			done, e := BeginResponsesHTTP(c, result, &retry.Request, retry.Body)
			require.Nil(t, done)
			require.NotNil(t, e)
			assert.Equal(t, http.StatusConflict, e.StatusCode)
			assert.False(t, result.ResponsesRestored)
			assert.Empty(t, w.Body.String())
		})
	}
	for _, age := range []time.Duration{120 * time.Second, 30*time.Minute - time.Second} {
		server.FastForward(age - 120*time.Second)
		before := server.Dump()
		retry := recoveryRequest(t, "late", full, false)
		retry.Request.Stream = common.GetPointer(true)
		c, w := recoveryContext()
		result := &relaycommon.RelayInfo{}
		done, e := BeginResponsesHTTP(c, result, &retry.Request, retry.Body)
		require.Nil(t, done)
		require.Nil(t, e)
		assert.Equal(t, before, server.Dump())
		assert.True(t, result.ResponsesRestored)
		assert.Equal(t, 1, strings.Count(w.Body.String(), "event: response.completed"))
		assert.Contains(t, w.Body.String(), "resp_final")
		assert.NotContains(t, w.Body.String(), "synthetic reply")
		assert.NotContains(t, w.Body.String(), "output_item")
	}
}

func summaryRequest(t *testing.T, trigger, phase, input string) responsesWSCreateRequest {
	t.Helper()
	meta, err := common.Marshal(`{"request_kind":"compaction","compaction":{"implementation":"responses","strategy":"memento","trigger":"` + trigger + `","phase":"` + phase + `"}}`)
	require.NoError(t, err)
	body := `{"model":"m","stream":true,"tools":[],"client_metadata":{"session_id":"s","thread_id":"th","turn_id":"summary","x-codex-turn-metadata":` + string(meta) + `},"input":[` + input + `]}`
	req := responsesWSCreateRequest{Body: []byte(body)}
	require.NoError(t, common.Unmarshal(req.Body, &req.Request))
	return req
}

func TestResponsesRecoveryCompaction(t *testing.T) {
	t.Setenv("KKAI_RESPONSES_REASONING_RECEIPTS", "true")
	const history = recoveryHistory + `,{"type":"function_call","call_id":"call_1","name":"lookup"},{"type":"function_call_output","call_id":"call_1","output":"prior result"},` + recoveryUser
	const reasoning = `{"type":"reasoning","id":"rs","status":null,"summary":[],"encrypted_content":"opaque"}`
	for _, tc := range []struct {
		name, trigger, phase, prefix string
		restore                      bool
	}{
		{"manual", "manual", "standalone_turn", reasoning, true},
		{"before turn", "auto", "pre_turn", strings.Replace(reasoning, "null", `"completed"`, 1), true},
		{"after tool", "auto", "mid_turn", reasoning, true},
		{"unrecognized", "auto", "other", reasoning, false},
		{"tool output", "auto", "mid_turn", `{"type":"function_call","name":"lookup","call_id":"call_2"}`, false},
		{"unfinished", "auto", "mid_turn", strings.Replace(reasoning, "null", `"in_progress"`, 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := recoveryRedis(t)
			req := summaryRequest(t, tc.trigger, tc.phase, history)
			c, _ := recoveryContext()
			owner := &relaycommon.RelayInfo{StreamStatus: relaycommon.NewStreamStatus()}
			finish, e := BeginResponsesHTTP(c, owner, &req.Request, req.Body)
			require.Nil(t, e)
			require.NotNil(t, finish)
			owner.StreamStatus.MarkCompleted()
			owner.ResponsesSettled = true
			owner.ResponsesCompleted([]byte(`{"type":"response.completed","response":{"id":"resp","status":"completed","output":[` + tc.prefix + "," + recoveryAnswer + `]}}`))
			finish()
			assert.NotContains(t, server.Dump(), "synthetic reply")
			assert.NotContains(t, server.Dump(), "opaque")

			c, w := recoveryContext()
			info := &relaycommon.RelayInfo{}
			done, e := BeginResponsesHTTP(c, info, &req.Request, req.Body)
			require.Nil(t, done, "a retry must never dispatch another request")
			require.Equal(t, tc.restore, info.ResponsesRestored)
			if !tc.restore {
				require.NotNil(t, e)
				assert.Equal(t, http.StatusConflict, e.StatusCode)
				assert.Empty(t, w.Body.String())
				return
			}
			require.Nil(t, e)
			body := w.Body.String()
			assert.Equal(t, 1, strings.Count(body, "synthetic reply"))
			assert.Equal(t, 1, strings.Count(body, "event: response.completed"))
			assert.NotContains(t, body, "opaque")
			assert.NotContains(t, body, "function_call")
			assert.NotContains(t, body, "prior result")

			// The same step in a different phase must not receive cached text.
			other := summaryRequest(t, tc.trigger, "other", history)
			c, w = recoveryContext()
			done, e = BeginResponsesHTTP(c, &relaycommon.RelayInfo{}, &other.Request, other.Body)
			require.Nil(t, done)
			require.NotNil(t, e)
			assert.Equal(t, http.StatusConflict, e.StatusCode)
			assert.Empty(t, w.Body.String())
		})
	}
}

func TestResponsesRecoveryCompactionPending(t *testing.T) {
	enabled := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = enabled })
	synctest.Test(t, func(t *testing.T) {
		req := summaryRequest(t, "manual", "standalone_turn", recoveryUser)
		c, _ := recoveryContext()
		// The virtual clock stops before the local record's expiry timer.
		defer localWSSteps.Delete(responsesRetryStep(c, req).key)
		owner := &relaycommon.RelayInfo{StreamStatus: relaycommon.NewStreamStatus()}
		finish, e := BeginResponsesHTTP(c, owner, &req.Request, req.Body)
		require.Nil(t, e)
		require.NotNil(t, finish)

		// The original request completes after the normal retry budget.
		time.AfterFunc(4050*time.Millisecond, func() {
			owner.StreamStatus.MarkCompleted()
			owner.ResponsesSettled = true
			owner.ResponsesCompleted([]byte(`{"type":"response.completed","response":{"id":"resp","status":"completed","output":[` + recoveryAnswer + `]}}`))
			finish()
		})
		stopped, empty := recoveryContext()
		ctx, cancel := context.WithCancel(stopped.Request.Context())
		stopped.Request = stopped.Request.WithContext(ctx)
		time.AfterFunc(100*time.Millisecond, cancel)
		aborted := &relaycommon.RelayInfo{}
		done, _ := BeginResponsesHTTP(stopped, aborted, &req.Request, req.Body)
		require.Nil(t, done)
		assert.False(t, aborted.ResponsesRestored)
		assert.Empty(t, empty.Body.String())

		retry, w := recoveryContext()
		info := &relaycommon.RelayInfo{}
		done, e = BeginResponsesHTTP(retry, info, &req.Request, req.Body)
		require.Nil(t, done)
		require.Nil(t, e)
		require.True(t, info.ResponsesRestored)
		assert.Equal(t, 1, strings.Count(w.Body.String(), "synthetic reply"))
	})
}

func TestResponsesRecoveryInFlightUpload(t *testing.T) {
	for _, tc := range []struct {
		name         string
		age, ingress time.Duration
		admit        bool
	}{
		{"in_time", 145, 65, true},
		{"late_arrival", 145, 24, false},
		{"stalled", 245, 150, false},
		{"tool_batch", 145, 65, false},
		{"stopped", 145, 65, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := recoveryRedis(t)
			input := recoveryUser
			if tc.name == "tool_batch" {
				input += `,{"type":"function_call_output","call_id":"call_1","output":"ok"}`
			}
			req := recoveryRequest(t, tc.name, input, false)
			req.Request.Stream = common.GetPointer(true)
			orig := responsesRetryStep(recoveryHandshake(tc.name), req)
			orig.ws = true
			prior, err := orig.claim()
			require.NoError(t, err)
			require.Empty(t, prior)
			orig.interrupted, orig.stopped = true, tc.name == "stopped"
			orig.finish(true, false, nil)
			server.FastForward(tc.age * time.Second)
			var results [2]int
			var wg sync.WaitGroup
			for i := range results {
				c, _ := recoveryContext()
				c.Set(common.ResponsesTimingKey, &common.ResponsesTiming{Arrival: time.Now().Add(-tc.ingress * time.Second)})
				wg.Go(func() {
					info := &relaycommon.RelayInfo{}
					request := req.Request
					done, e := BeginResponsesHTTP(c, info, &request, req.Body)
					if done != nil {
						assert.Nil(t, e)
						results[i] = http.StatusOK
						info.ResponsesPossiblySent = true
						done()
					} else if e != nil {
						results[i] = e.StatusCode
					}
				})
			}
			wg.Wait()
			if tc.admit {
				assert.ElementsMatch(t, []int{http.StatusOK, http.StatusConflict}, results[:])
			} else {
				assert.Equal(t, [2]int{http.StatusConflict, http.StatusConflict}, results)
			}
		})
	}
}

func TestResponsesRecoveryRejectsInvalidDone(t *testing.T) {
	recoveryRedis(t)
	for _, tc := range []struct{ name, fields string }{
		{"missing_id", `"status":"completed"`},
		{"blank_id", `"status":"completed","id":" "`},
		{"unfinished", `"status":"in_progress","id":"resp"`},
		{"failed", `"status":"completed","id":"resp","error":{"code":"server_error"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := recoveryRequest(t, tc.name, recoveryUser, false)
			req.Request.Stream = common.GetPointer(true)
			c, _ := recoveryContext()
			info := &relaycommon.RelayInfo{StreamStatus: relaycommon.NewStreamStatus()}
			finish, e := BeginResponsesHTTP(c, info, &req.Request, req.Body)
			require.Nil(t, e)
			require.NotNil(t, finish)
			info.ResponsesCompleted([]byte(`{"type":"response.done","response":{` + tc.fields + `,"output":[` + recoveryAnswer + `]}}`))
			info.StreamStatus.MarkCompleted()
			info.ResponsesSettled = true
			finish()
			retry, w := recoveryContext()
			done, e := BeginResponsesHTTP(retry, &relaycommon.RelayInfo{}, &req.Request, req.Body)
			require.Nil(t, done)
			require.NotNil(t, e)
			assert.Equal(t, http.StatusConflict, e.StatusCode)
			assert.Empty(t, w.Body.String())
		})
	}
}

func TestResponsesRecoveryCreatedDisconnect(t *testing.T) {
	const created = `{"type":"response.created","response":{"id":"r","status":"in_progress","output":[]}}`
	const search = `,"tools":[{"type":"web_search"},{"type":"function","name":"lookup","parameters":{"const":9007199254740993}},{"type":"web_search_preview"}]`
	for _, tc := range []struct {
		name, first, next, options string
	}{
		{"empty", strings.Replace(created, `"output":[]`, `"output":[]`+search, 1), "", search},
		{"tool", created, `{"type":"response.output_item.added","item":{"type":"function_call","call_id":"a","name":"lookup"}}`, search},
		{"search", created, `{"type":"response.web_search_call.in_progress","item_id":"a"}`, search},
		{"text", created, `{"type":"response.output_text.delta","delta":"already seen"}`, ""},
		{"progress", created, `{"type":"response.in_progress","response":{"id":"r","status":"in_progress","output":[]}}`, ""},
		{"second_creation", created, created, ""},
		{"usage", strings.Replace(created, `"output":[]`, `"output":[],"usage":{"input_tokens":1}`, 1), "", ""},
		{"inline_tool", strings.Replace(created, `"output":[]`, `"output":[{"type":"function_call","call_id":"a"}]`, 1), "", ""},
		{"tool_calls", strings.Replace(created, `"output":[]`, `"output":[],"tool_calls":[{"id":"a"}]`, 1), "", ""},
		{"envelope_tool", strings.Replace(created, `"response":`, `"item":{"type":"custom_tool_call"},"response":`, 1), "", ""},
		{"missing_output", strings.Replace(created, `,"output":[]`, "", 1), "", ""},
		{"mcp", created, "", `,"tools":[{"type":"mcp","server_label":"remote"}]`},
		{"upstream_mcp", strings.Replace(created, `"output":[]`, `"output":[],"tools":[{"type":"mcp"}]`, 1), "", ""},
		{"forced_search_string", created, "", search + `,"tool_choice":"web_search"`},
		{"forced_without_declaration", created, "", `,"tool_choice":"web_search"`},
		{"forced_search", created, "", search + `,"tool_choice":{"type":"web_search"}`},
		{"required_search", created, "", search + `,"tool_choice":"required"`},
		{"nested_search", created, "", `,"tools":[{"type":"namespace","name":"nested","tools":[{"type":"web_search"}]}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newResponsesWSBillingFixture(t, model.MembershipEnabled(), 500000, 200000)
			body := `{"model":"ws-wallet-cancel","stream":true,"client_metadata":{"session_id":"s","thread_id":"th","turn_id":"` + common.NewRequestId() + `"},"input":[` + recoveryUser + `]` + tc.options + "}"
			c, finished := f.startCreate(t, "original", `{"type":"response.create",`+body[1:])
			defer common.CleanupBodyStorage(c)
			require.NoError(t, f.upstream.WriteMessage(websocket.TextMessage, []byte(tc.first)))
			if tc.next != "" {
				require.NoError(t, f.upstream.WriteMessage(websocket.TextMessage, []byte(tc.next)))
			}
			require.NoError(t, f.upstream.Close())
			select {
			case outcome := <-finished:
				require.NotNil(t, outcome)
			case <-time.After(5 * time.Second):
				t.Fatal("upstream disconnect did not settle")
			}
			post := f.context(httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body)), "retry")
			defer common.CleanupBodyStorage(post)
			common.SetContextKey(post, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
			common.SetContextKey(post, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: true})
			var req responsesWSCreateRequest
			require.NoError(t, common.UnmarshalBodyReusable(post, &req.Request))
			info := &relaycommon.RelayInfo{OriginModelName: req.Request.Model, Request: &req.Request, RelayMode: relayconstant.RelayModeResponses, RelayFormat: types.RelayFormatOpenAIResponses}
			done, apiErr := BeginResponsesHTTP(post, info, &req.Request, []byte(body))
			if apiErr == nil {
				require.NotNil(t, done)
				_, outbound, closer, prepareErr := PrepareResponsesRequest(post, info, &req.Request)
				if tc.name != "empty" {
					done()
					require.Nil(t, outbound)
					require.NotNil(t, prepareErr)
					assert.Equal(t, http.StatusConflict, prepareErr.StatusCode)
					return
				}
				require.Nil(t, prepareErr)
				data, err := io.ReadAll(outbound)
				require.NoError(t, err)
				require.NoError(t, closer.Close())
				assert.NotContains(t, string(data), "web_search")
				assert.Contains(t, string(data), "lookup")
				assert.Contains(t, string(data), "9007199254740993")
				info.ResponsesPossiblySent = true
				done()
				done, apiErr = BeginResponsesHTTP(post, info, &req.Request, []byte(body))
			} else {
				require.NotEqual(t, "empty", tc.name)
			}
			require.Nil(t, done)
			require.NotNil(t, apiErr)
			assert.Equal(t, http.StatusConflict, apiErr.StatusCode)
		})
	}
}

func TestResponsesRecoveryDispatchSafety(t *testing.T) {
	recoveryRedis(t)
	for _, tc := range []struct {
		name, options, input string
		allow                bool
	}{
		{"client_tools", `"tools":[{"type":"web_search"},{"type":"namespace","name":"local","tools":[{"type":"function","name":"read"}]}],`, recoveryUser, true},
		{"completed_batch", "", `{"type":"function_call","call_id":"a","name":"local"},{"type":"function_call_output","call_id":"a","output":"ok"},` + recoveryAnswer + "," + recoveryUser, true},
		{"unresolved_batch", "", `{"type":"function_call_output","call_id":"a","output":"ok"},` + recoveryUser, false},
		{"summary_without_completion", "", recoveryUser, false},
		{"hosted_mcp", `"tools":[{"type":"mcp","server_label":"write"}],`, recoveryUser, false},
		{"nested_mcp", `"tools":[{"type":"namespace","tools":[{"type":"mcp"}]}],`, recoveryUser, false},
		{"background", `"background":true,`, recoveryUser, false},
		{"conversation", `"conversation":"other",`, recoveryUser, false},
		{"unrecognized", `"tools":[{"type":"other"}],`, recoveryUser, false},
		{"inline_mcp", "", `{"type":"additional_tools","role":"developer","tools":[{"type":"mcp"}]},` + recoveryUser, false},
		{"file_reference", "", `{"role":"user","content":[{"type":"input_file","file_id":"private"}]}`, false},
		{"forced_action", `"tool_choice":{"type":"mcp"},`, recoveryUser, false},
		{"reference", "", `{"type":"item_reference","id":"private"},` + recoveryUser, false},
		{"tool_output", "", `{"type":"function_call_output","call_id":"call_x","output":"ok"}`, false},
		{"cancelled", "", recoveryUser, false},
		{"first_override", "", recoveryUser, false},
		{"batch_override", "", recoveryUser, false},
		{"retry_override", "", recoveryUser, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"model":"m","stream":true,` + tc.options + `"client_metadata":{"session_id":"s","thread_id":"th","turn_id":"` + tc.name + `"},"input":[` + tc.input + `]}`)
			if tc.name == "summary_without_completion" {
				body = summaryRequest(t, "manual", "standalone_turn", tc.input).Body
			}
			var req responsesWSCreateRequest
			require.NoError(t, common.Unmarshal(body, &req.Request))
			for i := 0; i < 2; i++ {
				c, _ := recoveryContext()
				info := &relaycommon.RelayInfo{OriginModelName: "m", Request: &req.Request, RelayMode: relayconstant.RelayModeResponses, RelayFormat: types.RelayFormatOpenAIResponses}
				finish, apiErr := BeginResponsesHTTP(c, info, &req.Request, body)
				if i == 1 && !tc.allow && tc.name != "retry_override" {
					require.Nil(t, finish)
					require.NotNil(t, apiErr)
					require.Equal(t, http.StatusConflict, apiErr.StatusCode)
					return
				}
				require.Nil(t, apiErr)
				require.NotNil(t, finish)
				common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
				override := (tc.name == "first_override" && i == 0) || (tc.name == "retry_override" && i == 1)
				if override {
					common.SetContextKey(c, constant.ContextKeyChannelParamOverride, map[string]any{"tools": []any{map[string]any{"type": "mcp"}}})
				}
				if tc.name == "batch_override" && i == 0 {
					common.SetContextKey(c, constant.ContextKeyChannelParamOverride, map[string]any{"input": []any{map[string]any{"type": "function_call_output", "call_id": "a", "output": "ok"}}})
				}
				_, _, closer, apiErr := PrepareResponsesRequest(c, info, &req.Request)
				if closer != nil {
					require.NoError(t, closer.Close())
				}
				if i == 1 && override {
					finish()
					require.NotNil(t, apiErr)
					require.Equal(t, http.StatusConflict, apiErr.StatusCode)
					return
				}
				require.Nil(t, apiErr)
				info.ResponsesPossiblySent = true
				info.StreamStatus = relaycommon.NewStreamStatus()
				if tc.name == "hosted_mcp" || tc.name == "cancelled" {
					info.StreamStatus.MarkNoEvent("", 0)
				} else {
					info.ResponsesEarlyFailure = true
				}
				if tc.name == "cancelled" {
					ctx, cancel := context.WithCancel(c.Request.Context())
					cancel()
					c.Request = c.Request.WithContext(ctx)
				}
				finish()
			}
		})
	}
}
