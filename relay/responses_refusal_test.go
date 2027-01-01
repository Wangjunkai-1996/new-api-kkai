package relay

import (
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const refusalInput = `{"role":"user","content":"history A"},{"type":"function_call","name":"local","arguments":"{}","call_id":"one"},{"type":"function_call_output","call_id":"one","output":"result"}`

func TestResponsesContinuationRefusalScope(t *testing.T) {
	t.Setenv("KKAI_RESPONSES_FIRST_503", "tools")
	r := recoveryRedis(t)
	c, _ := recoveryContext()
	q := recoveryRequest(t, "refusal", refusalInput, false)
	q.Request.Stream = common.GetPointer(true)
	step := responsesRetryStep(c, q)
	step.ws = true
	prior, err := step.claim()
	require.NoError(t, err)
	require.Empty(t, prior)
	step.finish(false, false, nil)

	owner := &relaycommon.RelayInfo{ResponsesRefused: true, ResponsesObservedHTTP: true}
	finish, e := BeginResponsesHTTP(c, owner, &q.Request, q.Body)
	require.Nil(t, e)
	require.NotNil(t, finish)
	finish()
	value, err := r.Get(step.key)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(value, wsRetryPending), "legacy readers must wait, never regenerate")
	assert.NotContains(t, value, "history")
	assert.NotContains(t, value, "result")
	r.FastForward(25 * time.Second)
	done, e := BeginResponsesHTTP(c, &relaycommon.RelayInfo{}, &q.Request, q.Body)
	require.NotNil(t, e)
	require.Nil(t, done)
	assert.Equal(t, http.StatusBadRequest, e.StatusCode)
	assert.LessOrEqual(t, r.TTL(step.key), 5*time.Second)
	assert.False(t, r.Exists(step.first503.scope+":busy"), "a refusal is not an active owner")

	// A delta cannot replace the held step. Changed history or options can,
	// but the loser of the CAS cannot overwrite the new execution owner.
	delta := recoveryRequest(t, "refusal", refusalInput, true)
	delta.Request.Stream = common.GetPointer(true)
	done, e = BeginResponsesHTTP(c, &relaycommon.RelayInfo{}, &delta.Request, delta.Body)
	require.NotNil(t, e)
	require.Nil(t, done)
	for _, partial := range []string{refusalInput[strings.Index(refusalInput, `{"type":"function_call_output"`):], refusalInput[strings.Index(refusalInput, `{"type":"function_call"`):]} {
		q2 := recoveryRequest(t, "refusal", partial, false)
		q2.Request.Stream = common.GetPointer(true)
		done, e = BeginResponsesHTTP(c, &relaycommon.RelayInfo{}, &q2.Request, q2.Body)
		require.NotNil(t, e)
		require.Nil(t, done)
	}
	regrouped, _ := recoveryContext()
	regrouped.Set("group", "changed")
	rebound := responsesRetryStep(regrouped, q)
	require.Equal(t, step.key, rebound.key)
	require.NotEqual(t, step.refusalDigest(), rebound.refusalDigest())
	revised := recoveryRequest(t, "refusal", strings.Replace(refusalInput, "history A", "history B", 1), false)
	changed := responsesRetryStep(c, revised)
	changed.ws = true
	prev, err := changed.claim()
	require.NoError(t, err)
	require.Equal(t, value, prev)
	newOptions := q
	newOptions.Body = []byte(`{"temperature":0.3,` + string(q.Body[1:]))
	retry := responsesRetryStep(c, newOptions)
	past, err := retry.claim()
	require.NoError(t, err)
	require.Equal(t, value, past)
	// Neither a waiter, a partial frame nor a stopped connection can
	// replace a refusal. A fresh complete WS frame can compete by CAS.
	stopped := &responsesWSCallState{}
	stopped.stopRequested.Store(true)
	require.NotNil(t, changed.resume(t.Context(), prev, revised, stopped))
	require.NotNil(t, changed.resume(t.Context(), wsRetryPending+"active", revised, &responsesWSCallState{}))
	deltaStep := responsesRetryStep(c, delta)
	deltaStep.ws = true
	require.NotNil(t, deltaStep.resume(t.Context(), prev, delta, &responsesWSCallState{}))
	_, joined := changed.resumeGeneration(t.Context(), wsRetryPending+"earlier", revised, nil)
	require.NotNil(t, joined)
	still, err := r.Get(step.key)
	require.NoError(t, err)
	require.Equal(t, value, still)
	require.Nil(t, changed.resume(t.Context(), prev, revised, &responsesWSCallState{}))
	assert.NotNil(t, retry.resumeRefusal(past, false))
	current, err := r.Get(step.key)
	require.NoError(t, err)
	assert.Equal(t, changed.owner, current)
	changed.finish(false, false, nil)
	require.NoError(t, r.Set(step.key, value))
	r.SetTTL(step.key, 5*time.Second)
	done, e = BeginResponsesHTTP(c, &relaycommon.RelayInfo{}, &newOptions.Request, newOptions.Body)
	require.Nil(t, e)
	require.NotNil(t, done)
	done()

	require.NoError(t, r.Set(step.key, value[:len(value)-1]+"!"))
	r.SetTTL(step.key, 5*time.Second)
	done, e = BeginResponsesHTTP(c, &relaycommon.RelayInfo{}, &q.Request, q.Body)
	require.NotNil(t, e, "a broken refusal cannot authorize a replacement")
	require.Nil(t, done)
	r.FastForward(6 * time.Second)
	done, e = BeginResponsesHTTP(c, &relaycommon.RelayInfo{}, &q.Request, q.Body)
	require.Nil(t, e)
	require.NotNil(t, done)
	done()
}

func TestResponsesRefusalLocalWaiter(t *testing.T) {
	enabled := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = enabled })
	synctest.Test(t, func(t *testing.T) {
		c, _ := recoveryContext()
		q := recoveryRequest(t, "join-refusal", refusalInput, false)
		q.Request.Stream = common.GetPointer(true)
		defer localWSSteps.Delete(responsesRetryStep(c, q).key)
		owner := &relaycommon.RelayInfo{ResponsesRefused: true, ResponsesObservedHTTP: true}
		finish, e := BeginResponsesHTTP(c, owner, &q.Request, q.Body)
		require.Nil(t, e)
		require.NotNil(t, finish)
		time.AfterFunc(11*time.Second, finish)
		retry, w := recoveryContext()
		done, e := BeginResponsesHTTP(retry, &relaycommon.RelayInfo{}, &q.Request, q.Body)
		require.NotNil(t, e)
		require.Nil(t, done)
		assert.Equal(t, http.StatusBadRequest, e.StatusCode)
		assert.True(t, w.Flushed)
		time.Sleep(31 * time.Second)
		done, e = BeginResponsesHTTP(c, &relaycommon.RelayInfo{}, &q.Request, q.Body)
		require.Nil(t, e)
		require.NotNil(t, done)
		done()
	})
}

func TestResponsesRefusalLegacyBusy(t *testing.T) {
	r := recoveryRedis(t)
	t.Setenv("KKAI_RESPONSES_FIRST_503", "signed")
	c := recoveryHandshake("legacy-busy")
	q := recoveryRequest(t, "legacy-busy", recoveryUser, false)
	step := responsesRetryStep(c, q)
	step.ws = true
	previous, err := step.claim()
	require.NoError(t, err)
	require.Empty(t, previous)
	step.finish(false, false, nil)
	key := step.first503.scope + ":busy"
	const owner = "pending:100:legitimate"
	_, err = r.SAdd(key, wsRefusal+"old", owner)
	require.NoError(t, err)
	require.Nil(t, step.offerFirst503(t.Context(), "signed", ""))
	active, err := r.SMembers(key)
	require.NoError(t, err)
	require.Equal(t, []string{owner}, active)
	_, err = r.SRem(key, owner)
	require.NoError(t, err)
	require.NotNil(t, step.offerFirst503(t.Context(), "signed", ""))
	assert.True(t, ConsumeResponsesHTTPHint(c))
}

func TestResponsesRefusalDoesNotEraseEvidence(t *testing.T) {
	r := recoveryRedis(t)
	c, _ := recoveryContext()
	q := recoveryRequest(t, "retained", refusalInput, false)
	q.Request.Stream = common.GetPointer(true)
	key := responsesRetryStep(c, q).key
	for _, unsafe := range []*relaycommon.RelayInfo{
		{ResponsesRefundFailed: true}, {BillingOutcomeUnknown: true}, {ResponsesPossiblySent: true},
		{MembershipViolationFee: 1}, {MembershipHasBillableUsage: true}, {ResponsesSettled: true}, {RetryIndex: 1},
	} {
		unsafe.ResponsesRefused, unsafe.ResponsesObservedHTTP = true, true
		finish, e := BeginResponsesHTTP(c, unsafe, &q.Request, q.Body)
		require.Nil(t, e)
		require.NotNil(t, finish)
		finish()
		stored, _ := r.Get(key)
		assert.False(t, strings.HasPrefix(stored, wsRefusal))
		r.Del(key)
	}
	// A legacy block is already a veto. A refused request cannot erase
	// it, nor can it replace a writer-approved generation it did claim.
	const legacy = "blocked:prior-generation"
	require.NoError(t, r.Set(key, legacy))
	r.SetTTL(key, 5*time.Minute)
	done, denied := BeginResponsesHTTP(c, &relaycommon.RelayInfo{}, &q.Request, q.Body)
	require.Nil(t, done)
	require.NotNil(t, denied)
	assert.Equal(t, http.StatusBadRequest, denied.StatusCode)
	original, err := r.Get(key)
	require.NoError(t, err)
	assert.Equal(t, legacy, original)
	assert.LessOrEqual(t, r.TTL(key), 5*time.Minute)

	const old = wsFresh + "prior-generation"
	require.NoError(t, r.Set(key, old))
	r.SetTTL(key, 5*time.Minute)
	info := &relaycommon.RelayInfo{ResponsesRefused: true, ResponsesObservedHTTP: true}
	finish, e := BeginResponsesHTTP(c, info, &q.Request, q.Body)
	require.Nil(t, e)
	require.NotNil(t, finish)
	finish()
	stored, err := r.Get(key)
	require.NoError(t, err)
	assert.Equal(t, old, stored)
	assert.LessOrEqual(t, r.TTL(key), 5*time.Minute)
}

func TestResponsesRefusalWithoutNewToolBatch(t *testing.T) {
	r := recoveryRedis(t)
	c, _ := recoveryContext()
	q := recoveryRequest(t, "refusal-question", refusalInput+`,{"role":"assistant","content":"done"},`+recoveryUser, false)
	q.Request.Stream = common.GetPointer(true)
	step := responsesRetryStep(c, q)
	require.False(t, step.tools)
	finish, e := BeginResponsesHTTP(c, &relaycommon.RelayInfo{ResponsesRefused: true, ResponsesObservedHTTP: true}, &q.Request, q.Body)
	require.Nil(t, e)
	require.NotNil(t, finish)
	finish()
	before, err := r.Get(step.key)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(before, wsRefusal))
	done, e := BeginResponsesHTTP(c, &relaycommon.RelayInfo{}, &q.Request, q.Body)
	require.Nil(t, done)
	require.NotNil(t, e)
	require.Equal(t, http.StatusBadRequest, e.StatusCode)
	revised := q
	revised.Body = []byte(`{"temperature":0.4,` + string(q.Body[1:]))
	done, e = BeginResponsesHTTP(c, &relaycommon.RelayInfo{}, &revised.Request, revised.Body)
	require.Nil(t, e)
	require.NotNil(t, done)
	done()
}
