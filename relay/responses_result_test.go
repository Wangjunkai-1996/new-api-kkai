package relay

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponsesResultScope(t *testing.T) {
	t.Setenv("KKAI_RESPONSES_HTTP_LOGS", "true")
	c, _ := recoveryContext()
	c.Set(common.RequestIdKey, "private-request-a")
	first := responsesRetryStep(c, recoveryRequest(t, "private-turn", recoveryUser, false))
	require.NotNil(t, first)
	c.Set(common.RequestIdKey, "private-request-b")
	retry := responsesRetryStep(c, recoveryRequest(t, "private-turn", recoveryUser, false))
	next := responsesRetryStep(c, recoveryRequest(t, "continue", recoveryUser, false))
	require.NotNil(t, retry)
	require.NotNil(t, next)
	require.NotEmpty(t, first.obs.turnTag)
	assert.Equal(t, first.obs.turnTag, retry.obs.turnTag)
	assert.NotEqual(t, first.obs.turnTag, next.obs.turnTag)
	assert.Equal(t, first.obs.threadTag, next.obs.threadTag)
	assert.NotEqual(t, first.obs.requestTag, retry.obs.requestTag)
	assert.NotContains(t, first.observationFields(), "private")
	c.Set("token_id", 456)
	other := responsesRetryStep(c, recoveryRequest(t, "private-turn", recoveryUser, false))
	require.NotNil(t, other)
	assert.NotEqual(t, first.obs.turnTag, other.obs.turnTag)
	assert.NotEqual(t, first.obs.threadTag, other.obs.threadTag)
	assert.Equal(t, "68ac738ae990944509dacef455f480af", relaycommon.ResponsesLink("59b25d89-1701-4c47-8096-7c0a666b39a1"))
	assert.Equal(t, "unknown", relaycommon.ResponsesLink("private"))
}

func TestResponsesResultDoesNotInferDelivery(t *testing.T) {
	t.Setenv("KKAI_RESPONSES_HTTP_LOGS", "true")
	c, _ := recoveryContext()
	info := &relaycommon.RelayInfo{StreamStatus: relaycommon.NewStreamStatus(), ResponsesSettled: true}
	var r ResponsesResult
	info.ResetAttemptTiming()
	info.StreamStatus.RequireTerminal()
	info.ResponsesHTTPStatus = 200
	info.ResponsesLink = "first"
	r.Dispatch(c, info, nil)
	info.StreamStatus.MarkFailed("synthetic", "", 502)
	assert.Equal(t, "missing", r.terminal)
	info.ResetAttemptTiming()
	assert.Empty(t, info.ResponsesLink)
	info.StreamStatus = relaycommon.NewStreamStatus()
	info.StreamStatus.MarkIncomplete("max_output_tokens")
	r.Dispatch(c, info, nil)
	assert.Equal(t, "token_limit", r.terminal)
	info.StreamStatus = relaycommon.NewStreamStatus()
	info.StreamStatus.MarkCompleted()
	r.Dispatch(c, info, nil)
	assert.Equal(t, "completed", r.terminal)
	assert.Empty(t, r.write)
}

func TestResponsesMixedReceipt(t *testing.T) {
	for _, scenario := range []string{"claim", "lost_detail", "wrong_lifetime", "stale_owner", "wrong_generation", "expired"} {
		t.Run(scenario, func(t *testing.T) {
			store := recoveryRedis(t)
			c, _ := recoveryContext()
			req := recoveryRequest(t, "mixed", recoveryUser, false)
			req.Request.Stream = common.GetPointer(true)
			owner := responsesRetryStep(c, req)
			owner.httpStream = true

			// A pre-upgrade writer saved a stopped marker and a paired tool detail.
			detail := owner.key + ":detail"
			require.NoError(t, store.Set(owner.key, "stopped"))
			store.SetTTL(owner.key, responsesClaimTTL)
			require.NoError(t, store.Set(detail, responsesPartial+common.NewRequestId()+":tool"))
			store.SetTTL(detail, responsesClaimTTL)

			serverValue, err := store.Get(detail)
			require.NoError(t, err)
			require.NotContains(t, serverValue, "same question")
			// No dispatch must restore both legacy keys without extending their lifetime.
			store.FastForward(383 * time.Second)
			ttl := store.TTL(owner.key)
			finish, retryErr := BeginResponsesHTTP(c, &relaycommon.RelayInfo{}, &req.Request, req.Body)
			require.Nil(t, retryErr)
			require.NotNil(t, finish)
			finish()
			require.Equal(t, ttl, store.TTL(owner.key))
			require.Equal(t, ttl, store.TTL(detail))
			reader := responsesRetryStep(c, req)
			reader.httpStream = true
			value, err := reader.claim()
			require.NoError(t, err)
			require.NotEmpty(t, value)
			switch scenario {
			case "lost_detail":
				store.Del(detail)
			case "wrong_lifetime":
				store.SetTTL(detail, time.Minute)
			case "expired":
				store.FastForward(responsesClaimTTL)
			case "wrong_generation":
				store.FastForward(time.Second)
				require.NoError(t, store.Set(detail, strings.Replace(serverValue, responsesPartial, responsesPartial+"new", 1)))
				store.SetTTL(detail, store.TTL(owner.key))
			case "stale_owner":
				owner.publish("")
				kept, err := store.Get(detail)
				require.NoError(t, err)
				assert.Equal(t, serverValue, kept)
			}
			reader.regenerate = true
			reader.recoveryClaim = value
			current, err := reader.claim()
			require.NoError(t, err)
			if scenario == "claim" || scenario == "stale_owner" {
				require.Empty(t, current)
				assert.False(t, store.Exists(detail))
				stale := responsesRetryStep(c, req)
				stale.regenerate = true
				stale.recoveryClaim = value
				raced, err := stale.claim()
				require.NoError(t, err)
				require.NotEmpty(t, raced)
				reader.finish(true, false)
			} else {
				require.NotEmpty(t, current)
				if scenario == "wrong_generation" {
					return
				}
			}
			done, apiErr := BeginResponsesHTTP(c, &relaycommon.RelayInfo{}, &req.Request, req.Body)
			if scenario == "lost_detail" || scenario == "wrong_lifetime" {
				require.Nil(t, done)
				require.NotNil(t, apiErr)
				assert.Equal(t, types.ErrorCode("response_cancelled"), apiErr.GetErrorCode())
				return
			}
			require.Nil(t, apiErr)
			require.NotNil(t, done)
			done()
		})
	}
}
