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
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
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
			orig.httpReceipt = orig.completionReceipt([]byte(`{"type":"response.completed","response":{"id":"resp_final","status":"completed","output":[` + recoveryAnswer + `]}}`))
			orig.finish(true, completed)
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
					require.Nil(t, e)
					require.NotNil(t, done)
					assert.False(t, info.ResponsesRestored)
					done()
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
		orig.finish(true, false)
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
		require.Nil(t, e)
		require.NotNil(t, done)
		done()
	}
	t.Run("redis", func(t *testing.T) { server := recoveryRedis(t); run(t, server.FastForward) })
	t.Run("local", func(t *testing.T) {
		enabled := common.RedisEnabled
		common.RedisEnabled = false
		t.Cleanup(func() { common.RedisEnabled = enabled })
		synctest.Test(t, func(t *testing.T) { run(t, func(d time.Duration) { time.Sleep(d); synctest.Wait() }) })
	})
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
			require.Nil(t, e)
			require.NotNil(t, done)
			done()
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
			if tc.name == "tool output" {
				// Even an unexpected tool in a summary must not be replayed.
				require.Nil(t, done)
				require.NotNil(t, e)
				require.Equal(t, "responses_outcome_unknown", string(e.GetErrorCode()))
				require.Empty(t, w.Body.String())
				return
			}
			require.Nil(t, e)
			require.Equal(t, tc.restore, info.ResponsesRestored)
			if !tc.restore {
				require.NotNil(t, done)
				assert.Empty(t, w.Body.String())
				done()
				return
			}
			require.Nil(t, done)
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
			require.Nil(t, e)
			require.NotNil(t, done)
			done()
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
		defer localResponsesSteps.Delete(responsesRetryStep(c, req).key)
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
	}{
		{"in_time", 145, 65},
		{"late_arrival", 145, 24},
		{"stalled", 245, 150},
		{"tool_batch", 145, 65},
		{"stopped", 145, 65},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := recoveryRedis(t)
			input := recoveryUser
			if tc.name == "tool_batch" {
				input += `,{"type":"function_call_output","call_id":"call_1","output":"ok"}`
			}
			req := recoveryRequest(t, tc.name, input, false)
			req.Request.Stream = common.GetPointer(true)
			original, _ := recoveryContext()
			orig := responsesRetryStep(original, req)
			prior, err := orig.claim()
			require.NoError(t, err)
			require.Empty(t, prior)
			if tc.name == "stopped" {
				// An explicit stop recorded by an older gateway must survive an HTTP retry.
				orig.publish(responsesRetryStopped)
			} else {
				orig.interrupted = true
				orig.finish(true, false)
			}
			server.FastForward(tc.age * time.Second)
			// A racing POST can now wait for settlement. Publish the winning
			// answer before joining both goroutines instead of holding the
			// owner until the loser exhausts its entire wait budget.
			var results [2]string
			var wg sync.WaitGroup
			for i := range results {
				c, w := recoveryContext()
				c.Set(common.ResponsesTimingKey, &common.ResponsesTiming{Arrival: time.Now().Add(-tc.ingress * time.Second)})
				wg.Go(func() {
					info := &relaycommon.RelayInfo{}
					request := req.Request
					done, e := BeginResponsesHTTP(c, info, &request, req.Body)
					switch {
					case done != nil:
						assert.Nil(t, e)
						results[i] = "dispatch"
						info.StreamStatus = relaycommon.NewStreamStatus()
						info.StreamStatus.MarkCompleted()
						info.ResponsesPossiblySent, info.ResponsesSettled = true, true
						info.ResponsesCompleted([]byte(`{"type":"response.completed","response":{"id":"resp_race","status":"completed","output":[` + recoveryAnswer + `]}}`))
						done()
					case e != nil:
						assert.Equal(t, http.StatusBadRequest, e.StatusCode)
						results[i] = string(e.GetErrorCode())
					default:
						assert.True(t, info.ResponsesRestored)
						assert.Equal(t, 1, strings.Count(w.Body.String(), "synthetic reply"))
						results[i] = "restored"
					}
				})
			}
			wg.Wait()
			if tc.name == "stopped" {
				assert.Equal(t, [2]string{"response_cancelled", "response_cancelled"}, results)
				return
			}
			assert.ElementsMatch(t, []string{"dispatch", "restored"}, results[:])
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
			require.Nil(t, e)
			require.NotNil(t, done)
			done()
			assert.Empty(t, w.Body.String())
		})
	}
}

// During a rolling upgrade an HTTP retry can still find a legacy receipt.
// Only the known empty creation permits removing optional hosted tools.
func TestResponsesRecoveryCreatedDisconnect(t *testing.T) {
	recoveryRedis(t)
	for _, name := range []string{"empty", "tool", "forced_search"} {
		t.Run(name, func(t *testing.T) {
			body := `{"model":"m","stream":true,"client_metadata":{"session_id":"s","thread_id":"th","turn_id":"` + name + `"},"input":[` + recoveryUser + `],"tools":[{"type":"web_search"},{"type":"function","name":"lookup","parameters":{"const":9007199254740993}}]}`
			if name == "forced_search" {
				body = body[:len(body)-1] + `,"tool_choice":"web_search"}`
			}
			var req responsesWSCreateRequest
			req.Body = []byte(body)
			require.NoError(t, common.Unmarshal(req.Body, &req.Request))
			c, _ := recoveryContext()
			old := responsesRetryStep(c, req)
			prior, err := old.claim()
			require.NoError(t, err)
			require.Empty(t, prior)
			if name == "tool" {
				old.publish(responsesPartial + common.NewRequestId() + ":tool")
			} else {
				proof, ok := old.inputProof()
				require.True(t, ok)
				raw, err := common.Marshal(proof)
				require.NoError(t, err)
				old.publish(responsesInterrupted + responsesCreatedOnly + string(raw))
			}
			post, _ := recoveryContext()
			info := &relaycommon.RelayInfo{}
			done, apiErr := BeginResponsesHTTP(post, info, &req.Request, req.Body)
			if name == "tool" {
				require.NotNil(t, apiErr)
				require.Equal(t, types.ErrorCode("responses_outcome_unknown"), apiErr.GetErrorCode())
				require.Nil(t, done)
				return
			}
			require.Nil(t, apiErr)
			require.NotNil(t, done)
			defer done()
			data, apiErr := info.ResponsesCheckReplay(req.Body)
			require.Nil(t, apiErr)
			if name == "forced_search" {
				require.Nil(t, data, "keep the original request")
			} else {
				assert.NotContains(t, string(data), "web_search")
				assert.Contains(t, string(data), "lookup")
				assert.Contains(t, string(data), "9007199254740993")
			}
		})
	}
}

func TestResponsesRecoveryPreservesChannelOptions(t *testing.T) {
	recoveryRedis(t)
	for _, tc := range []struct {
		name, options, input string
	}{
		{"client_tools", `"tools":[{"type":"web_search"},{"type":"namespace","name":"local","tools":[{"type":"function","name":"read"}]}],`, recoveryUser},
		{"completed_batch", "", `{"type":"function_call","call_id":"a","name":"local"},{"type":"function_call_output","call_id":"a","output":"ok"},` + recoveryAnswer + "," + recoveryUser},
		{"unresolved_batch", "", `{"type":"function_call_output","call_id":"a","output":"ok"},` + recoveryUser},
		{"summary_without_completion", "", recoveryUser},
		{"hosted_mcp", `"tools":[{"type":"mcp","server_label":"write"}],`, recoveryUser},
		{"nested_mcp", `"tools":[{"type":"namespace","tools":[{"type":"mcp"}]}],`, recoveryUser},
		{"background", `"background":true,`, recoveryUser},
		{"conversation", `"conversation":"other",`, recoveryUser},
		{"unrecognized", `"tools":[{"type":"other"}],`, recoveryUser},
		{"inline_mcp", "", `{"type":"additional_tools","role":"developer","tools":[{"type":"mcp"}]},` + recoveryUser},
		{"file_reference", "", `{"role":"user","content":[{"type":"input_file","file_id":"private"}]}`},
		{"forced_action", `"tool_choice":{"type":"mcp"},`, recoveryUser},
		{"reference", "", `{"type":"item_reference","id":"private"},` + recoveryUser},
		{"tool_output", "", `{"type":"function_call_output","call_id":"call_x","output":"ok"}`},
		{"cancelled", "", recoveryUser},
		{"first_override", "", recoveryUser},
		{"batch_override", "", recoveryUser},
		{"retry_override", "", recoveryUser},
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
				require.False(t, info.ResponsesRestored)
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
				_, outbound, closer, apiErr := PrepareResponsesRequest(c, info, &req.Request)
				require.Nil(t, apiErr)
				data, err := io.ReadAll(outbound)
				require.NoError(t, err)
				if closer != nil {
					require.NoError(t, closer.Close())
				}
				if override {
					assert.Contains(t, string(data), "mcp")
				}
				if i == 1 {
					var outboundRequest struct{ Input common.RawMessage }
					require.NoError(t, common.Unmarshal(data, &outboundRequest))
					assert.JSONEq(t, string(req.Request.Input), string(outboundRequest.Input))
				}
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

func TestResponsesRecoveryDeliveredToolBatch(t *testing.T) {
	server := recoveryRedis(t)
	const first = `{"type":"function_call","id":"fc_one","call_id":"call_a","name":"fixture_read","arguments":"{\"n\":1}","status":"completed"}`
	const second = `{"type":"custom_tool_call","call_id":"call_b","name":"fixture_edit","input":"synthetic patch"}`
	const batch = first + "," + second
	c, _ := recoveryContext()
	req := recoveryRequest(t, "batch", recoveryUser, false)
	req.Request.Stream = common.GetPointer(true)
	owner := &relaycommon.RelayInfo{StreamStatus: relaycommon.NewStreamStatus()}
	finish, e := BeginResponsesHTTP(c, owner, &req.Request, req.Body)
	require.Nil(t, e)
	require.NotNil(t, finish)
	owner.ResponsesCompleted([]byte(`{"type":"response.completed","response":{"id":"resp_tools","status":"completed","output":[` + batch + `]}}`))
	owner.StreamStatus.MarkCompleted()
	owner.ResponsesSettled = true
	finish()
	for _, raw := range []string{"fixture_read", "fixture_edit", "call_a", "synthetic patch"} {
		assert.NotContains(t, server.Dump(), raw)
	}

	// With no tool history, an exact retry can start over. If it is never
	// dispatched, the original batch must still be restorable below.
	ctx, w := recoveryContext()
	info := &relaycommon.RelayInfo{}
	done, e := BeginResponsesHTTP(ctx, info, &req.Request, req.Body)
	require.Nil(t, e)
	require.NotNil(t, done)
	assert.True(t, info.ResponsesRetryGuard)
	assert.False(t, info.ResponsesRestored)
	assert.Empty(t, w.Body.String())
	done()

	for _, tc := range []struct {
		name, tail string
		delivered  bool
	}{
		{"all", batch, true},
		{"without provider metadata", strings.NewReplacer(`"id":"fc_one",`, "", `,"status":"completed"`, "").Replace(batch), true},
		{"partial", first, false},
		{"different tool", strings.Replace(batch, "fixture_edit", "fixture_write", 1), false},
		{"changed arguments", strings.Replace(batch, "1}", "2}", 1), false},
		{"unfinished", strings.Replace(batch, "completed", "in_progress", 1), false},
		{"duplicate id", strings.Replace(batch, "call_b", "call_a", 1), false},
		{"wrong order", second + "," + first, false},
		{"extra final text", batch + "," + recoveryAnswer, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			retry := recoveryRequest(t, "batch", recoveryUser+","+tc.tail, false)
			retry.Request.Stream = common.GetPointer(true)
			ctx, w := recoveryContext()
			info := &relaycommon.RelayInfo{}
			done, e := BeginResponsesHTTP(ctx, info, &retry.Request, retry.Body)
			require.Nil(t, done, "a partial or changed batch cannot authorize another generation")
			assert.Equal(t, tc.delivered, info.ResponsesRestored)
			if tc.delivered {
				require.Nil(t, e)
				assert.Contains(t, w.Body.String(), "resp_tools")
				assert.Contains(t, w.Body.String(), `"output":[]`)
				assert.NotContains(t, w.Body.String(), "output_item")
				assert.NotContains(t, w.Body.String(), "call_a")
				return
			}
			require.NotNil(t, e)
			require.Equal(t, "responses_outcome_unknown", string(e.GetErrorCode()))
			require.Empty(t, w.Body.String())
		})
	}
}

func TestResponsesRecoveryMultipartText(t *testing.T) {
	server := recoveryRedis(t)
	c, _ := recoveryContext()
	req := recoveryRequest(t, "text", recoveryUser, false)
	req.Request.Stream = common.GetPointer(true)
	const answer = `{"type":"message","id":"msg_text","role":"assistant","status":"completed","content":[{"type":"output_text","text":"first part"},{"type":"output_text","text":"second part"}]}`
	step := responsesRetryStep(c, req)
	prev, err := step.claim()
	require.NoError(t, err)
	require.Empty(t, prev)
	step.httpReceipt = step.completionReceipt([]byte(`{"type":"response.completed","response":{"id":"resp_text","status":"completed","output":[` + answer + `]}}`))
	step.finish(true, true)
	assert.NotContains(t, server.Dump(), "first part")
	for _, delivered := range []bool{false, true} {
		if delivered {
			req = recoveryRequest(t, "text", recoveryUser+","+answer, false)
			req.Request.Stream = common.GetPointer(true)
		}
		ctx, w := recoveryContext()
		info := &relaycommon.RelayInfo{}
		done, e := BeginResponsesHTTP(ctx, info, &req.Request, req.Body)
		require.Nil(t, e)
		require.Nil(t, done)
		require.True(t, info.ResponsesRestored)
		raw := w.Body.String()
		assert.Equal(t, 1, strings.Count(raw, "event: response.completed"))
		if delivered {
			assert.NotContains(t, raw, "output_item")
		} else {
			assert.Equal(t, 1, strings.Count(raw, "first part"))
			assert.Equal(t, 1, strings.Count(raw, "second part"))
			assert.Less(t, strings.Index(raw, "first part"), strings.Index(raw, "second part"))
		}
	}
}

func TestResponsesRecoveryRenewsOldClaim(t *testing.T) {
	server := recoveryRedis(t)
	c, _ := recoveryContext()
	req := recoveryRequest(t, "lease", recoveryUser, false)
	req.Request.Stream = common.GetPointer(true)
	step := responsesRetryStep(c, req)
	// A legacy "blocked" record could represent an already delivered tool.
	// Verify the old slot cannot authorize a new execution, even near expiry.
	require.NoError(t, server.Set(step.key, "blocked"))
	server.SetTTL(step.key, time.Second)
	done, e := BeginResponsesHTTP(c, &relaycommon.RelayInfo{}, &req.Request, req.Body)
	require.Nil(t, done)
	require.NotNil(t, e)
	require.Equal(t, "responses_outcome_unknown", string(e.GetErrorCode()))
	require.Equal(t, time.Second, server.TTL(step.key))

	// Only a writer which explicitly allowed regeneration can renew a lease.
	require.NoError(t, server.Set(step.key, responsesFresh+common.NewRequestId()))
	server.SetTTL(step.key, time.Second)
	done, e = BeginResponsesHTTP(c, &relaycommon.RelayInfo{}, &req.Request, req.Body)
	require.Nil(t, e)
	require.NotNil(t, done)
	done()
	assert.Equal(t, time.Second, server.TTL(step.key), "no dispatch must not extend an old receipt")

	info := &relaycommon.RelayInfo{}
	done, e = BeginResponsesHTTP(c, info, &req.Request, req.Body)
	require.Nil(t, e)
	require.NotNil(t, done)
	server.FastForward(5 * time.Second)
	other := responsesRetryStep(c, req)
	prior, err := other.claim()
	require.NoError(t, err)
	require.NotEmpty(t, prior, "the new generation must still own the step")
	info.ResponsesPossiblySent = true
	done()
}
