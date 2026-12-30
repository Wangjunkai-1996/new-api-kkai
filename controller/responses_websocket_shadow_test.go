package controller

import (
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/pkg/kkaiattribution"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponsesWSShadowSignedToolRefusal(t *testing.T) {
	t.Setenv("TEST_RESPONSES_SQL_DSN", "")
	t.Setenv("TEST_RESPONSES_LOG_SQL_DSN", "")
	t.Setenv("KKAI_RESPONSES_FAST_FALLBACK", "false")
	t.Setenv("KKAI_RESPONSES_WS_SHADOW", "true")
	log, err := os.CreateTemp(t.TempDir(), "events")
	require.NoError(t, err)
	common.LogWriterMu.Lock()
	old := gin.DefaultWriter
	gin.DefaultWriter = log
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultWriter = old
		common.LogWriterMu.Unlock()
		require.NoError(t, log.Close())
	})
	f := newResponsesWSBillingTest(t, `tier("output", c * 2)`, func(ws *websocket.Conn, r *http.Request) {
		if _, _, err := ws.ReadMessage(); !assert.NoError(t, err) {
			return
		}
		nonce := r.Header.Get(kkaiattribution.NonceHeader)
		assert.NotEmpty(t, nonce)
		proof := "kkai.ws.not-sent.v1:" + common.GenerateHMACWithKey([]byte(codexRejectSecret), "kkai.ws.not-sent.v1\n"+nonce+"\n1")
		assert.NoError(t, ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseTryAgainLater, proof), time.Now().Add(time.Second)))
	})
	t.Cleanup(func() { require.NoError(t, relaychannel.InitInternalAttribution()) })
	t.Setenv("KKAI_ATTRIBUTION_ORIGINS", f.channel.GetBaseURL())
	t.Setenv("KKAI_ATTRIBUTION_SECRET", codexRejectSecret)
	t.Setenv("KKAI_ATTRIBUTION_CONFIG_FILE", "")
	require.NoError(t, relaychannel.InitInternalAttribution())
	const create = `{"type":"response.create","model":"ws-billing","client_metadata":{"session_id":"s","thread_id":"th","turn_id":"private-turn"},"input":[{"role":"user","content":"ask"},{"type":"function_call","name":"lookup","arguments":"{}","call_id":"private-call"},{"type":"function_call_output","call_id":"private-call","output":"private-result"}]}`
	// The original connection has no turn headers. Both fresh upgrades carry
	// matching headers and must still reach the ordinary WS handler.
	engine := gin.New()
	done := make(chan struct{}, 2)
	engine.GET("/v1/responses", middleware.RequestId(), middleware.TokenAuth(), func(c *gin.Context) {
		ResponsesWebSocket(c)
		done <- struct{}{}
	})
	gateway := httptest.NewServer(engine)
	defer gateway.Close()
	headers := make(http.Header)
	headers.Set("Authorization", "Bearer sk-"+f.token.Key)
	headers.Set("User-Agent", "fixture/0.177.3 private-machine")
	headers.Set("Originator", "fixture")
	headers.Set("X-Client-Request-Id", "private-request")
	headers.Set("Session-Id", "s")
	headers.Set("Thread-Id", "th")
	headers.Set("X-Codex-Turn-Metadata", `{"session_id":"s","thread_id":"th","turn_id":"private-turn","request_kind":"turn"}`)
	for i := range 3 {
		ws := f.client
		if i > 0 {
			ws, _, err = websocket.DefaultDialer.DialContext(t.Context(), "ws"+strings.TrimPrefix(gateway.URL, "http")+"/v1/responses", headers)
			require.NoError(t, err)
		}
		require.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(create)))
		event := readResponsesWSTestEvent(t, ws)
		assert.Equal(t, "error", event["type"])
		assert.EqualValues(t, http.StatusServiceUnavailable, event["status"])
		assert.Equal(t, map[string]any{"retry-after": "0"}, event["headers"])
		_, _, err = ws.ReadMessage()
		require.True(t, websocket.IsCloseError(err, websocket.CloseTryAgainLater))
		_ = ws.Close()
		if i > 0 {
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("WS worker did not finish")
			}
		}
	}
	f.closeAndWait(t)
	assert.EqualValues(t, 3, f.connections.Load())
	assertResponsesWSAccounting(t, f, nil)
	for _, key := range f.redisServer.Keys() {
		assert.False(t, strings.HasPrefix(key, "ws:turn:") || strings.HasPrefix(key, "ws:step:"))
	}
	data, err := os.ReadFile(log.Name())
	require.NoError(t, err)
	assert.Equal(t, 3, strings.Count(string(data), "responses_ws_handshake "))
	assert.Equal(t, 3, strings.Count(string(data), "responses_step transport=ws outcome=not_dispatched"))
	assert.Equal(t, 3, strings.Count(string(data), "tools=true"))
	assert.Equal(t, 3, strings.Count(string(data), "signed=true"))
	assert.Equal(t, 2, strings.Count(string(data), "frame_ok=true bound=false"))
	for field, expected := range map[string]int{"client_tag": 2, "shape=batch input_tag": 3} {
		tags := regexp.MustCompile(field+"=[0-9a-f]{16}").FindAllString(string(data), -1)
		require.Len(t, tags, expected)
		for _, tag := range tags[1:] {
			assert.Equal(t, tags[0], tag)
		}
	}
	for _, private := range []string{"private-turn", "private-call", "private-result", "private-machine", "private-request", "kkai.ws.not-sent.v1:"} {
		assert.NotContains(t, string(data), private)
	}
}
