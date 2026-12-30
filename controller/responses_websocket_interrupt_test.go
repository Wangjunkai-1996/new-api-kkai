package controller

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/kkaiattribution"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestResponsesWebSocketInterrupt(t *testing.T) {
	for _, kind := range []string{"incomplete", "cancelled", "completed", "legacy", "missing_usage", "invalid_status"} {
		t.Run(kind, func(t *testing.T) {
			invalidReceipt := kind == "missing_usage" || kind == "invalid_status"
			allowFinish := make(chan struct{})
			observed := make(chan string, 3)
			f := newResponsesWSBillingTest(t, `tier("input",p*2)`, func(up *websocket.Conn, r *http.Request) {
				_ = up.SetReadDeadline(time.Now().Add(6 * time.Second))
				_, data, err := up.ReadMessage()
				if err != nil {
					return
				}
				observed <- gjson.GetBytes(data, "type").Str
				field := kkaiattribution.WSInterruptField(r.Header.Get(kkaiattribution.NonceHeader))
				if !assert.NotEmpty(t, field) || !assert.Equal(t, "1", r.Header.Get(kkaiattribution.WSInterruptHeader)) {
					return
				}
				created := `{"type":"response.created","stream_id":"one","response":{"status":"in_progress","id":"resp_1"}}`
				if kind != "legacy" {
					created = fmt.Sprintf(`{"%s":true,%s`, field, created[1:])
				}
				if up.WriteMessage(websocket.TextMessage, []byte(created)) != nil {
					return
				}
				if kind != "legacy" {
					_, data, err = up.ReadMessage()
					if err != nil {
						return
					}
					observed <- string(data)
				} else {
					select {
					case <-allowFinish:
					case <-time.After(5 * time.Second):
						return
					}
				}
				status := kind
				if status == "legacy" {
					status = "completed"
				}
				extra := ""
				if kind == "incomplete" {
					extra = `,"incomplete_details":{"reason":"interrupted"}`
				}
				terminal := fmt.Sprintf(`{"type":"response.%s","response":{"id":"resp_1","status":"%s","output":[],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}%s}}`, status, status, extra)
				switch kind {
				case "missing_usage":
					terminal = `{"type":"response.cancelled","response":{"id":"resp_1","status":"cancelled","usage":{"input_tokens":10}}}`
				case "invalid_status":
					terminal = `{"type":"response.incomplete","response":{"id":"resp_1","status":"failed","incomplete_details":{"reason":"interrupted"},"usage":{"input_tokens":10,"output_tokens":2}}}`
				case "incomplete":
					// A delayed receipt cannot finish this turn.
					if up.WriteMessage(websocket.TextMessage, []byte(strings.Replace(terminal, "resp_1", "resp_old", 1))) != nil {
						return
					}
				}
				if up.WriteMessage(websocket.TextMessage, []byte(terminal)) != nil {
					return
				}
				_, data, err = up.ReadMessage()
				if err != nil {
					return
				}
				observed <- gjson.GetBytes(data, "type").Str + ":" + gjson.GetBytes(data, "previous_response_id").Str
				_ = up.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"id":"resp_2","status":"completed","output":[],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}}`))
				_, _, _ = up.ReadMessage()
			})
			t.Cleanup(func() { require.NoError(t, relaychannel.InitInternalAttribution()) })
			t.Setenv("KKAI_ATTRIBUTION_ORIGINS", f.channel.GetBaseURL())
			t.Setenv("KKAI_ATTRIBUTION_SECRET", "0123456789abcdef0123456789abcdef")
			t.Setenv("KKAI_ATTRIBUTION_CONFIG_FILE", "")
			require.NoError(t, relaychannel.InitInternalAttribution())
			require.NoError(t, model.DB.Model(f.token).Update("remain_quota", 100000).Error)
			if model.MembershipEnabled() {
				activateCodexMembership(t, f.user.Id)
			}
			send := func(frame string) { require.NoError(t, f.client.WriteMessage(websocket.TextMessage, []byte(frame))) }
			interrupt := `{"type":"response.interrupt","response_id":"resp_1","mode":"discard_partial_items","stream_id":"one","input":"ignore-me"}`
			send(interrupt)
			initial := fmt.Sprintf(`{"type":"response.create","event_id":"interrupt_%s","model":"ws-billing","stream_id":"one","input":"first"}`, kind)
			send(initial)
			event := readResponsesWSTestEvent(t, f.client)
			require.Equal(t, "response.created", event["type"])
			assert.NotContains(t, fmt.Sprint(event), "_kkai_interrupt_")
			send(strings.Replace(interrupt, "resp_1", "other", 1))
			send(strings.Replace(interrupt, "one", "wrong", 1))
			send(interrupt)
			send(interrupt)
			if kind == "legacy" {
				// A malformed command provides a synchronous read barrier.
				send(`{"type":"response.interrupt","mode":"bad"}`)
				require.Equal(t, float64(400), readResponsesWSTestEvent(t, f.client)["status"])
				close(allowFinish)
			}
			event = readResponsesWSTestEvent(t, f.client)
			if invalidReceipt {
				require.Equal(t, "error", event["type"])
				f.closeAndWait(t)
				assert.EqualValues(t, 1, f.connections.Load())
				assert.Len(t, observed, 2)
				var charges int64
				require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("user_id=? AND type=? AND quota>0", f.user.Id, model.LogTypeConsume).Count(&charges).Error)
				assert.Zero(t, charges)
				return
			}
			expected := "response.incomplete"
			if kind == "legacy" || kind == "completed" {
				expected = "response.completed"
			}
			require.Equal(t, expected, event["type"])
			require.Equal(t, "resp_1", event["response"].(map[string]any)["id"])
			if kind == "incomplete" {
				send(initial)
				replay := readResponsesWSTestEvent(t, f.client)
				require.EqualValues(t, http.StatusBadRequest, replay["status"])
				require.Contains(t, fmt.Sprint(replay["error"]), "response_cancelled")
			}
			send(interrupt)
			send(`{"type":"response.create","model":"ws-billing","previous_response_id":"resp_1","input":"continue"}`)
			require.Equal(t, "response.completed", readResponsesWSTestEvent(t, f.client)["type"])
			f.closeAndWait(t)
			require.Equal(t, int32(1), f.connections.Load())
			assertCodexAccounting(t, f, 2)
			if kind == "cancelled" || kind == "completed" {
				want := int64(2)
				if kind == "cancelled" {
					want = 1 // Only the follow-up is a channel health sample.
				}
				requests, successes := waitPerfCounters(t, want)
				assert.Equal(t, want, requests)
				assert.Equal(t, want, successes)
			}
			if kind == "legacy" {
				require.Len(t, observed, 2)
			} else {
				require.Len(t, observed, 3)
			}
			require.Equal(t, "response.create", <-observed)
			if kind != "legacy" {
				require.JSONEq(t, `{"type":"response.interrupt","response_id":"resp_1","mode":"discard_partial_items","stream_id":"one"}`, <-observed)
			}
			require.Equal(t, "response.create:resp_1", <-observed)
		})
	}
}

// Disconnect after a stop was accepted but before a terminal arrived. The
// otherwise identical full POST must not start another generation.
func TestResponsesWebSocketStopThenDisconnect(t *testing.T) {
	for _, kind := range []string{"response.interrupt", "response.cancel"} {
		t.Run(kind, func(t *testing.T) {
			f := newResponsesWSBillingTest(t, `tier("input",p*2)`, func(up *websocket.Conn, r *http.Request) {
				_ = up.SetReadDeadline(time.Now().Add(5 * time.Second))
				if _, _, err := up.ReadMessage(); !assert.NoError(t, err) {
					return
				}
				field := kkaiattribution.WSInterruptField(r.Header.Get(kkaiattribution.NonceHeader))
				if !assert.NotEmpty(t, field) {
					return
				}
				created := fmt.Sprintf(`{"%s":true,"type":"response.created","response":{"status":"in_progress","id":"resp_stop","output":[]}}`, field)
				if !assert.NoError(t, up.WriteMessage(websocket.TextMessage, []byte(created))) {
					return
				}
				_, data, err := up.ReadMessage()
				if assert.NoError(t, err) {
					assert.Equal(t, kind, gjson.GetBytes(data, "type").Str)
				}
			})
			t.Cleanup(func() { require.NoError(t, relaychannel.InitInternalAttribution()) })
			t.Setenv("KKAI_ATTRIBUTION_ORIGINS", f.channel.GetBaseURL())
			t.Setenv("KKAI_ATTRIBUTION_SECRET", "0123456789abcdef0123456789abcdef")
			t.Setenv("KKAI_ATTRIBUTION_CONFIG_FILE", "")
			require.NoError(t, relaychannel.InitInternalAttribution())
			require.NoError(t, model.DB.Model(f.token).Update("remain_quota", 100000).Error)
			if model.MembershipEnabled() {
				activateCodexMembership(t, f.user.Id)
			}
			const fields = `"model":"ws-billing","stream":true,"client_metadata":{"session_id":"s","thread_id":"s","turn_id":"stop"},"input":[{"role":"user","content":"synthetic"}]`
			require.NoError(t, f.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create",`+fields+`}`)))
			require.Equal(t, "response.created", readResponsesWSTestEvent(t, f.client)["type"])
			require.NoError(t, f.client.WriteMessage(websocket.TextMessage, []byte(`{"type":"`+kind+`","response_id":"resp_stop"}`)))
			require.Equal(t, "error", readResponsesWSTestEvent(t, f.client)["type"])
			f.closeAndWait(t)
			f.httpUpstream = func(w http.ResponseWriter, r *http.Request) {
				t.Error("stopped generation was dispatched again")
				w.WriteHeader(http.StatusBadGateway)
			}
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.gatewayURL+"/v1/responses", strings.NewReader("{"+fields+"}"))
			require.NoError(t, err)
			req.Header.Set("Authorization", "Bearer sk-"+f.token.Key)
			req.Header.Set("Content-Type", "application/json")
			res, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
			require.NoError(t, err)
			require.NoError(t, res.Body.Close())
			assert.Equal(t, http.StatusBadRequest, res.StatusCode)
			assert.EqualValues(t, 1, f.connections.Load())
			assertCodexAccounting(t, f, 0)
		})
	}
}
