package controller

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/pkg/kkaiattribution"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/request_plugin_setting"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestResponsesSignedContinuationRefusal(t *testing.T) {
	t.Setenv("TEST_RESPONSES_SQL_DSN", "")
	t.Setenv("TEST_RESPONSES_LOG_SQL_DSN", "")
	// Reply plugins inspect model output. A local refusal must bypass them.
	plugin, err := jsplugin.DefaultRegistry.Register(`export const meta = {apiVersion: 1, key: "rp-refusal", name: "Refusal", version: "1.0.0", author: {name: "Test"}};
export function reply(ctx, res) { return {action: "stop", code: "reply.blocked"}; }`, jsplugin.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = jsplugin.DefaultRegistry.Unregister(plugin.Meta.Key) })
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{request_plugin_setting.InstancesOption: `[{"id":"refusal","name":"Refusal","plugin":"rp-refusal","enabled":true,"global":true}]`}))
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{request_plugin_setting.InstancesOption: "[]"}))
	})
	f := newResponsesWSBillingTest(t, `tier("input",p*2)`, func(*websocket.Conn, *http.Request) {
		t.Error("duplicate reached WS upstream")
	})
	require.NoError(t, model.DB.Model(f.token).Update("remain_quota", 100000).Error)
	require.NoError(t, model.DB.Model(f.channel).Update("status_code_mapping", `{"409":"503","400":"503"}`).Error)
	if model.MembershipEnabled() {
		activateCodexMembership(t, f.user.Id)
	}
	t.Cleanup(func() { require.NoError(t, relaychannel.InitInternalAttribution()) })
	t.Setenv("KKAI_ATTRIBUTION_ORIGINS", f.channel.GetBaseURL())
	t.Setenv("KKAI_ATTRIBUTION_SECRET", codexRejectSecret)
	t.Setenv("KKAI_ATTRIBUTION_CONFIG_FILE", "")
	require.NoError(t, relaychannel.InitInternalAttribution())

	var requests atomic.Int32
	f.httpUpstream = func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		assert.Empty(t, r.Header.Get(kkaiattribution.ResponsesRefusalHeader))
		mac := hmac.New(sha256.New, []byte(codexRejectSecret))
		mac.Write([]byte("kkai.responses.refusal.v1\n" + r.Header.Get(kkaiattribution.NonceHeader) + "\n400\n" + kkaiattribution.ResponsesRefusalBody))
		w.Header().Set(kkaiattribution.ResponsesRefusalHeader, hex.EncodeToString(mac.Sum(nil)))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, kkaiattribution.ResponsesRefusalBody)
	}
	const body = `{"model":"ws-billing","stream":true,"store":false,"client_metadata":{"session_id":"s","thread_id":"s","turn_id":"t"},"input":[{"role":"user","content":"original"},{"type":"function_call","call_id":"call_1","name":"lookup","arguments":"{}"},{"type":"function_call_output","call_id":"call_1","output":"result"}]}`
	for range 2 {
		req, err := http.NewRequest(http.MethodPost, f.gatewayURL+"/v1/responses", strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer sk-"+f.token.Key)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(kkaiattribution.ResponsesRefusalHeader, "ignored")
		res, err := (&http.Client{Timeout: 4 * time.Second}).Do(req)
		require.NoError(t, err)
		data, err := io.ReadAll(res.Body)
		require.NoError(t, res.Body.Close())
		require.NoError(t, err)
		assert.Empty(t, res.Header.Get(kkaiattribution.ResponsesRefusalHeader))
		require.Equal(t, http.StatusBadRequest, res.StatusCode)
		assert.Equal(t, "continuation_requires_original_binding", gjson.GetBytes(data, "error.code").String())
		assert.Equal(t, "invalid_request_error", gjson.GetBytes(data, "error.type").String())
		select {
		case <-f.httpDone:
		case <-time.After(3 * time.Second):
			t.Fatal("HTTP did not settle")
		}
		assert.EqualValues(t, 1, requests.Load())
	}
	require.NoError(t, f.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create",`+body[1:])))
	rejected := readResponsesWSTestEvent(t, f.client)
	assert.EqualValues(t, http.StatusBadRequest, rejected["status"])
	f.closeAndWait(t)
	assertCodexAccounting(t, f, 0)
}
