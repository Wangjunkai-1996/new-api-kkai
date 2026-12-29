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
	conflict := slots[1-owner].resume(results[1-owner], create, &responsesWSCallState{})
	require.NotNil(t, conflict)
	assert.Equal(t, http.StatusConflict, conflict.StatusCode)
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
	require.Nil(t, step.resume(receipt, retry, state))
	require.NotNil(t, state.terminal)
	assert.Contains(t, string(state.terminal.body), `"stream_id":"new"`)
	assert.Contains(t, string(state.terminal.body), `"id":"resp_1"`)
	assert.NotContains(t, string(state.terminal.body), "synthetic answer")
	assert.NotContains(t, server.Dump(), "synthetic")
	assert.NotContains(t, server.Dump(), "thread-A")
	for _, extra := range []string{`"status":"in_progress",`, `"phase":"commentary",`} {
		partial := retry
		partial.Request.Input = common.RawMessage(strings.Replace(string(retry.Request.Input), `"role":"assistant"`, extra+`"role":"assistant"`, 1))
		current := responsesRetryStep(c, partial)
		require.NotNil(t, current)
		rejected := current.resume(receipt, partial, &responsesWSCallState{})
		require.NotNil(t, rejected)
		assert.Equal(t, http.StatusConflict, rejected.StatusCode)
	}
	conflict = slots[owner].resume(receipt, create, &responsesWSCallState{})
	require.NotNil(t, conflict)
	assert.Equal(t, http.StatusConflict, conflict.StatusCode)
	assert.Contains(t, conflict.Error(), "duplicate response.create")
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
	conflict = step.resume(prev, retry, &responsesWSCallState{})
	require.NotNil(t, conflict)
	assert.Equal(t, http.StatusConflict, conflict.StatusCode)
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
		const answer = `{"type":"message","role":"assistant","phase":"final_answer","status":"completed","content":[{"type":"output_text","text":"answer"}]}`
		create, _, err := normalizeResponsesWSTestMessage([]byte(`{"type":"response.create","model":"m","client_metadata":{"turn_id":"turn","thread_id":"thread","session_id":"local"},"input":[` + user + `]}`))
		require.NoError(t, err)
		step := responsesRetryStep(c, create)
		prev, err := step.claim()
		require.NoError(t, err)
		require.Empty(t, prev)
		step.finish(true, true, &responsesWSMessage{body: []byte(`{"type":"response.completed","response":{"id":"resp_local","status":"completed","output":[` + answer + `]}}`)})
		create.Request.Input = common.RawMessage("[" + user + "," + answer + "]")
		retry := responsesRetryStep(c, create)
		time.Sleep(121 * time.Second)
		synctest.Wait()
		prev, err = retry.claim()
		require.NoError(t, err)
		require.NotEmpty(t, prev)
		apiErr := retry.resume(prev, create, &responsesWSCallState{})
		require.NotNil(t, apiErr)
		assert.Equal(t, http.StatusConflict, apiErr.StatusCode)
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
	prev, err = responsesRetryStep(c, create).claim()
	require.NoError(t, err)
	require.NotEmpty(t, prev)
	errAPI := first.resume(prev, create, &responsesWSCallState{})
	require.NotNil(t, errAPI)
	assert.Equal(t, http.StatusConflict, errAPI.StatusCode)
}
