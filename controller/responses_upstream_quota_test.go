package controller

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponsesWSUpstreamCapacityNotice(t *testing.T) {
	t.Setenv("TEST_RESPONSES_SQL_DSN", "")
	t.Setenv("TEST_RESPONSES_LOG_SQL_DSN", "")
	const event = `{"type":"error","error":{"type":"upstream_error","code":"upstream_account_quota","message":"当前模型的一条上游线路额度已用尽。本步没有正常完成。请先核对上一步工具结果，避免重复执行。"}}`
	f := newResponsesWSBillingTest(t, `tier("request",fixed(0.002))`, func(ws *websocket.Conn, r *http.Request) {
		if _, _, err := ws.ReadMessage(); !assert.NoError(t, err) {
			return
		}
		assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(event)))
		_, _, _ = ws.ReadMessage()
	})
	const q = `{"type":"response.create","model":"ws-billing","client_metadata":{"session_id":"local","thread_id":"th","turn_id":"synthetic"},"input":[{"role":"user","content":"test"},{"type":"function_call","name":"read","arguments":"{}","call_id":"call_1"},{"type":"function_call_output","call_id":"call_1","output":"ok"}]}`
	require.NoError(t, f.client.WriteMessage(websocket.TextMessage, []byte(q)))
	ev := readResponsesWSTestEvent(t, f.client)
	f.closeAndWait(t)
	require.Equal(t, "error", ev["type"])
	detail, ok := ev["error"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "upstream_account_quota", detail["code"])
	require.Contains(t, detail["message"], "上游线路")
	require.NotContains(t, detail["message"], "The usage limit")
	require.EqualValues(t, 400, ev["status"])
	require.EqualValues(t, 1, f.connections.Load())
	require.Eventually(t, func() bool {
		var token model.Token
		return model.DB.First(&token, f.token.Id).Error == nil && token.RemainQuota == 3000
	}, 3*time.Second, 10*time.Millisecond)
	assertResponsesWSAccounting(t, f, nil)
	for _, key := range f.redisServer.Keys() {
		assert.False(t, strings.HasPrefix(key, "ws:step:"), "ordinary WS must not create an HTTP retry receipt")
	}
}
