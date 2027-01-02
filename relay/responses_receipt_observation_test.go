package relay

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReceiptObservationPreservesDecisions(t *testing.T) {
	const tool = `{"type":"function_call","call_id":"private_id","name":"private_name","arguments":"{}"}`
	for _, tc := range []struct{ name, output, reason, detail string }{
		{"text", recoveryAnswer, "", ""},
		{"call", tool, "", ""},
		{"empty", "", "invalid_completion", "output_empty"},
		{"limit", strings.Repeat(tool+",", 16) + tool, "invalid_completion", "output_limit"},
		{"noarg", strings.Replace(tool, `,"arguments":"{}"`, "", 1), "unsupported_tool_batch", "tool_argument_missing"},
		{"badname", strings.Replace(tool, `"private_name"`, "false", 1), "unsupported_tool_batch", "tool_name_type"},
		{"duplicate", tool + "," + tool, "unsupported_tool_batch", "tool_duplicate_id"},
		{"annotation type", tool[:len(tool)-1] + `,"metadata":"private"}`, "unsupported_tool_batch", "tool_metadata_type"},
		{"provider type", tool[:len(tool)-1] + `,"provider_metadata":[]}`, "unsupported_tool_batch", "tool_provider_metadata_type"},
		{"annotation and extension", tool[:len(tool)-1] + `,"metadata":{},"other":"private"}`, "unverified_tool_output", "tool_unknown_value"},
		{"caller", tool[:len(tool)-1] + `,"caller":null}`, "unverified_tool_output", "tool_caller_extension_null"},
		{"unknown", tool[:len(tool)-1] + `,"sensitive":"secret"}`, "unverified_tool_output", "tool_unknown_value"},
		{"message", recoveryAnswer[:len(recoveryAnswer)-1] + `,"end_turn":null}`, "unsupported_item", "message_turn_marker_null"},
		{"part", strings.Replace(recoveryAnswer, `"text":`, `"sensitive":null,"text":`, 1), "unsupported_item", "message_part_unknown_null"},
		{"reason", `{"type":"reasoning","status":null},` + tool, "unsupported_tool_batch", "reasoning_status_null"},
		{"comment", `{"type":"message","phase":"commentary","channel":"secret"},` + tool, "unsupported_tool_batch", "commentary_channel_extension_value"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := recoveryContext()
			req := recoveryRequest(t, "turn", recoveryUser, false)
			body := []byte(`{"type":"response.completed","response":{"id":"resp_test","status":"completed","output":[` + tc.output + `]}}`)
			t.Setenv("KKAI_RESPONSES_HTTP_LOGS", "false")
			original := responsesRetryStep(c, req)
			want := original.completionReceipt(body)
			require.Empty(t, original.observationFields())
			t.Setenv("KKAI_RESPONSES_HTTP_LOGS", "true")
			step := responsesRetryStep(c, req)
			require.Equal(t, want, step.completionReceipt(body))
			assert.Equal(t, tc.reason, step.reason)
			assert.Equal(t, tc.detail, step.obs.detail)
			assert.Equal(t, tc.reason != "" && tc.reason != "unverified_tool_output", want == responsesRetryBlocked)
		})
	}
}

func TestReceiptObservationCorrelation(t *testing.T) {
	t.Setenv("KKAI_RESPONSES_HTTP_LOGS", "true")
	c, _ := recoveryContext()
	original := responsesRetryStep(c, recoveryRequest(t, "turn", recoveryUser, true))
	var prefix []any
	require.NoError(t, common.UnmarshalJsonStr("["+recoveryHistory+"]", &prefix))
	original.historyDigest = responsesHistoryDigest(prefix)
	full := responsesRetryStep(c, recoveryRequest(t, "turn", recoveryHistory+","+recoveryUser, false))
	require.Equal(t, original.observedInput(), full.observedInput())
	different := responsesRetryStep(c, recoveryRequest(t, "turn", strings.Replace(recoveryHistory, "original", "changed", 1)+","+recoveryUser, false))
	require.Equal(t, full.key, different.key)
	require.NotEqual(t, full.observedInput(), different.observedInput())
	record := responsesRetryBlocked + ":private_unique_record"
	originalTag := original.observeRecord(record)
	require.NotEmpty(t, originalTag)
	require.Equal(t, record, full.readReceipt(record, 0))
	require.Contains(t, full.observationFields(), "obs_read="+originalTag)
	require.NotEqual(t, originalTag, full.observeRecord(record+"2"))
	for _, secret := range []string{"private", "same question", "original history", full.key, full.options} {
		assert.NotContains(t, full.observationFields(), secret)
	}
	require.Empty(t, full.observeRecord(responsesRetryBlocked))
	different.obs.inputTag = ""
	different.obs.inputBytes = 2 << 20
	assert.Equal(t, "oversize", different.observedInput())
}

func TestResponsesThreadObservationScope(t *testing.T) {
	t.Setenv("KKAI_RESPONSES_HTTP_LOGS", "true")
	c, _ := recoveryContext()
	a := responsesRetryStep(c, recoveryRequest(t, "first", recoveryUser, false))
	b := responsesRetryStep(c, recoveryRequest(t, "next", recoveryUser, false))
	require.NotEqual(t, a.key, b.key)
	require.Len(t, a.obs.threadTag, 16)
	assert.Equal(t, a.obs.threadTag, b.obs.threadTag)
	assert.NotContains(t, a.observationFields(), "test-session")
	assert.NotContains(t, a.observationFields(), "test-thread")
	meta := responsesTurn{Thread: "th", Session: "s", Turn: "one"}
	now := time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC)
	tag := observedResponsesThread(c, meta, now)
	assert.NotEqual(t, tag, observedResponsesThread(c, meta, now.Add(time.Second)))
	c.Set("token_id", 321)
	assert.NotEqual(t, tag, observedResponsesThread(c, meta, now))
	t.Setenv("KKAI_RESPONSES_HTTP_LOGS", "false")
	c, _ = recoveryContext()
	off := responsesRetryStep(c, recoveryRequest(t, "first", recoveryUser, false))
	assert.Empty(t, off.obs.threadTag)
	assert.Equal(t, a.key, off.key)
	assert.Equal(t, a.options, off.options)
}
