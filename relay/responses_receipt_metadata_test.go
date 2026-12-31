package relay

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWSCompletionMetadataRecovery(t *testing.T) {
	t.Setenv("KKAI_RESPONSES_WS_SHADOW", "true")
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
			state := &responsesWSCallState{}
			err := retry.resume(t.Context(), receipt, req, state)
			if !tc.restore {
				require.NotNil(t, err)
				require.Nil(t, state.terminal)
				assert.Empty(t, retry.replay)
				return
			}
			require.Nil(t, err)
			assert.Contains(t, original.observationFields(), "receipt_metadata=validated")
			require.NotNil(t, state.terminal)
			assert.Contains(t, string(state.terminal.body), `"output":[]`)
			assert.Empty(t, retry.replay)
			assert.NotContains(t, receipt, "lookup")
			assert.NotContains(t, receipt, "synthetic reply")
		})
	}
}
