package relay

import (
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/wsttft"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponsesWSTTFTLogPerTurn(t *testing.T) {
	const nonce = "0123456789abcdef0123456789abcdef"
	field := wsttft.Field(nonce)
	f := newResponsesWSBillingFixtureWithNonce(t, model.MembershipEnabled(), 500000, 200000, nonce)
	f.useTokenPrice(t)
	for i, id := range []string{"measured", "legacy", "bad", "warmup", "empty"} {
		if i > 0 {
			state := &responsesWSCallState{inbox: make(chan responsesWSMessage), controls: make(chan responsesWSControl, 1), done: make(chan struct{})}
			require.True(t, f.session.tryReserveCurrent(state))
		}
		create := `{"type":"response.create","model":"ws-wallet-cancel","input":"hello"}`
		if id == "warmup" {
			create = `{"type":"response.create","model":"ws-wallet-cancel","input":[],"generate":false}`
		}
		c, finished := f.startCreate(t, "ws-ttft-"+id, create)
		require.NoError(t, f.client.SetReadDeadline(time.Now().Add(4*time.Second)))
		send := func(raw, metric string) {
			t.Helper()
			wire := raw
			if metric != "" {
				wire = raw[:len(raw)-1] + fmt.Sprintf(`,"%s":%s}`, field, metric)
			}
			require.NoError(t, f.upstream.WriteMessage(websocket.TextMessage, []byte(wire)))
			_, frame, err := f.client.ReadMessage()
			require.NoError(t, err)
			require.JSONEq(t, raw, string(frame))
			assert.NotContains(t, string(frame), field)
		}
		send(fmt.Sprintf(`{"type":"response.created","response":{"id":%q}}`, id), "1")
		if i > 0 {
			for _, foreign := range []string{"measured", "unrelated"} {
				late := fmt.Sprintf(`{"type":"response.output_text.delta","response_id":%q,"delta":"old","%s":1}`, foreign, field)
				require.NoError(t, f.upstream.WriteMessage(websocket.TextMessage, []byte(late)))
			}
		}
		send(`{"type":"response.output_text.delta","delta":""}`, "1")
		if id != "empty" {
			metric := map[string]string{"measured": "1", "legacy": "", "warmup": "1", "bad": "9223372036854775808"}[id]
			send(`{"type":"response.reasoning_summary_text.delta","delta":"thinking"}`, metric)
			send(`{"type":"response.output_text.delta","delta":"later"}`, "1")
		}
		terminal := fmt.Sprintf(`{"type":"response.completed","response":{"id":%q,"usage":{"input_tokens":80,"output_tokens":0}}}`, id)
		require.NoError(t, f.upstream.WriteMessage(websocket.TextMessage, []byte(terminal)))
		select {
		case err := <-finished:
			require.Nil(t, err)
		case <-time.After(4 * time.Second):
			t.Fatal("missing settlement")
		}
		f.session.stateMu.Lock()
		final := f.session.current.terminal
		close(f.session.current.done)
		f.session.current = nil
		f.session.stateMu.Unlock()
		require.NotNil(t, final)
		require.JSONEq(t, terminal, string(final.body))
		log, ok := c.Get(string(constant.ContextKeyConsumeLog))
		require.True(t, ok, id)
		params := log.(*model.RecordConsumeLogParams)
		require.True(t, params.IsStream)
		snapshot := params.Other.Snapshot()
		switch id {
		case "measured":
			assert.Equal(t, float64(1), snapshot["frt"])
			assert.Equal(t, float64(1), snapshot["sub2_ttft_ms"])
			assert.GreaterOrEqual(t, snapshot["ws_first_output_ms"], snapshot["frt"])
		case "legacy", "bad":
			assert.NotContains(t, snapshot, "sub2_ttft_ms")
			assert.Equal(t, snapshot["ws_first_output_ms"], snapshot["frt"])
			assert.Greater(t, snapshot["frt"], float64(0))
		default:
			assert.NotContains(t, snapshot, "frt", id)
			assert.NotContains(t, snapshot, "sub2_ttft_ms", id)
			assert.NotContains(t, snapshot, "ws_first_output_ms", id)
		}
	}
	var user model.User
	require.NoError(t, f.database.First(&user, f.user.Id).Error)
	assert.Equal(t, 5, user.RequestCount)
}

func TestResponsesWSTTFTRejectsImpossibleIntervalsAndResets(t *testing.T) {
	start := time.Unix(1700000000, 0)
	info := &relaycommon.RelayInfo{StartTime: start}
	reported := int64(451)
	message := responsesWSMessage{body: []byte(`{"type":"response.output_text.delta","delta":"hi"}`), receivedAt: start.Add(450 * time.Millisecond), sub2Ms: &reported}
	message.recordFirstOutput(info, "response.output_text.delta")
	_, ok := info.Sub2TTFTMs()
	assert.False(t, ok)
	require.NotNil(t, info.WSFirstOutputMs)
	assert.EqualValues(t, 450, *info.WSFirstOutputMs)
	info.ResetAttemptTiming()
	assert.Nil(t, info.WSFirstOutputMs)
	reported = 122
	message.recordFirstOutput(info, "response.output_text.delta")
	ms, ok := info.Sub2TTFTMs()
	require.True(t, ok)
	assert.EqualValues(t, 122, ms)
	assert.EqualValues(t, 450, *info.WSFirstOutputMs)
	info.ResetAttemptTiming()
	_, ok = info.Sub2TTFTMs()
	assert.False(t, ok)
	assert.Nil(t, info.WSFirstOutputMs)
}
