package relay

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The original POST outlives its downstream. Start the clock at the point
// the retry reaches admission, after the client has sent its request body.
func TestResponsesPendingStream(t *testing.T) {
	enabled := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = enabled })
	const unsupported = `{"type":"function_call","name":"lookup","arguments":"{}","call_id":"call_old","extension":"unknown"}`
	const tool = `{"type":"function_call","name":"lookup","arguments":"{}","call_id":"call_old"}`
	for _, tc := range []struct {
		name   string
		after  time.Duration
		output string
		pings  int
	}{
		{"short", 3700 * time.Millisecond, recoveryAnswer, 0},
		{"long", 41500 * time.Millisecond, recoveryAnswer, 4},
		{"unsupported tools", 41500 * time.Millisecond, unsupported, 4},
		{"pending tool", 3700 * time.Millisecond, tool, 0},
		{"cancel", 12 * time.Second, "", 1},
		{"timeout", 45 * time.Second, "", 4},
		{"broken ping", 10 * time.Second, "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				req := recoveryRequest(t, "pending-"+tc.name, recoveryUser, false)
				req.Request.Stream = common.GetPointer(true)
				c, _ := recoveryContext()
				key := responsesRetryStep(c, req).key
				defer localResponsesSteps.Delete(key)
				owner := &relaycommon.RelayInfo{StreamStatus: relaycommon.NewStreamStatus()}
				finish, e := BeginResponsesHTTP(c, owner, &req.Request, req.Body)
				require.Nil(t, e)
				require.NotNil(t, finish)
				original, ok := localResponsesSteps.Load(key)
				require.True(t, ok)

				retry, w := recoveryContext()
				timing := &common.ResponsesTiming{Arrival: time.Now()}
				retry.Set(common.ResponsesTimingKey, timing)
				if tc.output != "" {
					time.AfterFunc(tc.after, func() {
						owner.ResponsesCompleted([]byte(`{"type":"response.completed","response":{"id":"resp_late","status":"completed","output":[` + tc.output + `]}}`))
						owner.StreamStatus.MarkCompleted()
						owner.ResponsesSettled = true
						finish()
					})
				} else if tc.name == "cancel" {
					ctx, cancel := context.WithCancel(retry.Request.Context())
					defer cancel()
					retry.Request = retry.Request.WithContext(ctx)
					time.AfterFunc(tc.after, cancel)
				} else if tc.name == "broken ping" {
					retry.Writer = failedPendingWriter{retry.Writer}
				}

				info := &relaycommon.RelayInfo{}
				done, e := BeginResponsesHTTP(retry, info, &req.Request, req.Body)
				assert.Equal(t, tc.pings, strings.Count(w.Body.String(), ": PING\n\n"))
				assert.NotContains(t, w.Body.String(), "call_old")
				if tc.pings > 0 {
					assert.Contains(t, timing.Fields(), fmt.Sprintf("last_ping_ms=%d", tc.pings*10000))
					assert.True(t, w.Flushed)
					assert.Equal(t, "text/event-stream", w.Result().Header.Get("Content-Type"))
					assert.Equal(t, "no-store", w.Result().Header.Get("Cache-Control"))
				}
				switch tc.output {
				case "":
					require.NotNil(t, e)
					require.Nil(t, done)
					assert.False(t, info.ResponsesRestored)
					assert.False(t, info.ResponsesRetryGuard)
					assert.NotContains(t, w.Body.String(), "data:")
					still, _ := localResponsesSteps.Load(key)
					assert.Equal(t, original, still)
					assert.Equal(t, tc.after, time.Since(timing.Arrival))
					assert.Contains(t, timing.Fields(), "last_write_ms=-1")
					if tc.name == "cancel" {
						assert.Contains(t, timing.Fields(), "client_gone_ms=12000")
					} else {
						assert.Contains(t, timing.Fields(), "client_gone_ms=-1")
					}
					if tc.name == "timeout" {
						assert.Equal(t, http.StatusServiceUnavailable, e.StatusCode)
						assert.Equal(t, "responses_in_progress", string(e.GetErrorCode()))
					}
					finish()
				case unsupported, tool:
					// A duplicate arriving during generation must not resend a tool.
					require.NotNil(t, e)
					assert.Equal(t, "responses_outcome_unknown", string(e.GetErrorCode()))
					assert.Equal(t, http.StatusBadRequest, e.StatusCode)
					require.Nil(t, done)
					assert.False(t, info.ResponsesRetryGuard)
					assert.False(t, info.ResponsesRestored)
					assert.NotContains(t, w.Body.String(), "data:")
				default:
					require.Nil(t, e)
					require.Nil(t, done)
					assert.True(t, info.ResponsesRestored)
					assert.NotContains(t, timing.Fields(), "last_write_ms=-1")
					assert.Equal(t, 1, strings.Count(w.Body.String(), "synthetic reply"))
					assert.Equal(t, 1, strings.Count(w.Body.String(), "event: response.completed"))
					assert.True(t, strings.HasSuffix(w.Body.String(), "data: [DONE]\n\n"))
				}
			})
		})
	}
}

type failedPendingWriter struct{ gin.ResponseWriter }

func (failedPendingWriter) Write([]byte) (int, error) { return 0, http.ErrAbortHandler }

// Two retries arrive before a non-restorable completion. The losing
// request must join the replacement without dispatching another one.
func TestResponsesPendingConcurrentRecovery(t *testing.T) {
	enabled := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = enabled })
	synctest.Test(t, func(t *testing.T) {
		req := recoveryRequest(t, "pending-concurrent", recoveryUser, false)
		req.Request.Stream = common.GetPointer(true)
		c, _ := recoveryContext()
		defer localResponsesSteps.Delete(responsesRetryStep(c, req).key)
		owner := &relaycommon.RelayInfo{StreamStatus: relaycommon.NewStreamStatus()}
		finish, e := BeginResponsesHTTP(c, owner, &req.Request, req.Body)
		require.Nil(t, e)
		require.NotNil(t, finish)
		type result struct {
			info   *relaycommon.RelayInfo
			finish func()
			body   string
		}
		results := make(chan result, 2)
		for range 2 {
			go func() {
				retry, w := recoveryContext()
				info := &relaycommon.RelayInfo{StreamStatus: relaycommon.NewStreamStatus()}
				done, err := BeginResponsesHTTP(retry, info, &req.Request, req.Body)
				assert.Nil(t, err)
				results <- result{info, done, w.Body.String()}
			}()
		}
		synctest.Wait()
		owner.ResponsesPossiblySent = true
		finish()
		first := <-results
		require.NotNil(t, first.finish)
		require.Empty(t, first.body)
		// Keep the replacement pending until the second retry has
		// observed the owner change and sent a heartbeat.
		time.AfterFunc(12*time.Second, func() {
			first.info.ResponsesCompleted([]byte(`{"type":"response.completed","response":{"id":"replacement","status":"completed","output":[` + recoveryAnswer + `]}}`))
			first.info.StreamStatus.MarkCompleted()
			first.info.ResponsesSettled = true
			first.finish()
		})
		second := <-results
		assert.Nil(t, second.finish)
		assert.True(t, second.info.ResponsesRestored)
		assert.Equal(t, 1, strings.Count(second.body, "synthetic reply"))
		assert.Equal(t, 1, strings.Count(second.body, ": PING\n\n"))
	})
}
