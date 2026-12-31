package relay

import (
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponsesWSShadowHandshake(t *testing.T) {
	redis := recoveryRedis(t)
	t.Setenv("KKAI_RESPONSES_FAST_FALLBACK", "false")
	t.Setenv("KKAI_RESPONSES_WS_SHADOW", "true")
	for _, tc := range []struct {
		name, field string
		change      func(http.Header)
	}{
		{"stable", "version=0.177.3 allowed=true origin_ok=true request_ok=true turn_ok=true redis=true", nil},
		{"prerelease", "version=0.180.0-alpha.5.1 allowed=true", func(h http.Header) { h.Set("User-Agent", "fixture/0.180.0-alpha.5.1 private-host") }},
		{"unlisted", "version=0.199.1 allowed=false", func(h http.Header) { h.Set("User-Agent", "fixture/0.199.1") }},
		{"private text", "version=other allowed=false", func(h http.Header) { h.Set("User-Agent", "fixture/private-host") }},
		{"missing", "version=missing allowed=false", func(h http.Header) { h.Del("User-Agent") }},
		{"ambiguous product", "version=other allowed=false", func(h http.Header) { h.Add("User-Agent", "other/0.177.3") }},
		{"wrong origin", "origin_ok=false", func(h http.Header) { h.Set("Originator", "other") }},
		{"repeated request", "request_ok=false", func(h http.Header) { h.Add("X-Client-Request-Id", "private-host") }},
		{"wrong thread", "turn_ok=false", func(h http.Header) { h.Set("Thread-Id", "private-host") }},
		{"repeated metadata", "turn_ok=false", func(h http.Header) { h.Add("X-Codex-Turn-Metadata", "{}") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := recoveryHandshake("private-turn")
			if tc.change != nil {
				tc.change(c.Request.Header)
			}
			shadow := observeResponsesHandshake(c)
			require.NotNil(t, shadow)
			assert.Contains(t, shadow.fields, tc.field)
			for _, secret := range []string{"fixture", "private-host", "private-turn", "test-thread", "test-session", "ws:turn:"} {
				assert.NotContains(t, shadow.fields, secret)
			}
			assert.Empty(t, fallbackClient(c))
			assert.False(t, ConsumeResponsesHTTPHint(c))
		})
	}
	t.Setenv("KKAI_RESPONSES_WS_SHADOW", "false")
	assert.Nil(t, observeResponsesHandshake(recoveryHandshake("private-turn")))
	assert.Empty(t, redis.Keys())
}

func TestResponsesWSShadowToolResults(t *testing.T) {
	redis := recoveryRedis(t)
	t.Setenv("KKAI_RESPONSES_FAST_FALLBACK", "false")
	t.Setenv("KKAI_RESPONSES_WS_SHADOW", "true")
	const call = `{"type":"function_call","call_id":"call_one","name":"private-tool","arguments":"{}"}`
	const result = `{"type":"function_call_output","call_id":"call_one","output":"private-result"}`
	const custom = `{"type":"custom_tool_call","call_id":"call_two","name":"other","input":"text"}`
	const output = `{"type":"custom_tool_call_output","call_id":"call_two","output":"custom-result"}`
	const prefix = recoveryHistory + "," + call + "," + custom
	const batch = output + "," + result
	c := recoveryHandshake("test-turn")
	shadow := observeResponsesHandshake(c)
	full := recoveryRequest(t, "test-turn", prefix+","+batch, false)
	step := responsesRetryStep(c, full)
	require.NotNil(t, step)
	require.True(t, step.tools)
	require.True(t, step.replayBlocked)
	require.Empty(t, step.turnKey)
	require.Empty(t, step.hintClient)
	fields := shadow.observe(c, &full.Request, false, true, false).stepFields(step)
	for _, want := range []string{"frame_ok=true", "bound=false", "signed=true", "shape=batch", "client_tag=", "input_tag="} {
		assert.Contains(t, fields, want)
	}
	for _, secret := range []string{"call_one", "call_two", "private-result", "private-tool", "custom-result", "original history", step.key, shadow.turn, shadow.client} {
		assert.NotContains(t, fields, secret)
	}
	_, tag, ok := strings.Cut(fields, " input_tag=")
	require.True(t, ok)
	for _, tc := range []struct{ results, want string }{
		{batch, "shape=tool_followup"},
		{output, "shape=incomplete_batch"},
	} {
		follow := recoveryRequest(t, "test-turn", prefix+","+tc.results+`,{"role":"user","content":"continue"}`, false)
		next := responsesRetryStep(c, follow)
		require.True(t, next.replayBlocked)
		details := shadow.observe(c, &follow.Request, false, true, false).stepFields(next)
		assert.Contains(t, details, tc.want)
		assert.NotContains(t, details, "continue")
		assert.NotContains(t, details, "input_tag=")
	}
	delta := recoveryRequest(t, "test-turn", batch, true)
	first := responsesRetryStep(c, delta)
	require.Equal(t, step.key, first.key)
	assert.Contains(t, shadow.observe(c, &delta.Request, true, true, false).stepFields(first), "shape=unknown_parent")
	var history []any
	require.NoError(t, common.UnmarshalJsonStr("["+prefix+"]", &history))
	first.historyDigest = responsesHistoryDigest(history)
	original := shadow.observe(c, &delta.Request, true, true, false).stepFields(first)
	assert.Contains(t, original, "shape=delta input_tag="+tag)
	drift := recoveryRequest(t, "test-turn", call+","+custom+","+batch, false)
	changed := responsesRetryStep(c, drift)
	require.Equal(t, step.key, changed.key)
	assert.NotContains(t, shadow.observe(c, &drift.Request, false, true, false).stepFields(changed), tag)
	changed = responsesRetryStep(c, full)
	changed.options = "different"
	assert.NotContains(t, shadow.observe(c, &full.Request, false, true, false).stepFields(changed), tag)
	for _, input := range []string{
		prefix + "," + output, prefix + "," + result + "," + result, call + "," + output,
		call + "," + `{"type":"function_call_output","call_id":"call_one"}`,
		call + "," + strings.Replace(result, `"private-result"`, "123", 1),
		call + "," + strings.Replace(output, "call_two", "call_one", 1), result,
	} {
		req := recoveryRequest(t, "test-turn", input, false)
		bad := responsesRetryStep(c, req)
		require.True(t, bad.tools)
		assert.Contains(t, shadow.observe(c, &req.Request, false, true, false).stepFields(bad), "shape=incomplete_batch")
	}
	assert.NotContains(t, shadow.observe(c, &full.Request, false, false, false).stepFields(step), "input_tag=")
	assert.NotContains(t, shadow.observe(c, &full.Request, false, true, true).stepFields(step), "input_tag=")
	assert.Contains(t, observeResponsesHandshake(recoveryHandshake("different")).observe(c, &full.Request, false, true, false).stepFields(step), "frame_ok=false")
	oversize := full.Request
	oversize.Input = make([]byte, 1<<20+1)
	assert.Contains(t, shadow.observe(c, &oversize, false, true, false).stepFields(step), "shape=oversize")
	other := recoveryHandshake("test-turn")
	other.Set("token_id", 24)
	assert.Contains(t, shadow.observe(other, &full.Request, false, true, false).stepFields(step), "frame_ok=false")
	step.stopped = true
	assert.NotContains(t, shadow.observe(c, &full.Request, false, true, false).stepFields(step), "input_tag=")
	step.stopped, step.uncertain = false, true
	assert.NotContains(t, shadow.observe(c, &full.Request, false, true, false).stepFields(step), "input_tag=")
	assert.Empty(t, redis.Keys())
}
