package relay

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponsesCompletionMetadataRecovery(t *testing.T) {
	t.Setenv("KKAI_RESPONSES_HTTP_LOGS", "true")
	c, _ := recoveryContext()
	const tool = `{"type":"function_call","name":"lookup","call_id":"call_1","arguments":"{}"}`
	const custom = `{"type":"custom_tool_call","name":"edit","call_id":"call_2","input":"data"}`
	const meta = `"output_index":0,"created_at":1700000000,"completed_at":1700000002`
	decorate := func(item, fields string) string { return strings.TrimSuffix(item, "}") + "," + fields + "}" }
	for _, tc := range []struct {
		name, output, acknowledged string
		restore                    bool
	}{
		{"text", decorate(recoveryAnswer, meta), recoveryAnswer, true},
		{"tool", decorate(tool, meta), tool, true},
		{"custom metadata", decorate(custom, `"metadata":{"origin":"mcp"}`), custom, true},
		{"provider metadata", decorate(tool, `"provider_metadata":{"tool":{"id":"local"}}`), tool, true},
		{"untrusted metadata type", decorate(custom, `"metadata":"value"`), custom, false},
		{"duplicate metadata", decorate(custom, `"metadata":{"x":1,"x":2}`), custom, false},
		{"large metadata", decorate(custom, `"provider_metadata":{"text":"`+strings.Repeat("x", 16<<10)+`"}`), custom, false},
		{"metadata with extra", decorate(custom, `"metadata":{},"extra":true`), custom, false},
		{"parallel", decorate(tool, meta) + "," + decorate(custom, `"output_index":1`), tool + "," + custom, true},
		{"wrong index", decorate(tool, `"output_index":1`), tool, false},
		{"reordered tools", decorate(tool, meta) + "," + custom, custom + "," + tool, false},
		{"missing tool", decorate(tool, meta) + "," + custom, tool, false},
		{"changed tool", decorate(tool, meta), strings.Replace(tool, "lookup", "edit", 1), false},
		{"changed text", decorate(recoveryAnswer, meta), strings.Replace(recoveryAnswer, "reply", "other", 1), false},
		{"unknown", decorate(tool, meta+`,"extension":1`), tool, false},
		{"malformed time", decorate(tool, `"created_at":"1700000000"`), tool, false},
		{"ambiguous", decorate(tool, meta+`,"created_at":1700000000`), tool, false},
		{"reversed", decorate(tool, `"created_at":1700000002,"completed_at":1700000000`), tool, false},
		{"incomplete", decorate(strings.Replace(recoveryAnswer, "completed", "in_progress", 1), meta), recoveryAnswer, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := recoveryRequest(t, "turn", recoveryUser, false)
			original := responsesRetryStep(c, req)
			receipt := original.completionReceipt([]byte(`{"type":"response.completed","response":{"status":"completed","id":"resp_1","output":[` + tc.output + `]}}`))
			req = recoveryRequest(t, "turn", recoveryUser+","+tc.acknowledged, false)
			retry := responsesRetryStep(c, req)
			terminal, err := retry.restore(receipt)
			if !tc.restore {
				require.Nil(t, terminal)
				assert.Empty(t, retry.replay)
				return
			}
			require.Nil(t, err)
			assert.Contains(t, original.observationFields(), "receipt_metadata=validated")
			require.NotNil(t, terminal)
			assert.Contains(t, string(terminal), `"output":[]`)
			assert.Empty(t, retry.replay)
			assert.NotContains(t, receipt, "lookup")
			assert.NotContains(t, receipt, "synthetic reply")
		})
	}
}

func TestToolReceiptLateReconnect(t *testing.T) {
	server := recoveryRedis(t)
	const input = recoveryUser + `,{"type":"custom_tool_call","name":"read","call_id":"call_7","input":"prior"},{"type":"custom_tool_call_output","call_id":"call_7","output":"saved"}`
	const call = `{"type":"custom_tool_call","call_id":"call_8","name":"edit","input":"opaque patch"}`
	const decorated = `{"type":"custom_tool_call","call_id":"call_8","name":"edit","input":"opaque patch","metadata":{"origin":"private value"}}`
	c, _ := recoveryContext()
	owner := responsesRetryStep(c, recoveryRequest(t, "step", input, false))
	prior, err := owner.claim()
	require.NoError(t, err)
	require.Empty(t, prior)
	owner.httpReceipt = owner.completionReceipt([]byte(`{"type":"response.completed","response":{"id":"resp_done","status":"completed","output":[` + decorated + `]}}`))
	owner.finish(true, true)
	server.FastForward(326 * time.Second)
	for _, text := range []string{"private value", "opaque patch", "call_8"} {
		require.NotContains(t, server.Dump(), text)
	}
	t.Run("retry without call", func(t *testing.T) {
		req := recoveryRequest(t, "step", input, false)
		req.Request.Stream = common.GetPointer(true)
		ctx, w := recoveryContext()
		done, apiErr := BeginResponsesHTTP(ctx, &relaycommon.RelayInfo{}, &req.Request, req.Body)
		require.Nil(t, apiErr)
		require.NotNil(t, done)
		assert.Empty(t, w.Body.String())
		done()
	})
	for _, tc := range []struct {
		name, history string
		ack           bool
	}{
		{"full", input + "," + decorated, true},
		{"omitted metadata", input + "," + call, true},
		{"different data", input + "," + strings.Replace(decorated, "private value", "other", 1), false},
		{"changed input without call", strings.Replace(input, "prior", "other", 1), false},
		{"duplicate key", input + "," + strings.TrimSuffix(decorated, "}") + `,"metadata":null}`, false},
		{"wrong arguments", input + "," + strings.Replace(call, "opaque patch", "other", 1), false},
		{"changed prior command", strings.Replace(input, "prior", "other", 1) + "," + call, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := recoveryRequest(t, "step", tc.history, false)
			req.Request.Stream = common.GetPointer(true)
			ctx, w := recoveryContext()
			info := &relaycommon.RelayInfo{}
			done, apiErr := BeginResponsesHTTP(ctx, info, &req.Request, req.Body)
			require.Nil(t, done, "never dispatch the same tool-result step twice")
			if !tc.ack {
				require.NotNil(t, apiErr)
				require.Equal(t, "responses_outcome_unknown", string(apiErr.GetErrorCode()))
				require.Empty(t, w.Body.String())
				return
			}
			require.Nil(t, apiErr)
			require.True(t, info.ResponsesRestored)
			require.Contains(t, w.Body.String(), `"output":[]`)
			require.NotContains(t, w.Body.String(), "output_item")
		})
	}
	plain := recoveryRequest(t, "step", input+","+call, false)
	plain.Request.Stream = common.GetPointer(false)
	ctx, _ := recoveryContext()
	done, apiErr := BeginResponsesHTTP(ctx, &relaycommon.RelayInfo{}, &plain.Request, plain.Body)
	require.Nil(t, done)
	require.NotNil(t, apiErr)
	require.Equal(t, "responses_outcome_unknown", string(apiErr.GetErrorCode()))
	next := recoveryRequest(t, "step", input+","+call+`,{"type":"custom_tool_call_output","call_id":"call_8","output":"done"}`, false)
	next.Request.Stream = common.GetPointer(true)
	ctx, _ = recoveryContext()
	done, apiErr = BeginResponsesHTTP(ctx, &relaycommon.RelayInfo{}, &next.Request, next.Body)
	require.Nil(t, apiErr)
	require.NotNil(t, done)
	done()
}

func TestToolReceiptUnverifiableTerminal(t *testing.T) {
	recoveryRedis(t)
	const tool = `{"type":"function_call","call_id":"first","name":"edit","arguments":"{}"}`
	for _, tc := range []struct {
		name, output string
		sent, failed bool
	}{
		{"mixed", tool + "," + recoveryAnswer, false, false},
		{"over limit", strings.Repeat(recoveryAnswer+",", 16) + tool, false, false},
		{"settlement", tool, false, true},
		{"extension without settlement", tool[:len(tool)-1] + `,"extension":1}`, false, true},
		{"incomplete tool", tool[:len(tool)-1] + `,"extension":1,"status":"in_progress"}`, false, false},
		{"tool followed by stream error", "", true, true},
		{"empty completion after tool", "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := recoveryContext()
			req := recoveryRequest(t, tc.name, recoveryUser, false)
			req.Request.Stream = common.GetPointer(true)
			info := &relaycommon.RelayInfo{StreamStatus: relaycommon.NewStreamStatus()}
			finish, e := BeginResponsesHTTP(c, info, &req.Request, req.Body)
			require.Nil(t, e)
			require.NotNil(t, finish)
			info.ResponsesPossiblySent = true
			if tc.sent {
				info.ResponsesBoundary.Observe("response.output_item.done", `{"item":`+tool+`}`)
			}
			if !tc.failed || tc.output != "" {
				info.ResponsesCompleted([]byte(`{"type":"response.completed","response":{"id":"resp_final","status":"completed","output":[` + tc.output + `]}}`))
				info.StreamStatus.MarkCompleted()
			}
			info.ResponsesSettled = !tc.failed
			finish()
			ctx, _ := recoveryContext()
			done, e := BeginResponsesHTTP(ctx, &relaycommon.RelayInfo{}, &req.Request, req.Body)
			require.Nil(t, done)
			require.NotNil(t, e)
			require.Equal(t, "responses_outcome_unknown", string(e.GetErrorCode()))
		})
	}
}

func TestSettledToolRetryWithUnknownFields(t *testing.T) {
	store := recoveryRedis(t)
	const call = `{"type":"custom_tool_call","name":"edit","call_id":"call_1","input":"private patch","extension":"private field"}`
	const input = recoveryUser + `,{"type":"function_call","name":"lookup","call_id":"prior","arguments":"{}"},{"type":"function_call_output","call_id":"prior","output":"result"}`
	c, _ := recoveryContext()
	req := recoveryRequest(t, "turn", input, false)
	req.Request.Stream = common.GetPointer(true)
	info := &relaycommon.RelayInfo{StreamStatus: relaycommon.NewStreamStatus()}
	finish, err := BeginResponsesHTTP(c, info, &req.Request, req.Body)
	require.Nil(t, err)
	require.NotNil(t, finish)
	info.ResponsesCompleted([]byte(`{"type":"response.completed","response":{"id":"resp_final","status":"completed","output":[` + call + `]}}`))
	info.StreamStatus.MarkCompleted()
	info.ResponsesSettled = true
	finish()
	assert.NotContains(t, store.Dump(), "private")

	for _, tc := range []struct {
		name, history string
		stream, retry bool
	}{
		{"already received", input + "," + call, true, false},
		{"stripped extension", input + "," + strings.Replace(call, `,"extension":"private field"`, "", 1), true, false},
		{"changed history", strings.Replace(input, "lookup", "write", 1), true, false},
		{"non-stream", input, false, false},
		{"same input without output", input, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, w := recoveryContext()
			next := recoveryRequest(t, "turn", tc.history, false)
			next.Request.Stream = common.GetPointer(tc.stream)
			done, e := BeginResponsesHTTP(ctx, &relaycommon.RelayInfo{}, &next.Request, next.Body)
			assert.Empty(t, w.Body.String())
			if tc.retry {
				require.Nil(t, e)
				require.NotNil(t, done)
				done()
				return
			}
			require.Nil(t, done)
			require.NotNil(t, e)
			assert.Equal(t, "responses_outcome_unknown", string(e.GetErrorCode()))
		})
	}
}
