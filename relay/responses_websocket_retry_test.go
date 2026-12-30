package relay

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponsesWSRetryAcrossSlots(t *testing.T) {
	server := miniredis.RunT(t)
	old, enabled := common.RDB, common.RedisEnabled
	t.Cleanup(func() { common.RDB, common.RedisEnabled = old, enabled })
	common.RedisEnabled = true
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set("id", 123)
	c.Set("token_id", 456)
	const msg = `{"type":"response.create","model":"m","previous_response_id":"old","client_metadata":{"turn_id":"turn-A","session_id":"session-A","thread_id":"thread-A"},"input":[{"role":"user","content":"synthetic prompt"}]}`
	create, _, err := normalizeResponsesWSTestMessage([]byte(msg))
	require.NoError(t, err)
	// Separate connections to the same store model old and new serving processes.
	var slots [2]*wsRetryStep
	for i := range slots {
		client := redis.NewClient(&redis.Options{Addr: server.Addr()})
		t.Cleanup(func() { require.NoError(t, client.Close()) })
		common.RDB = client
		slots[i] = responsesRetryStep(c, create)
		require.NotNil(t, slots[i])
	}
	var wg sync.WaitGroup
	var results [2]string
	var errs [2]error
	for i := range slots {
		wg.Go(func() { results[i], errs[i] = slots[i].claim() })
	}
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	owner := 0
	if results[0] != "" {
		owner = 1
	}
	require.Empty(t, results[owner])
	require.NotEmpty(t, results[1-owner])
	conflict := slots[1-owner].resume(t.Context(), results[1-owner], create, &responsesWSCallState{})
	require.NotNil(t, conflict)
	assert.Equal(t, http.StatusServiceUnavailable, conflict.StatusCode)
	slots[owner].historyDigest = responsesHistoryDigest([]any{map[string]any{"role": "developer", "content": "prior history"}})
	slots[owner].finish(true, true, &responsesWSMessage{body: []byte(`{"type":"response.completed","response":{"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"synthetic answer"}]}]}}`)})
	retry := create
	retry.StreamID = "new"
	retry.Request.PreviousResponseID = ""
	retry.Request.Input = common.RawMessage(`[{"role":"developer","content":"prior history"},{"role":"user","content":"synthetic prompt"},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"synthetic answer"}]}]`)
	step := responsesRetryStep(c, retry)
	receipt, err := step.claim()
	require.NoError(t, err)
	require.NotEmpty(t, receipt)
	state := &responsesWSCallState{}
	require.Nil(t, step.resume(t.Context(), receipt, retry, state))
	require.NotNil(t, state.terminal)
	assert.Contains(t, string(state.terminal.body), `"stream_id":"new"`)
	assert.Contains(t, string(state.terminal.body), `"id":"resp_1"`)
	assert.NotContains(t, string(state.terminal.body), "synthetic answer")
	assert.NotContains(t, server.Dump(), "synthetic")
	assert.NotContains(t, server.Dump(), "thread-A")
	for _, extra := range []string{`"status":"in_progress",`, `"phase":"commentary",`, `"extra_output":"unverified",`} {
		partial := retry
		partial.Request.Input = common.RawMessage(strings.Replace(string(retry.Request.Input), `"role":"assistant"`, extra+`"role":"assistant"`, 1))
		current := responsesRetryStep(c, partial)
		require.NotNil(t, current)
		rejected := current.resume(t.Context(), receipt, partial, &responsesWSCallState{})
		require.NotNil(t, rejected)
		assert.Equal(t, http.StatusServiceUnavailable, rejected.StatusCode)
	}
	conflict = slots[owner].resume(t.Context(), receipt, create, &responsesWSCallState{})
	require.NotNil(t, conflict)
	assert.Equal(t, http.StatusServiceUnavailable, conflict.StatusCode)
	assert.Contains(t, conflict.Error(), "恢复")
	// A completed tool creates another billable step inside the same turn.
	follow := create
	follow.Request.Input = common.RawMessage(`[{"type":"function_call_output","call_id":"call_a","output":"result"}]`)
	otherTurn := create
	otherTurn.Request.ClientMetadata = common.RawMessage(`{"turn_id":"turn-B","session_id":"session-A","thread_id":"thread-A"}`)
	warm := create
	warm.Generate = common.RawMessage("false")
	assert.Nil(t, responsesRetryStep(c, warm))
	next := []*wsRetryStep{responsesRetryStep(c, follow), responsesRetryStep(c, otherTurn)}
	c.Set("token_id", 457)
	next = append(next, responsesRetryStep(c, create))
	c.Set("token_id", 456)
	c.Set("id", 124)
	next = append(next, responsesRetryStep(c, create))
	c.Set("id", 123)
	c.Set(string(constant.ContextKeyTenantID), int64(2))
	next = append(next, responsesRetryStep(c, create))
	c.Set(string(constant.ContextKeyTenantID), int64(0))
	for _, other := range next {
		require.NotNil(t, other)
		prev, err := other.claim()
		require.NoError(t, err)
		assert.Empty(t, prev)
		other.finish(false, false, nil)
	}
	server.FastForward(3 * time.Minute)
	prev, err := step.claim()
	require.NoError(t, err)
	require.NotEmpty(t, prev, "a late retry must not acquire a second billable request")
	late := &responsesWSCallState{}
	require.Nil(t, step.resume(t.Context(), prev, retry, late))
	require.NotNil(t, late.terminal)
	assert.Contains(t, string(late.terminal.body), `"id":"resp_1"`)
	assert.NotContains(t, string(late.terminal.body), "synthetic answer")
	assert.Empty(t, step.replay)
	// Another slot has only the digest. A missing body cannot be invented.
	missing := retry
	missing.Request.Input = common.RawMessage(`[{"role":"developer","content":"prior history"},{"role":"user","content":"synthetic prompt"}]`)
	other := responsesRetryStep(c, missing)
	record, err := other.claim()
	require.NoError(t, err)
	require.NotEmpty(t, record)
	empty := &responsesWSCallState{}
	conflict = other.resume(t.Context(), record, missing, empty)
	require.NotNil(t, conflict)
	assert.Equal(t, http.StatusServiceUnavailable, conflict.StatusCode)
	assert.Nil(t, empty.terminal)
	assert.Empty(t, other.replay)
	server.FastForward(28 * time.Minute)
	prev, err = step.claim()
	require.NoError(t, err)
	assert.Empty(t, prev)
	slots[owner].finish(false, false, nil)
	defer step.finish(false, false, nil)
	got, err := common.RDB.Get(context.Background(), step.key).Result()
	require.NoError(t, err)
	assert.Equal(t, step.owner, got, "a stale completion cannot release a newer claim")
}

func TestResponsesWSLocalLateRetry(t *testing.T) {
	enabled := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = enabled })
	synctest.Test(t, func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Set("id", 9)
		c.Set("token_id", 4)
		const user = `{"role":"user","content":"question"}`
		const answer = `{"type":"message","id":"msg_local","role":"assistant","phase":"final_answer","status":"completed","content":[{"type":"output_text","text":"answer"}]}`
		create, _, err := normalizeResponsesWSTestMessage([]byte(`{"type":"response.create","model":"m","client_metadata":{"turn_id":"turn","thread_id":"thread","session_id":"local"},"input":[` + user + `]}`))
		require.NoError(t, err)
		step := responsesRetryStep(c, create)
		prev, err := step.claim()
		require.NoError(t, err)
		require.Empty(t, prev)
		step.finish(true, true, &responsesWSMessage{body: []byte(`{"type":"response.completed","response":{"id":"resp_local","status":"completed","output":[` + answer + `]}}`)})
		missing := create
		create.Request.Input = common.RawMessage("[" + user + "," + answer + "]")
		retry := responsesRetryStep(c, create)
		time.Sleep(121 * time.Second)
		synctest.Wait()
		lost := responsesRetryStep(c, missing)
		previous, err := lost.claim()
		require.NoError(t, err)
		require.NotEmpty(t, previous)
		restored := &responsesWSCallState{}
		require.Nil(t, lost.resume(t.Context(), previous, missing, restored))
		require.NotNil(t, restored.terminal)
		assert.Contains(t, string(lost.replay), `"text":"answer"`)
		prev, err = retry.claim()
		require.NoError(t, err)
		require.NotEmpty(t, prev)
		late := &responsesWSCallState{}
		require.Nil(t, retry.resume(t.Context(), prev, create, late))
		require.NotNil(t, late.terminal)
		assert.Contains(t, string(late.terminal.body), `"id":"resp_local"`)
		assert.Empty(t, retry.replay)
		time.Sleep(28 * time.Minute)
		synctest.Wait()
		prev, err = retry.claim()
		require.NoError(t, err)
		require.Empty(t, prev)
		retry.finish(false, false, nil)
	})
}

func TestResponsesWSRetryEventIdentity(t *testing.T) {
	enabled := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = enabled })
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set("id", 1)
	c.Set("token_id", 1)
	create, _, err := normalizeResponsesWSTestMessage([]byte(`{"type":"response.create","model":"m","input":"test"}`))
	require.NoError(t, err)
	assert.Nil(t, responsesRetryStep(c, create), "prompt alone cannot identify a request")
	create.EventID = common.NewRequestId()
	first := responsesRetryStep(c, create)
	prev, err := first.claim()
	require.NoError(t, err)
	require.Empty(t, prev)
	first.finish(false, false, nil)
	retry := responsesRetryStep(c, create)
	prev, err = retry.claim()
	require.NoError(t, err)
	require.Empty(t, prev, "pre-dispatch failure must release admission")
	retry.finish(true, false, nil)
	create.Body = []byte(`{ "input" : "test", "model" : "m" }`)
	current := responsesRetryStep(c, create)
	current.ws = true
	prev, err = current.claim()
	require.NoError(t, err)
	require.NotEmpty(t, prev)
	state := &responsesWSCallState{}
	require.Nil(t, current.resume(t.Context(), prev, create, state))
	defer current.finish(true, false, nil)
	require.Nil(t, state.terminal)
	other, err := responsesRetryStep(c, create).claim()
	require.NoError(t, err)
	assert.NotEmpty(t, other, "the retry owns this event until it settles")
}

func TestResponsesRetryHTTPWaitsForSettlement(t *testing.T) {
	enabled := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = enabled })
	synctest.Test(t, func(t *testing.T) {
		const start = `{"model":"m","stream":true,"client_metadata":{"session_id":"http","thread_id":"th","turn_id":"settling"},"input":[{"role":"user","content":"fixture"}`
		const answer = `{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"received"}]}`
		original := responsesWSCreateRequest{Body: []byte(start + `]}`)}
		retry := responsesWSCreateRequest{Body: []byte(start + "," + answer + `]}`)}
		require.NoError(t, common.Unmarshal(original.Body, &original.Request))
		require.NoError(t, common.Unmarshal(retry.Body, &retry.Request))
		newRequest := func() (*gin.Context, *httptest.ResponseRecorder) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			c.Set("id", 9)
			c.Set("token_id", 4)
			return c, w
		}
		c, _ := newRequest()
		owner := &relaycommon.RelayInfo{StreamStatus: relaycommon.NewStreamStatus()}
		finish, apiErr := BeginResponsesHTTP(c, owner, &original.Request, original.Body)
		require.Nil(t, apiErr)
		require.NotNil(t, finish)
		owner.ResponsesPossiblySent = true
		owner.StreamStatus.MarkCompleted()
		require.NotNil(t, owner.ResponsesCompleted)
		owner.ResponsesCompleted([]byte(`{"type":"response.completed","response":{"id":"resp_http","status":"completed","output":[` + answer + `],"usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}}`))
		// A client without a full answer must never take over a pending request.
		other, _ := newRequest()
		done, dup := BeginResponsesHTTP(other, &relaycommon.RelayInfo{}, &original.Request, original.Body)
		require.Nil(t, done)
		require.NotNil(t, dup)
		assert.Equal(t, http.StatusServiceUnavailable, dup.StatusCode)
		assert.Equal(t, "responses_in_progress", string(dup.GetErrorCode()))
		replay, w := newRequest()
		info := &relaycommon.RelayInfo{}
		returned := make(chan bool, 1)
		go func() {
			done, dup := BeginResponsesHTTP(replay, info, &retry.Request, retry.Body)
			returned <- done == nil && dup == nil && info.ResponsesRestored
		}()
		synctest.Wait()
		require.Empty(t, returned)
		owner.ResponsesSettled = true
		finish()
		require.True(t, <-returned)
		assert.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		assert.Contains(t, w.Body.String(), "event: response.completed")
		assert.Contains(t, w.Body.String(), `"id":"resp_http"`)
		assert.Contains(t, w.Body.String(), `"total_tokens":5`)
		assert.Contains(t, w.Body.String(), `"output":[]`)
		assert.NotContains(t, w.Body.String(), "received")
		assert.Contains(t, w.Body.String(), "[DONE]")
		// A failed receipt write cannot authorize a new generation or consume the receipt.
		interrupted, empty := newRequest()
		ctx, cancel := context.WithCancel(interrupted.Request.Context())
		interrupted.Request = interrupted.Request.WithContext(ctx)
		cancel()
		again := &relaycommon.RelayInfo{}
		done, dup = BeginResponsesHTTP(interrupted, again, &retry.Request, retry.Body)
		require.Nil(t, done)
		require.Nil(t, dup)
		require.True(t, again.ResponsesRestored)
		assert.Empty(t, empty.Body.String())
		for _, kind := range []string{"task", "non-stream", "different options", "partial answer", "no answer"} {
			attempt, _ := newRequest()
			request := retry.Request
			req, body := &request, retry.Body
			switch kind {
			case "task":
				req = nil
			case "non-stream":
				request.Stream = common.GetPointer(false)
			case "different options":
				body = []byte(strings.Replace(string(body), `"model"`, `"temperature":0,"model"`, 1))
			case "partial answer":
				request.Input = common.RawMessage(strings.Replace(string(request.Input), "received", "rec", 1))
			case "no answer":
				req, body = &original.Request, original.Body
			}
			info := &relaycommon.RelayInfo{}
			done, dup = BeginResponsesHTTP(attempt, info, req, body)
			if kind != "task" {
				require.Nil(t, dup, kind)
				require.NotNil(t, done, kind)
				assert.False(t, info.ResponsesRestored)
				done()
				continue
			}
			require.Nil(t, done, kind)
			require.NotNil(t, dup, kind)
			assert.Equal(t, http.StatusConflict, dup.StatusCode)
			assert.Contains(t, dup.Error(), "已生成")
			assert.Contains(t, dup.Error(), "手动重试")
		}
		reconnected, _ := newRequest()
		step := responsesRetryStep(reconnected, retry)
		prev, err := step.claim()
		require.NoError(t, err)
		state := &responsesWSCallState{}
		require.Nil(t, step.resume(t.Context(), prev, retry, state))
		require.NotNil(t, state.terminal)
		assert.Contains(t, string(state.terminal.body), "resp_http")
	})
}

func TestResponsesRetryInterruptedStreamSingleRecovery(t *testing.T) {
	server := miniredis.RunT(t)
	old, enabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = redis.NewClient(&redis.Options{Addr: server.Addr()}), true
	t.Cleanup(func() { _ = common.RDB.Close(); common.RDB, common.RedisEnabled = old, enabled })
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set("id", 71)
	c.Set("token_id", 23)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	const meta = `"model":"m","stream":true,"client_metadata":{"turn_id":"t","session_id":"s","thread_id":"th"}`
	const user = `{"role":"user","content":"recover me"}`
	first, _, err := normalizeResponsesWSTestMessage([]byte(`{"type":"response.create",` + meta + `,"previous_response_id":"resp_old","input":[` + user + `]}`))
	require.NoError(t, err)
	owner := responsesRetryStep(c, first)
	previous, err := owner.claim()
	require.NoError(t, err)
	require.Empty(t, previous)
	owner.historyDigest = responsesHistoryDigest([]any{map[string]any{"role": "assistant", "content": "previous"}})
	owner.interrupted = true
	owner.finish(true, false, nil)
	const full = `{` + meta + `,"input":[{"role":"assistant","content":"previous"},` + user + `]}`
	for _, body := range []string{
		`{` + meta + `,"input":[` + user + `]}`,
		strings.Replace(full, `"model":`, `"temperature":0,"model":`, 1),
		strings.Replace(full, `]}`, `,{"type":"function_call","call_id":"already-emitted"}]}`, 1),
	} {
		var retry responsesWSCreateRequest
		require.NoError(t, common.UnmarshalJsonStr(body, &retry.Request))
		done, apiErr := BeginResponsesHTTP(c, &relaycommon.RelayInfo{}, &retry.Request, []byte(body))
		require.Nil(t, apiErr)
		require.NotNil(t, done)
		done()
	}
	require.NotContains(t, server.Dump(), "recover me")
	retry := responsesWSCreateRequest{Body: []byte(full)}
	require.NoError(t, common.Unmarshal(retry.Body, &retry.Request))
	stale := responsesRetryStep(c, retry)
	stale.recoveryClaim, err = stale.claim()
	require.NoError(t, err)
	require.NotEmpty(t, stale.recoveryClaim)
	info := &relaycommon.RelayInfo{}
	done, apiErr := BeginResponsesHTTP(c, info, &retry.Request, retry.Body)
	require.Nil(t, apiErr)
	require.NotNil(t, done)
	current, err := stale.claim()
	require.NoError(t, err)
	require.NotEmpty(t, current, "a competing request cannot replace the recovery")
	info.ResponsesPossiblySent = true
	done()
	done, apiErr = BeginResponsesHTTP(c, &relaycommon.RelayInfo{}, &retry.Request, retry.Body)
	require.Nil(t, apiErr)
	require.NotNil(t, done)
	done()
}

func TestResponsesRetryOrderedOutput(t *testing.T) {
	t.Setenv("KKAI_RESPONSES_REASONING_RECEIPTS", "true")
	server := miniredis.RunT(t)
	old, enabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = redis.NewClient(&redis.Options{Addr: server.Addr()}), true
	t.Cleanup(func() { _ = common.RDB.Close(); common.RDB, common.RedisEnabled = old, enabled })
	const meta = `"model":"m","stream":true,"client_metadata":{"turn_id":"t","thread_id":"th","session_id":"s"}`
	const user = `{"role":"user","content":"ask"}`
	const warm = `{"role":"developer","content":"original context"}`
	const progress = `{"type":"message","role":"assistant","phase":"commentary","content":[{"type":"output_text","text":"working"}]}`
	const reasoning = `{"type":"reasoning","summary":[],"encrypted_content":"opaque"}`
	const final = `{"type":"message","phase":"final_answer","id":"msg_done","role":"assistant","content":[{"type":"output_text","text":"finished"}]}`
	const tool = `{"type":"function_call","name":"lookup","call_id":"a","arguments":"{}"}`
	const parent = `"previous_response_id":"resp_warm",`
	const prefix = progress + "," + reasoning
	const complete = prefix + "," + final
	for _, tc := range []struct {
		name, original, history, output, tail, want string
		cacheMiss                                   bool
	}{
		{"multi item terminal only", "", "", complete, complete, "terminal", true},
		{"no body on receiving slot", "", "", complete, prefix, "regenerate", true},
		{"exact prefix replay", "", "", complete, prefix, "replay", false},
		{"wrong order", "", "", complete, reasoning + "," + progress + "," + final, "regenerate", false},
		{"incomplete answer", "", "", complete, prefix + "," + strings.Replace(final, "finished", "fin", 1), "regenerate", false},
		{"missing progress", "", "", complete, reasoning + "," + final, "regenerate", false},
		{"tool side effects", "", "", progress + "," + tool + "," + final, progress, "regenerate", false},
		{"unknown field", "", "", complete, strings.Replace(complete, `"text":"working"`, `"text":"working","extra":true`, 1), "regenerate", false},
		{"too long", "", "", strings.Repeat(progress+",", 16) + final, final, "regenerate", false},
		{"warmup match", parent, warm + ",", complete, prefix, "replay", false},
		{"warmup changed", parent, strings.Replace(warm, "original", "other", 1) + ",", complete, prefix, "regenerate", false},
		{"warmup omitted", parent, "", complete, prefix, "regenerate", false},
		{"warmup mismatch plain", parent, strings.Replace(warm, "original", "other", 1) + ",", final, "", "regenerate", false},
		{"delta no proof", parent, warm + ",", complete, prefix, "regenerate", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Set("id", 13)
			c.Set("token_id", 18)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			metadata := strings.Replace(meta, `"turn_id":"t"`, `"turn_id":"`+tc.name+`"`, 1)
			create, _, err := normalizeResponsesWSTestMessage([]byte(`{"type":"response.create",` + metadata + "," + tc.original + `"input":[` + user + `]}`))
			require.NoError(t, err)
			owner := responsesRetryStep(c, create)
			require.NotNil(t, owner)
			if tc.original != "" && !tc.cacheMiss {
				var history []any
				require.NoError(t, common.UnmarshalJsonStr("["+warm+"]", &history))
				owner.historyDigest = responsesHistoryDigest(history)
			}
			prev, err := owner.claim()
			require.NoError(t, err)
			require.Empty(t, prev)
			terminal := &responsesWSMessage{body: []byte(`{"type":"response.completed","response":{"id":"resp_order","status":"completed","output":[` + tc.output + `]}}`)}
			if tc.cacheMiss {
				// Publish the shared receipt only, as seen by another slot.
				owner.publish(owner.completionReceipt(terminal.body))
			} else {
				owner.finish(true, true, terminal)
			}
			for _, private := range []string{"working", "finished", "opaque", "original context"} {
				assert.NotContains(t, server.Dump(), private)
			}
			input := tc.history + user
			if tc.tail != "" {
				input += "," + tc.tail
			}
			b := []byte("{" + metadata + `,"input":[` + input + `]}`)
			var retry responsesWSCreateRequest
			require.NoError(t, common.Unmarshal(b, &retry.Request))
			info := &relaycommon.RelayInfo{}
			done, e := BeginResponsesHTTP(c, info, &retry.Request, b)
			require.Nil(t, e)
			body := w.Body.String()
			switch tc.want {
			case "terminal", "replay":
				require.Nil(t, done)
				require.True(t, info.ResponsesRestored)
				assert.Equal(t, 1, strings.Count(body, "event: response.completed"))
				assert.NotContains(t, body, "working")
				assert.NotContains(t, body, "opaque")
				if tc.want == "replay" {
					assert.Contains(t, body, `"output_index":2`)
					assert.Equal(t, 1, strings.Count(body, "finished"))
				} else {
					assert.NotContains(t, body, "response.output_item.done")
					assert.NotContains(t, body, "finished")
				}
			default:
				require.NotNil(t, done)
				defer done()
				assert.Empty(t, body)
				assert.False(t, info.ResponsesRestored)
			}
		})
	}
}
