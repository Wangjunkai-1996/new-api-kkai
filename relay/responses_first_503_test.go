package relay

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func signedFirst503(t *testing.T, c *gin.Context, turn string) *wsRetryStep {
	t.Helper()
	step := responsesRetryStep(c, recoveryRequest(t, turn, recoveryUser, false))
	require.NotNil(t, step)
	step.ws = true
	prev, err := step.claim()
	require.NoError(t, err)
	require.Empty(t, prev)
	step.finish(false, false, nil)
	step.offerFirst503(t.Context(), "signed", "")
	return step
}

func TestResponsesFirst503Identity(t *testing.T) {
	server := recoveryRedis(t)
	t.Setenv("KKAI_RESPONSES_FIRST_503", "signed")
	t.Setenv("KKAI_RESPONSES_FAST_FALLBACK", "false")
	desktop := func(turn string) *gin.Context {
		c := recoveryHandshake(turn)
		c.Request.Header.Set("Originator", "Codex Desktop")
		c.Request.Header.Set("User-Agent", "Codex Desktop/0.180.0 (fixture)")
		return c
	}
	const turn = "current-private-turn"
	step := signedFirst503(t, desktop("previous"), turn)
	require.False(t, server.Exists(step.key), "signed rejection must release execution")
	for _, mutate := range []func(*gin.Context){
		func(c *gin.Context) { c.Set("token_id", 24) },
		func(c *gin.Context) { c.Set("id", 70) },
		func(c *gin.Context) { c.Set(string(constant.ContextKeyTenantID), int64(4)) },
		func(c *gin.Context) { c.Request.Method = http.MethodPost },
		func(c *gin.Context) { c.Request.Header.Set("X-Client-Request-Id", "elsewhere") },
		func(c *gin.Context) { c.Request.Header.Set("User-Agent", "Codex Desktop/0.177.3") },
		func(c *gin.Context) { c.Request.Header.Set("Originator", "Codex") },
		func(c *gin.Context) { c.Request.Header.Set("User-Agent", "unknown Codex Desktop/0.180.0") },
		func(c *gin.Context) { c.Request.Header.Add("User-Agent", "Codex Desktop/0.180.0") },
		func(c *gin.Context) { c.Request.Header.Del("Thread-Id") },
		func(c *gin.Context) { c.Request.Header.Del("X-Codex-Turn-Metadata") },
		func(c *gin.Context) { c.Request.Header.Add("Session-Id", "test-session") },
	} {
		c := desktop(turn)
		mutate(c)
		assert.False(t, ConsumeResponsesHTTPHint(c))
	}
	assert.False(t, ConsumeResponsesHTTPHint(desktop("previous")))
	for _, raw := range []string{turn, "fixture-request", "test-session", "test-thread", "same question", "Codex Desktop"} {
		assert.NotContains(t, server.Dump(), raw)
	}
	var wg sync.WaitGroup
	hits := make(chan bool, 8)
	for i := 0; i < cap(hits); i++ {
		c := desktop(turn)
		wg.Go(func() { hits <- ConsumeResponsesHTTPHint(c) })
	}
	wg.Wait()
	close(hits)
	count := 0
	for ok := range hits {
		if ok {
			count++
		}
	}
	assert.Equal(t, 1, count)
	assert.False(t, server.Exists(step.key))
	signedFirst503(t, desktop(turn), turn)
	assert.False(t, ConsumeResponsesHTTPHint(desktop(turn)), "no second switch for this step")
}

func TestResponsesFirst503Exclusions(t *testing.T) {
	for _, tc := range []string{"observe", "off", "wrong_gate", "age", "late_claim", "other_step", "post", "stopped", "stream", "lost_release", "concurrent", "invalid_version", "no_id", "origin_mismatch", "guard_error", "scope_conflict", "rollback", "new_turn", "canceled", "client_change"} {
		t.Run(tc, func(t *testing.T) {
			r := recoveryRedis(t)
			t.Setenv("KKAI_RESPONSES_FIRST_503", "all")
			c := recoveryHandshake(tc)
			h := c.Request.Header
			switch tc {
			case "off", "observe":
				t.Setenv("KKAI_RESPONSES_FIRST_503", tc)
			case "wrong_gate":
				t.Setenv("KKAI_RESPONSES_FIRST_503", "regeneration")
			case "invalid_version":
				h.Set("User-Agent", "fixture/0.180.0-")
			case "no_id":
				h.Del("X-Client-Request-Id")
			case "origin_mismatch":
				h.Set("Originator", "other")
			case "scope_conflict":
				h.Set("Session-Id", "unrelated")
			}
			req := recoveryRequest(t, tc, recoveryUser, false)
			s := responsesRetryStep(c, req)
			s.ws = true
			if tc == "guard_error" {
				require.NoError(t, r.Set(s.first503.scope, "other"))
			}
			prev, err := s.claim()
			require.NoError(t, err)
			require.Empty(t, prev)
			if tc == "concurrent" {
				another := responsesRetryStep(c, recoveryRequest(t, tc, strings.ReplaceAll(recoveryUser, "same", "parallel"), false))
				another.ws = true
				_, err = another.claim()
				require.NoError(t, err)
				defer another.finish(false, false, nil)
			}
			if tc == "lost_release" {
				require.NoError(t, r.Set(s.key, "replacement"))
			}
			s.stopped = tc == "stopped"
			s.namedStream = tc == "stream"
			s.finish(false, false, nil)
			if tc == "lost_release" {
				r.Del(s.key)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc == "canceled" {
				cancel()
			}
			s.offerFirst503(ctx, "signed", "")
			switch tc {
			case "age":
				r.FastForward(16 * time.Second)
			case "late_claim":
				require.NoError(t, r.Set(s.key, "pending:new"))
			case "other_step", "new_turn", "post":
				next := req
				if tc == "other_step" {
					next = recoveryRequest(t, tc, strings.ReplaceAll(recoveryUser, "same", "different"), false)
				}
				if tc == "new_turn" {
					next = recoveryRequest(t, "next", recoveryUser, false)
				}
				other := responsesRetryStep(c, next)
				other.ws = tc != "post"
				other.httpStream = !other.ws
				_, err = other.claim()
				require.NoError(t, err)
				other.finish(false, false, nil)
			case "rollback":
				t.Setenv("KKAI_RESPONSES_FIRST_503", "off")
			case "client_change":
				c.Request.Header.Set("X-Client-Request-Id", "different")
			}
			assert.False(t, ConsumeResponsesHTTPHint(c))
		})
	}
}

func TestResponsesFirst503Regeneration(t *testing.T) {
	for _, scenario := range []string{"quiet", "late_result", "completed_unsupported", "stopped", "generic_block", "old", "pending", "active_post"} {
		t.Run(scenario, func(t *testing.T) {
			r := recoveryRedis(t)
			t.Setenv("KKAI_RESPONSES_FIRST_503", "regeneration")
			c := recoveryHandshake(scenario)
			req := recoveryRequest(t, scenario, `{"type":"function_call_output","call_id":"call_private","output":"value"}`, false)
			step := responsesRetryStep(c, req)
			step.ws = true
			step.interrupted = true
			_, err := step.claim()
			require.NoError(t, err)
			step.finish(true, false, nil)
			current, err := r.Get(step.key)
			require.NoError(t, err)
			switch scenario {
			case "completed_unsupported":
				current = "blocked:opaque"
			case "stopped":
				current = wsRetryStopped
			case "generic_block":
				current = wsRetryBlocked
			case "pending":
				current = wsRetryPending + "another"
			case "old":
				r.FastForward(wsTakeoverTTL + time.Second)
			}
			if scenario != "old" {
				require.NoError(t, r.Set(step.key, current))
				r.SetTTL(step.key, wsClaimTTL)
			}
			retry := responsesRetryStep(c, req)
			retry.ws = true
			old, err := retry.claim()
			require.NoError(t, err)
			require.NotEmpty(t, old)
			if scenario != "pending" {
				state := &responsesWSCallState{}
				e := retry.resume(t.Context(), old, req, state)
				require.NotNil(t, e)
				state.first503OnError(t.Context(), e.StatusCode)
			}
			if scenario == "late_result" || scenario == "active_post" {
				current = map[bool]string{true: "pending:new", false: "blocked:complete"}[scenario == "active_post"]
				require.NoError(t, r.Set(step.key, current))
			}
			assert.Equal(t, scenario == "quiet", ConsumeResponsesHTTPHint(c))
			after, err := r.Get(step.key)
			require.NoError(t, err)
			assert.Equal(t, current, after, "a transport hint must not change execution ownership")
			assert.False(t, ConsumeResponsesHTTPHint(c))
		})
	}
}

func TestResponsesFirst503Control(t *testing.T) {
	r := recoveryRedis(t)
	t.Setenv("KKAI_RESPONSES_FIRST_503", "")
	common.OptionMapRWMutex.Lock()
	defer func(previous map[string]string) {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = previous
		common.OptionMapRWMutex.Unlock()
	}(common.OptionMap)
	common.OptionMap = make(map[string]string)
	common.OptionMapRWMutex.Unlock()
	configure := func(value string) {
		common.OptionMapRWMutex.Lock()
		common.OptionMap[common.ResponsesFirst503Option] = value
		common.OptionMapRWMutex.Unlock()
	}
	require.Equal(t, "observe", first503Mode())
	c := recoveryHandshake("observe")
	step := signedFirst503(t, c, "observe")
	configure("all")
	require.False(t, ConsumeResponsesHTTPHint(c), "a shadow offer cannot turn live")
	require.Equal(t, step.key, c.GetString(first503ShadowKey))
	configure("signed")
	c = recoveryHandshake("active")
	signedFirst503(t, c, "active")
	require.True(t, ConsumeResponsesHTTPHint(c))
	c = recoveryHandshake("rollback")
	signedFirst503(t, c, "rollback")
	configure("observe")
	require.False(t, ConsumeResponsesHTTPHint(c))
	configure("unrecognized")
	require.Equal(t, "off", first503Mode())
	configure("all")
	t.Setenv("KKAI_RESPONSES_FIRST_503", "off")
	before := r.Keys()
	signedFirst503(t, recoveryHandshake("off"), "off")
	require.ElementsMatch(t, before, r.Keys())
}

func TestResponsesFirst503FinalError(t *testing.T) {
	recoveryRedis(t)
	t.Setenv("KKAI_RESPONSES_FIRST_503", "signed")
	c := recoveryHandshake("turn")
	step := responsesRetryStep(c, recoveryRequest(t, "turn", recoveryUser, false))
	step.ws = true
	_, err := step.claim()
	require.NoError(t, err)
	step.finish(false, false, nil)
	state := &responsesWSCallState{first503: &first503Candidate{step: step, kind: "signed"}}
	assert.Nil(t, state.first503OnError(t.Context(), 429))
	state.stopRequested.Store(true)
	assert.Nil(t, state.first503OnError(t.Context(), 503))
	state.stopRequested.Store(false)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	assert.Nil(t, state.first503OnError(ctx, 503))
	assert.False(t, ConsumeResponsesHTTPHint(c))
	withdraw := state.first503OnError(t.Context(), 503)
	require.NotNil(t, withdraw)
	withdraw()
	assert.False(t, ConsumeResponsesHTTPHint(c))
}

func TestResponsesFirst503Overlap(t *testing.T) {
	recoveryRedis(t)
	t.Setenv("KKAI_RESPONSES_FIRST_503", "signed")
	c := recoveryHandshake("same-turn")
	first := responsesRetryStep(c, recoveryRequest(t, "same-turn", recoveryUser, false))
	first.ws = true
	_, err := first.claim()
	require.NoError(t, err)
	defer first.finish(false, false, nil)
	for _, name := range []string{"second", "third"} {
		step := responsesRetryStep(c, recoveryRequest(t, "same-turn", strings.ReplaceAll(recoveryUser, "same", name), false))
		step.ws = true
		require.NotEqual(t, step.key, first.key)
		previous, err := step.claim()
		require.NoError(t, err)
		require.Empty(t, previous)
		step.finish(false, false, nil)
		require.Nil(t, step.offerFirst503(t.Context(), "signed", ""))
		require.False(t, ConsumeResponsesHTTPHint(c))
	}
}

func TestResponsesFirst503GroupRollout(t *testing.T) {
	for mode, mask := range map[string]int{
		"off": 0, "observe": 0, "all": 7, "signed": 1, "tools": 2, "regeneration": 4,
		"signed+tools": 3, "signed+regeneration": 5, "tools+regeneration": 6,
		"signed+unknown": 0, "tools+tools": 0, "signed+": 0, "all+regeneration": 0,
	} {
		for j, kind := range []string{"signed", "tools", "regeneration", "unknown", "observe"} {
			assert.Equal(t, mask&(1<<j) != 0, first503Enabled(mode, kind), "%s: %s", mode, kind)
		}
	}
	recoveryRedis(t)
	t.Setenv("KKAI_RESPONSES_FAST_FALLBACK", "false")
	t.Setenv("KKAI_RESPONSES_FIRST_503", "signed+tools")
	c := recoveryHandshake("narrow")
	signedFirst503(t, c, "narrow")
	t.Setenv("KKAI_RESPONSES_FIRST_503", "tools+regeneration")
	assert.False(t, ConsumeResponsesHTTPHint(c))
	c = recoveryHandshake("expand")
	signedFirst503(t, c, "expand")
	t.Setenv("KKAI_RESPONSES_FIRST_503", "all")
	assert.False(t, ConsumeResponsesHTTPHint(c))
	c = recoveryHandshake("preserve")
	signedFirst503(t, c, "preserve")
	t.Setenv("KKAI_RESPONSES_FIRST_503", "signed+regeneration")
	assert.True(t, ConsumeResponsesHTTPHint(c))
}

// The same authenticated handshake must work for each supported failure
// category without a release-specific allowlist.
func TestResponsesFirst503Protocol(t *testing.T) {
	for _, tc := range []struct {
		product, agent string
		eligible       bool
	}{
		{"Desk App", "Desk App/42.2301.0 (local)", true},
		{"Desk App", "desk  app/2.14.1-preview.7+build.2 (local)", true},
		{"Desk App", "different/2.14.1 Desk App/2.14.1", false},
		{"Desk App", "Desk App/1.0.0-", false},
		{"Desk App", "Desk App/1.0.0/other", false},
	} {
		t.Run(tc.agent, func(t *testing.T) {
			recoveryRedis(t)
			t.Setenv("KKAI_RESPONSES_FIRST_503", "all")
			t.Setenv("KKAI_RESPONSES_FAST_FALLBACK", "true")
			c := recoveryHandshake("new")
			c.Request.Header.Set("Originator", tc.product)
			c.Request.Header.Set("User-Agent", tc.agent)
			signedFirst503(t, c, "new")
			assert.Equal(t, tc.eligible, ConsumeResponsesHTTPHint(c))
			c = recoveryHandshake("recover")
			c.Request.Header.Set("Originator", tc.product)
			c.Request.Header.Set("User-Agent", tc.agent)
			req := recoveryRequest(t, "recover", recoveryUser, false)
			req.Request.Stream = common.GetPointer(true)
			interruptRecoveryStep(t, "recover", req)
			waitForHTTPRecovery(t, c, req)
			assert.Equal(t, tc.eligible, ConsumeResponsesHTTPHint(c))
		})
	}
}

func TestResponsesFirst503ConflictLifetime(t *testing.T) {
	for _, tc := range []string{"ended", "still_active", "older_active", "old_marker", "stale_owner"} {
		t.Run(tc, func(t *testing.T) {
			r := recoveryRedis(t)
			t.Setenv("KKAI_RESPONSES_FIRST_503", "regeneration")
			c := recoveryHandshake("now")
			start := func(label string) *wsRetryStep {
				q := responsesRetryStep(c, recoveryRequest(t, "now", strings.ReplaceAll(recoveryUser, "same", label), false))
				q.ws = true
				prior, err := q.claim()
				require.NoError(t, err)
				require.Empty(t, prior)
				return q
			}
			a, b, cold := start("earlier"), start("parallel"), start("latest")
			cold.finish(false, false, nil)
			if tc == "stale_owner" {
				require.NoError(t, r.Set(a.key, wsRetryPending+"other"))
			}
			if tc != "older_active" {
				a.finish(false, false, nil)
			} else {
				defer a.finish(false, false, nil)
			}
			if tc != "still_active" {
				b.finish(false, false, nil)
			} else {
				defer b.finish(false, false, nil)
			}
			if tc == "old_marker" {
				require.NoError(t, r.Set(a.first503.scope+":busy", "1"))
				r.SetTTL(a.first503.scope+":busy", wsTakeoverTTL)
			}
			req := recoveryRequest(t, "now", `{"type":"function_call_output","call_id":"fixture","output":"ok"}`, false)
			interruptRecoveryStep(t, "now", req)
			waitForHTTPRecovery(t, c, req)
			assert.Equal(t, tc == "ended", ConsumeResponsesHTTPHint(c))
			assert.False(t, ConsumeResponsesHTTPHint(c))
		})
	}
}

// The original recovery gate remains independently selectable, but must
// respect the same final-error/withdrawal and cross-request fences.
func TestResponsesFirst503RecoveryGate(t *testing.T) {
	for _, tc := range []string{"enabled", "other_status", "withdrawn", "already_posted", "disabled_at_consume", "bound"} {
		t.Run(tc, func(t *testing.T) {
			recoveryRedis(t)
			t.Setenv("KKAI_RESPONSES_FIRST_503", "off")
			t.Setenv("KKAI_RESPONSES_FAST_FALLBACK", "true")
			c := recoveryHandshake(tc)
			req := recoveryRequest(t, tc, recoveryUser, false)
			req.Request.Stream = common.GetPointer(true)
			if tc == "already_posted" {
				post, _ := recoveryContext()
				other := responsesRetryStep(post, recoveryRequest(t, tc, strings.ReplaceAll(recoveryUser, "same", "other"), false))
				_, err := other.claim()
				require.NoError(t, err)
				other.finish(false, false, nil)
			}
			interruptRecoveryStep(t, tc, req)
			q := responsesRetryStep(c, req)
			q.ws = true
			if tc == "bound" {
				q.first503.recovery = false
			}
			prior, err := q.claim()
			require.NoError(t, err)
			state := &responsesWSCallState{}
			e := q.resume(t.Context(), prior, req, state)
			require.NotNil(t, e)
			require.Equal(t, http.StatusServiceUnavailable, e.StatusCode)
			require.False(t, ConsumeResponsesHTTPHint(c), "no hint before the final wire error")
			code := e.StatusCode
			if tc == "other_status" {
				code = http.StatusBadGateway
			}
			withdraw := state.first503OnError(t.Context(), code)
			if tc == "withdrawn" {
				require.NotNil(t, withdraw)
				withdraw()
			}
			if tc == "disabled_at_consume" {
				t.Setenv("KKAI_RESPONSES_FAST_FALLBACK", "false")
			}
			assert.Equal(t, tc == "enabled", ConsumeResponsesHTTPHint(c))
		})
	}
}
